package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// seedOwner adds a user with no AI profiles, so the first create is the first
// profile. seedTenants already gives alice and bob one profile each.
func seedOwner(t *testing.T, s *Store, id string) {
	t.Helper()
	execSeed(t, s, `INSERT INTO users (id, username, role, password_hash, created_at, updated_at)
		VALUES ('`+id+`', '`+id+`', 'user', 'hash', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO secrets (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at)
		VALUES ('`+id+`-ai-key', '`+id+`', 'ai', 'ai_api_key', x'00', x'00', 1, '`+testTime+`')`)
}

// TestAIProfileFirstCreateBecomesDefault: the first profile an owner creates is
// the default, a later one is not, and a default can move atomically.
func TestAIProfileFirstCreateBecomesDefault(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-default.db"))
	seedTenants(t, s)
	seedOwner(t, s, "carol")
	ctx := context.Background()

	if err := s.CreateAIProfile(ctx, aiProfile("carol-d1", "carol", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAIProfile(ctx, aiProfile("carol-d2", "carol", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatal(err)
	}
	first, _ := s.GetAIProfile(ctx, "carol", "carol-d1")
	second, _ := s.GetAIProfile(ctx, "carol", "carol-d2")
	if !first.IsDefault || second.IsDefault {
		t.Fatalf("defaults = %v/%v, want true/false", first.IsDefault, second.IsDefault)
	}
	if err := s.SetDefaultAIProfile(ctx, "carol", "carol-d2"); err != nil {
		t.Fatalf("SetDefaultAIProfile: %v", err)
	}
	first, _ = s.GetAIProfile(ctx, "carol", "carol-d1")
	second, _ = s.GetAIProfile(ctx, "carol", "carol-d2")
	if first.IsDefault || !second.IsDefault {
		t.Fatalf("after move defaults = %v/%v, want false/true", first.IsDefault, second.IsDefault)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM ai_profiles WHERE owner_user_id = 'carol' AND is_default = 1"); n != 1 {
		t.Fatalf("carol has %d defaults, want 1", n)
	}
}

// TestAIProfileSetDefaultIsOwnerScoped: another owner's profile cannot be made
// default, and the owner's own default is left alone when it fails.
func TestAIProfileSetDefaultIsOwnerScoped(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-default-scope.db"))
	seedTenants(t, s)
	seedOwner(t, s, "carol")
	ctx := context.Background()
	if err := s.CreateAIProfile(ctx, aiProfile("carol-s1", "carol", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAIProfile(ctx, aiProfile("alice-s1", "alice", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultAIProfile(ctx, "alice", "carol-s1"); !errors.Is(err, ErrAIProfileNotFound) {
		t.Fatalf("cross-owner default err = %v, want ErrAIProfileNotFound", err)
	}
	carol, _ := s.GetAIProfile(ctx, "carol", "carol-s1")
	if !carol.IsDefault {
		t.Fatal("refused cross-owner move changed carol's default")
	}
}

// TestAIProfileUpdateResetsConnectivity: an edit returns the profile to unknown,
// and a stale validation cannot mark the edited settings.
func TestAIProfileUpdateResetsConnectivity(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-conn.db"))
	seedTenants(t, s)
	ctx := context.Background()
	if err := s.CreateAIProfile(ctx, aiProfile("alice-c", "alice", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatal(err)
	}
	const v1 = "2026-12-01T10:00:00.000Z"
	if err := s.SetAIConnectivity(ctx, "alice", "alice-c", testTime, AIConnectivityVerified, "", v1); err != nil {
		t.Fatalf("SetAIConnectivity: %v", err)
	}
	got, _ := s.GetAIProfile(ctx, "alice", "alice-c")
	if got.ConnectivityStatus != AIConnectivityVerified || got.ConnectivityCheckedAt != v1 {
		t.Fatalf("connectivity = %+v", got)
	}

	// A stale expectation (updated_at moved) must not write.
	if err := s.SetAIConnectivity(ctx, "alice", "alice-c", "2000-01-01T00:00:00.000Z", AIConnectivityFailed, "unreachable", v1); !errors.Is(err, ErrAIProfileChanged) {
		t.Fatalf("stale write err = %v, want ErrAIProfileChanged", err)
	}
	if err := s.SetAIConnectivity(ctx, "bob", "alice-c", testTime, AIConnectivityFailed, "unreachable", v1); !errors.Is(err, ErrAIProfileNotFound) {
		t.Fatalf("cross-owner write err = %v, want ErrAIProfileNotFound", err)
	}

	upd := got
	upd.Model = "other-model"
	upd.UpdatedAt = "2026-12-01T11:00:00.000Z"
	if err := s.UpdateAIProfile(ctx, upd); err != nil {
		t.Fatalf("UpdateAIProfile: %v", err)
	}
	got, _ = s.GetAIProfile(ctx, "alice", "alice-c")
	if got.ConnectivityStatus != AIConnectivityUnknown || got.ConnectivityReason != "" || got.ConnectivityCheckedAt != "" {
		t.Fatalf("update did not reset connectivity: %+v", got)
	}
}

// TestAIProfileDeleteRemovesOwnedKey: deleting a profile removes a key the
// profile routes sealed (api_key_owned) in the same transaction, and reports the
// removed secret id.
func TestAIProfileDeleteRemovesOwnedKey(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-del.db"))
	seedTenants(t, s)
	ctx := context.Background()
	p := aiProfile("alice-del", "alice", "live_ws", "wss://ai.example.test/live")
	p.APIKeyOwned = true
	if err := s.CreateAIProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	removed, err := s.DeleteAIProfile(ctx, "alice", "alice-del")
	if err != nil {
		t.Fatalf("DeleteAIProfile: %v", err)
	}
	if removed != p.APISecretID {
		t.Fatalf("removed secret = %q, want %q", removed, p.APISecretID)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM secrets WHERE id = ?", p.APISecretID); n != 0 {
		t.Fatal("owned ai key survived profile delete")
	}
}

// TestAIProfileDeleteKeepsBoundKey: a key bound through api_secret_id is the
// caller's own secret. Deleting the profile must not remove it.
func TestAIProfileDeleteKeepsBoundKey(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-del-bound.db"))
	seedTenants(t, s)
	ctx := context.Background()
	p := aiProfile("alice-bound", "alice", "live_ws", "wss://ai.example.test/live")
	if err := s.CreateAIProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteAIProfile(ctx, "alice", "alice-bound"); err != nil {
		t.Fatalf("DeleteAIProfile: %v", err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM secrets WHERE id = ?", p.APISecretID); n != 1 {
		t.Fatal("bound ai key deleted with the profile")
	}
}

// TestAIProfileDeleteOwnerScopedAndNotFound: another owner's profile is not
// deleted, and the error does not reveal it.
func TestAIProfileDeleteOwnerScopedAndNotFound(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-del-scope.db"))
	seedTenants(t, s)
	ctx := context.Background()
	if err := s.CreateAIProfile(ctx, aiProfile("alice-keep", "alice", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteAIProfile(ctx, "bob", "alice-keep"); !errors.Is(err, ErrAIProfileNotFound) {
		t.Fatalf("cross-owner delete err = %v, want ErrAIProfileNotFound", err)
	}
	if _, err := s.GetAIProfile(ctx, "alice", "alice-keep"); err != nil {
		t.Fatalf("cross-owner delete removed the profile: %v", err)
	}
}

// TestAIProfileCreateConflictsOnName: a second profile with the same name for
// one owner is a conflict, not an internal error.
func TestAIProfileCreateConflictsOnName(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-name.db"))
	seedTenants(t, s)
	ctx := context.Background()
	a := aiProfile("alice-n1", "alice", "live_ws", "wss://ai.example.test/live")
	a.Name = "Support"
	if err := s.CreateAIProfile(ctx, a); err != nil {
		t.Fatal(err)
	}
	b := aiProfile("alice-n2", "alice", "live_ws", "wss://ai.example.test/live")
	b.Name = "Support"
	if err := s.CreateAIProfile(ctx, b); !errors.Is(err, ErrAIProfileConflict) {
		t.Fatalf("duplicate name err = %v, want ErrAIProfileConflict", err)
	}
}

// TestDeleteAIProfileInUseIsRefusedAndKeepsKey: seedTenants gives alice a call
// that references alice-ai. Delete returns ErrAIProfileInUse, and the profile and
// its key both survive.
func TestDeleteAIProfileInUseIsRefusedAndKeepsKey(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-inuse.db"))
	seedTenants(t, s)
	ctx := context.Background()

	if n := scalarInt(t, s, "SELECT COUNT(*) FROM calls WHERE ai_profile_id = 'alice-ai'"); n < 1 {
		t.Fatalf("seed has no call referencing alice-ai (n=%d)", n)
	}
	if _, err := s.DeleteAIProfile(ctx, "alice", "alice-ai"); !errors.Is(err, ErrAIProfileInUse) {
		t.Fatalf("delete in use = %v, want ErrAIProfileInUse", err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM ai_profiles WHERE id = 'alice-ai'"); n != 1 {
		t.Fatalf("in-use profile rows = %d, want 1", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM secrets WHERE id = 'alice-ai-key'"); n != 1 {
		t.Fatalf("key of an in-use profile was removed: rows = %d", n)
	}
}
