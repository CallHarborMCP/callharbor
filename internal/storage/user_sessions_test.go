package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

const testCSRF = "csrf-csrf-csrf-csrf-csrf-csrf-csrf-csrf"

// hash64 returns a 64-character string standing in for a session token hash.
func hash64(seed string) string {
	out := make([]byte, 64)
	for i := range out {
		out[i] = seed[i%len(seed)]
	}
	return string(out)
}

// seedSessionUsers inserts an admin, alice and bob. Alice has two live web
// sessions and one live OAuth grant family; bob has none.
func seedSessionUsers(t *testing.T, s *Store) {
	t.Helper()
	execSeed(t, s,
		`INSERT INTO users (id, username, role, password_hash, active, created_at, updated_at) VALUES
			('admin', 'admin', 'admin', 'hash', 1, '`+testTime+`', '`+testTime+`'),
			('alice', 'alice', 'user', 'hash', 1, '`+testTime+`', '`+testTime+`'),
			('bob', 'bob', 'user', 'hash', 1, '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO sessions (token_hash, csrf_token, user_id, created_at, last_seen_at, expires_at) VALUES
			('`+hash64("a1")+`', '`+testCSRF+`', 'alice', '`+testTime+`', '`+testTime+`', '2026-11-23T22:00:00.000Z'),
			('`+hash64("a2")+`', '`+testCSRF+`', 'alice', '`+testTime+`', '`+testTime+`', '2026-11-23T22:00:00.000Z')`,
		`INSERT INTO oauth_clients (client_id, source, redirect_uris_json, created_at, updated_at) VALUES
			('https://client.example.test', 'metadata_document', '[]', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO oauth_grants (id, user_id, client_id, resource, scopes, created_at) VALUES
			('g-alice', 'alice', 'https://client.example.test', 'https://r.example.test', 'mcp:read', '`+testTime+`')`,
	)
}

func TestRevokeUserSessionsEndsSessionsAndGrantsAtomicallyWithCounts(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "revoke.db"))
	seedSessionUsers(t, s)

	var audited SessionRevocation
	got, err := s.RevokeUserSessions(ctx, "alice", testTime, func(n SessionRevocation) AuditEvent {
		audited = n
		return AuditEvent{OccurredAt: testTime, ActorUserID: "admin", ActorRole: "admin", TargetUserID: "alice",
			Action: "user.sessions_revoked", ResourceType: "user", ResourceID: "alice", Outcome: "success", DetailJSON: "{}"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Sessions != 2 || got.OAuthGrants != 1 || audited != got {
		t.Fatalf("counts = %+v, audited %+v", got, audited)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sessions WHERE user_id = 'alice' AND revoked_at = ?", testTime); n != 2 {
		t.Fatalf("alice sessions revoked = %d, want 2", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM oauth_grants WHERE id = 'g-alice' AND revoked_at = ?", testTime); n != 1 {
		t.Fatal("alice grant family not revoked")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sessions WHERE user_id = 'bob' AND revoked_at IS NOT NULL"); n != 0 {
		t.Fatal("another user's session was revoked")
	}
}

func TestRevokeUserSessionsUnknownUserChangesNothing(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "revoke-missing.db"))
	seedSessionUsers(t, s)
	called := false
	_, err := s.RevokeUserSessions(ctx, "nobody", testTime, func(SessionRevocation) AuditEvent {
		called = true
		return AuditEvent{}
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if called {
		t.Fatal("audit built for an unknown user")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sessions WHERE revoked_at IS NOT NULL"); n != 0 {
		t.Fatal("sessions changed for an unknown user")
	}
}

func TestRevokeUserSessionsAuditFailureRollsBackRevocation(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "revoke-rollback.db"))
	seedSessionUsers(t, s)
	// An audit row with an invalid outcome fails the CHECK constraint, so the
	// whole transaction must roll back, including the session update.
	_, err := s.RevokeUserSessions(ctx, "alice", testTime, func(SessionRevocation) AuditEvent {
		return AuditEvent{OccurredAt: testTime, Action: "user.sessions_revoked", ResourceType: "user", Outcome: "bogus", DetailJSON: "{}"}
	})
	if err == nil {
		t.Fatal("expected audit failure")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sessions WHERE revoked_at IS NOT NULL"); n != 0 {
		t.Fatal("session revoked without its audit row")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM oauth_grants WHERE revoked_at IS NOT NULL"); n != 0 {
		t.Fatal("grant revoked without its audit row")
	}
}

func TestCountActiveSessionsExcludesRevokedExpiredAndIdle(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "count.db"))
	seedSessionUsers(t, s)
	now := "2026-11-23T10:00:00.000Z"
	cutoff := "2026-11-23T09:30:00.000Z"
	execSeed(t, s,
		// idle: last seen before the cutoff
		`INSERT INTO sessions (token_hash, csrf_token, user_id, created_at, last_seen_at, expires_at) VALUES
			('`+hash64("b1")+`', '`+testCSRF+`', 'bob', '`+testTime+`', '2026-11-23T09:00:00.000Z', '2026-11-23T22:00:00.000Z')`,
		// expired: past the absolute expiry
		`INSERT INTO sessions (token_hash, csrf_token, user_id, created_at, last_seen_at, expires_at) VALUES
			('`+hash64("b2")+`', '`+testCSRF+`', 'bob', '`+testTime+`', '`+testTime+`', '2026-11-23T09:59:00.000Z')`,
		// revoked
		`INSERT INTO sessions (token_hash, csrf_token, user_id, created_at, last_seen_at, expires_at, revoked_at) VALUES
			('`+hash64("b3")+`', '`+testCSRF+`', 'bob', '`+testTime+`', '`+testTime+`', '2026-11-23T22:00:00.000Z', '`+testTime+`')`,
		// live
		`INSERT INTO sessions (token_hash, csrf_token, user_id, created_at, last_seen_at, expires_at) VALUES
			('`+hash64("b4")+`', '`+testCSRF+`', 'bob', '`+testTime+`', '`+testTime+`', '2026-11-23T22:00:00.000Z')`,
	)
	counts, err := s.CountActiveSessionsByUser(ctx, now, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if counts["bob"] != 1 {
		t.Fatalf("bob active sessions = %d, want 1 (only the live one)", counts["bob"])
	}
	if counts["alice"] != 2 {
		t.Fatalf("alice active sessions = %d, want 2", counts["alice"])
	}
}

func TestCountLiveOAuthGrantsExcludesRevoked(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "grants.db"))
	seedSessionUsers(t, s)
	execSeed(t, s, `INSERT INTO oauth_grants (id, user_id, client_id, resource, scopes, created_at, revoked_at) VALUES
		('g-old', 'alice', 'https://client.example.test', 'https://r.example.test', 'mcp:read', '`+testTime+`', '`+testTime+`')`)
	counts, err := s.CountLiveOAuthGrantsByUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts["alice"] != 1 {
		t.Fatalf("alice live grants = %d, want 1", counts["alice"])
	}
	if _, ok := counts["bob"]; ok {
		t.Fatal("bob has no grants and must be absent")
	}
}
