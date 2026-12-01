package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

const oidcNow = "2026-12-01T10:00:00.000Z"

func oidcAudit() AuditEvent {
	return AuditEvent{OccurredAt: oidcNow, Action: "test", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}
}

// oidcUser inserts a local (password) or OIDC-only user directly.
func oidcUser(t *testing.T, s *Store, id, username, hash, issuer, subject string) {
	t.Helper()
	u := User{ID: id, Username: username, Role: "user", PasswordHash: hash, Active: true,
		CreatedAt: oidcNow, UpdatedAt: oidcNow, OIDCIssuer: issuer, OIDCSubject: subject}
	if err := s.CreateUser(context.Background(), u, oidcAudit()); err != nil {
		t.Fatal(err)
	}
}

func TestOIDCLinkAndLookupByIdentity(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc.db"))
	oidcUser(t, s, "u1", "alice", "hash", "", "")
	if err := s.LinkOIDCIdentity(ctx, "u1", "https://idp.example", "sub-1", oidcNow, oidcAudit()); err != nil {
		t.Fatalf("link: %v", err)
	}
	got, err := s.GetUserByOIDCIdentity(ctx, "https://idp.example", "sub-1")
	if err != nil || got.ID != "u1" || got.OIDCIssuer != "https://idp.example" || got.OIDCSubject != "sub-1" {
		t.Fatalf("lookup = %+v err=%v", got, err)
	}
	if _, err := s.GetUserByOIDCIdentity(ctx, "https://other.example", "sub-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("same sub under other issuer = %v, want ErrNotFound", err)
	}
}

// A session must carry the linked identity of its user. Without it, every
// session-authenticated request sees the account as unlinked.
func TestGetSessionCarriesLinkedOIDCIdentity(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-session.db"))
	oidcUser(t, s, "u-link", "linked", "hash", "https://idp.example", "sub-1")
	hash := strings.Repeat("a", 64)
	if err := s.CreateSession(ctx, Session{TokenHash: hash, CSRFToken: "csrf-token-0123456789-abcdefghijkl",
		UserID: "u-link", CreatedAt: oidcNow, LastSeenAt: oidcNow, ExpiresAt: "2026-12-30T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSession(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if got.User.OIDCIssuer != "https://idp.example" || got.User.OIDCSubject != "sub-1" {
		t.Fatalf("session user identity = (%q, %q), want the linked identity", got.User.OIDCIssuer, got.User.OIDCSubject)
	}
}

func TestOIDCLinkRefusesIdentityOwnedByAnotherUser(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-conflict.db"))
	oidcUser(t, s, "u1", "alice", "hash", "", "")
	oidcUser(t, s, "u2", "bob", "hash", "", "")
	if err := s.LinkOIDCIdentity(ctx, "u1", "https://idp.example", "sub-1", oidcNow, oidcAudit()); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkOIDCIdentity(ctx, "u2", "https://idp.example", "sub-1", oidcNow, oidcAudit()); !errors.Is(err, ErrConflict) {
		t.Fatalf("second user linking same identity = %v, want ErrConflict", err)
	}
	if got, _ := s.GetUserByOIDCIdentity(ctx, "https://idp.example", "sub-1"); got.ID != "u1" {
		t.Fatalf("identity moved to %q", got.ID)
	}
}

func TestOIDCLinkRefusesSecondIdentityForSameUser(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-twice.db"))
	oidcUser(t, s, "u1", "alice", "hash", "", "")
	if err := s.LinkOIDCIdentity(ctx, "u1", "https://a.example", "sub-1", oidcNow, oidcAudit()); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkOIDCIdentity(ctx, "u1", "https://b.example", "sub-2", oidcNow, oidcAudit()); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("second link = %v, want ErrAlreadyLinked", err)
	}
}

func TestOIDCUnlinkRequiresPassword(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-unlink.db"))
	oidcUser(t, s, "oidc-only", "carol", "", "https://idp.example", "sub-c")
	if err := s.UnlinkOIDCIdentity(ctx, "oidc-only", oidcNow, oidcAudit()); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("unlink OIDC-only = %v, want ErrPasswordRequired", err)
	}
	oidcUser(t, s, "u1", "alice", "hash", "", "")
	if err := s.LinkOIDCIdentity(ctx, "u1", "https://idp.example", "sub-1", oidcNow, oidcAudit()); err != nil {
		t.Fatal(err)
	}
	if err := s.UnlinkOIDCIdentity(ctx, "u1", oidcNow, oidcAudit()); err != nil {
		t.Fatalf("unlink with password: %v", err)
	}
	if _, err := s.GetUserByOIDCIdentity(ctx, "https://idp.example", "sub-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("identity still resolves after unlink: %v", err)
	}
	if err := s.UnlinkOIDCIdentity(ctx, "u1", oidcNow, oidcAudit()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second unlink = %v, want ErrNotFound", err)
	}
}

func TestOIDCSchemaRejectsOIDCOnlyWithoutIdentity(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-check.db"))
	err := s.db.QueryRowContext(context.Background(),
		"INSERT INTO users (id, username, role, active, created_at, updated_at) VALUES ('x', 'nobody', 'user', 1, ?, ?)",
		oidcNow, oidcNow).Scan()
	if err == nil || strings.Contains(err.Error(), "no rows") {
		t.Fatalf("user with neither password nor identity accepted: %v", err)
	}
}

func oidcState(hash, purpose, now, expires string) OIDCLoginState {
	st := OIDCLoginState{
		StateHash: hash, ProviderID: "corp", Purpose: purpose,
		Nonce: strings.Repeat("n", 32), CodeVerifier: strings.Repeat("v", 43), ReturnTo: "/",
		BindingHash: strings.Repeat("b", 64), CreatedAt: now, ExpiresAt: expires,
	}
	if purpose == "link" {
		st.LinkUserID = "u1"
		st.LinkSessionHash = strings.Repeat("s", 64)
	}
	return st
}

// Consuming a flow clears the nonce and PKCE verifier from the row. The caller
// still receives them for the token exchange, but nothing is left in the table.
func TestOIDCLoginStateConsumeClearsSecretMaterial(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-clear.db"))
	st := oidcState(strings.Repeat("c", 64), "login", oidcNow, "2026-12-01T10:10:00.000Z")
	if err := s.CreateOIDCLoginState(ctx, st, 10, 0); err != nil {
		t.Fatal(err)
	}
	got, err := s.ConsumeOIDCLoginState(ctx, st.StateHash, oidcNow)
	if err != nil || got.Nonce != st.Nonce || got.CodeVerifier != st.CodeVerifier {
		t.Fatalf("consume = nonce %q verifier %q err=%v, want the stored values", got.Nonce, got.CodeVerifier, err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM oidc_login_states WHERE nonce IS NULL AND code_verifier IS NULL AND consumed_at IS NOT NULL"); n != 1 {
		t.Fatalf("consumed row still holds nonce or verifier (matches=%d)", n)
	}
}

// The schema refuses a pending row without its nonce and verifier, and a
// consumed row that still has them.
func TestOIDCLoginStateSecretsTieToConsumption(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-tie.db"))
	pending := oidcState(strings.Repeat("d", 64), "login", oidcNow, "2026-12-01T10:10:00.000Z")
	pending.Nonce = ""
	if err := s.CreateOIDCLoginState(ctx, pending, 10, 0); err == nil {
		t.Fatal("pending flow without a nonce was accepted")
	}
	st := oidcState(strings.Repeat("e", 64), "login", oidcNow, "2026-12-01T10:10:00.000Z")
	if err := s.CreateOIDCLoginState(ctx, st, 10, 0); err != nil {
		t.Fatal(err)
	}
	_, err := s.db.ExecContext(ctx,
		"UPDATE oidc_login_states SET consumed_at = ? WHERE state_hash = ?", oidcNow, st.StateHash)
	if err == nil {
		t.Fatal("consumed row that still holds its nonce was accepted")
	}
}

func TestOIDCLoginStateIsSingleUse(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-state.db"))
	oidcUser(t, s, "u1", "alice", "hash", "", "")
	st := oidcState(strings.Repeat("a", 64), "login", oidcNow, "2026-12-01T10:10:00.000Z")
	if err := s.CreateOIDCLoginState(ctx, st, 10, 0); err != nil {
		t.Fatal(err)
	}
	got, err := s.ConsumeOIDCLoginState(ctx, st.StateHash, oidcNow)
	if err != nil || got.Nonce != st.Nonce || got.CodeVerifier != st.CodeVerifier || got.ConsumedAt != oidcNow {
		t.Fatalf("first consume = %+v err=%v", got, err)
	}
	if _, err := s.ConsumeOIDCLoginState(ctx, st.StateHash, oidcNow); !errors.Is(err, ErrLoginStateUnusable) {
		t.Fatalf("replayed state = %v, want ErrLoginStateUnusable", err)
	}
}

func TestOIDCLoginStateRejectsExpiredAndUnknown(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-expiry.db"))
	st := oidcState(strings.Repeat("c", 64), "login", oidcNow, "2026-12-01T10:10:00.000Z")
	if err := s.CreateOIDCLoginState(ctx, st, 10, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeOIDCLoginState(ctx, st.StateHash, "2026-12-01T10:10:00.000Z"); !errors.Is(err, ErrLoginStateUnusable) {
		t.Fatalf("consume at expiry = %v, want ErrLoginStateUnusable", err)
	}
	if _, err := s.ConsumeOIDCLoginState(ctx, strings.Repeat("9", 64), oidcNow); !errors.Is(err, ErrLoginStateUnusable) {
		t.Fatalf("unknown state = %v, want ErrLoginStateUnusable", err)
	}
}

// One client address cannot use up the shared pending cap: its own flows are
// bounded, so another address can still start a sign-in.
func TestOIDCLoginStatePerClientCapLeavesOthersUsable(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-ip-cap.db"))
	expires := "2026-12-01T10:10:00.000Z"
	mk := func(i int, ip string) OIDCLoginState {
		st := oidcState(fmt.Sprintf("%064d", i+1), "login", oidcNow, expires)
		st.ClientIP = ip
		return st
	}
	for i := range 2 {
		if err := s.CreateOIDCLoginState(ctx, mk(i, "198.51.100.1"), 10, 2); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateOIDCLoginState(ctx, mk(2, "198.51.100.1"), 10, 2); !errors.Is(err, ErrLoginStateCapacityIP) {
		t.Fatalf("third flow from one client = %v, want ErrLoginStateCapacityIP", err)
	}
	if err := s.CreateOIDCLoginState(ctx, mk(3, "198.51.100.2"), 10, 2); err != nil {
		t.Fatalf("another client blocked by the first: %v", err)
	}
	// Consuming one of the first client's flows frees a slot for it.
	if _, err := s.ConsumeOIDCLoginState(ctx, fmt.Sprintf("%064d", 1), oidcNow); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOIDCLoginState(ctx, mk(4, "198.51.100.1"), 10, 2); err != nil {
		t.Fatalf("slot not freed by consume: %v", err)
	}
}

func TestOIDCLoginStateCapacityAndPurge(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "oidc-cap.db"))
	expires := "2026-12-01T10:10:00.000Z"
	for i := range 2 {
		st := oidcState(fmt.Sprintf("%064d", i+1), "login", oidcNow, expires)
		if err := s.CreateOIDCLoginState(ctx, st, 2, 0); err != nil {
			t.Fatal(err)
		}
	}
	over := oidcState(fmt.Sprintf("%064d", 3), "login", oidcNow, expires)
	if err := s.CreateOIDCLoginState(ctx, over, 2, 0); !errors.Is(err, ErrLoginStateCapacity) {
		t.Fatalf("third pending state = %v, want ErrLoginStateCapacity", err)
	}
	later := "2026-12-01T10:20:00.000Z"
	if n, err := s.CountPendingOIDCLoginStates(ctx, later); err != nil || n != 0 {
		t.Fatalf("pending after expiry = %d err=%v, want 0", n, err)
	}
	if n, err := s.PurgeOIDCLoginStates(ctx, later); err != nil || n != 2 {
		t.Fatalf("purge = %d err=%v, want 2", n, err)
	}
}
