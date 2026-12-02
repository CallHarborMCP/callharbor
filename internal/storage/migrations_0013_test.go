package storage

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMigration0013AddsAIProfileSettings(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "m13.db"))
	seedTenants(t, s)
	ctx := context.Background()

	for _, col := range []string{"is_default", "connectivity_status", "connectivity_reason", "connectivity_checked_at", "handshake_timeout_seconds", "api_key_owned"} {
		if n := scalarInt(t, s, "SELECT COUNT(*) FROM pragma_table_info('ai_profiles') WHERE name = ?", col); n != 1 {
			t.Fatalf("ai_profiles.%s missing", col)
		}
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'ai_profiles_one_default_idx'"); n != 1 {
		t.Fatal("ai_profiles_one_default_idx missing")
	}

	// seedTenants runs after the migration, so alice-ai has no default here. The
	// backfill itself is covered in ai_profiles_default_test.go. Creating a second
	// profile promotes the sole existing profile and leaves the new one unset.
	if n := scalarInt(t, s, "SELECT is_default FROM ai_profiles WHERE id = 'alice-ai'"); n != 0 {
		t.Fatalf("seeded profile is_default = %d, want 0 (seeded after migrate)", n)
	}
	if err := s.CreateAIProfile(ctx, aiProfile("alice-m13", "alice", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatalf("create: %v", err)
	}
	if n := scalarInt(t, s, "SELECT is_default FROM ai_profiles WHERE id = 'alice-ai'"); n != 1 {
		t.Fatalf("sole profile lost its call target when a second was added: is_default = %d", n)
	}
	if n := scalarInt(t, s, "SELECT is_default FROM ai_profiles WHERE id = 'alice-m13'"); n != 0 {
		t.Fatalf("is_default = %d, want 0 for a second profile", n)
	}
	if n := scalarInt(t, s, "SELECT handshake_timeout_seconds FROM ai_profiles WHERE id = 'alice-m13'"); n != 10 {
		t.Fatalf("handshake_timeout_seconds = %d, want 10", n)
	}
	if n := scalarInt(t, s, "SELECT api_key_owned FROM ai_profiles WHERE id = 'alice-m13'"); n != 0 {
		t.Fatalf("api_key_owned = %d, want 0 for a profile with no sealed key", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM ai_profiles WHERE connectivity_status = 'unknown' AND connectivity_reason = '' AND connectivity_checked_at IS NULL AND id = 'alice-m13'"); n != 1 {
		t.Fatal("connectivity defaults wrong")
	}
}

func TestMigration0013Checks(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "m13check.db"))
	seedTenants(t, s)
	ctx := context.Background()
	for _, id := range []string{"alice-c1", "alice-c2"} {
		if err := s.CreateAIProfile(ctx, aiProfile(id, "alice", "live_ws", "wss://ai.example.test/live")); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) error {
		_, err := s.db.ExecContext(ctx, q, args...)
		return err
	}
	// Creating alice-c1 promoted the seeded sole profile. Clear defaults so this
	// test checks the index alone, not the create rule.
	if err := exec("UPDATE ai_profiles SET is_default = 0 WHERE owner_user_id = 'alice'"); err != nil {
		t.Fatal(err)
	}
	if err := exec("UPDATE ai_profiles SET is_default = 1 WHERE id = 'alice-c1'"); err != nil {
		t.Fatalf("first default rejected: %v", err)
	}
	if err := exec("UPDATE ai_profiles SET is_default = 1 WHERE id = 'alice-c2'"); err == nil {
		t.Fatal("second default for one owner accepted")
	}
	if err := exec("UPDATE ai_profiles SET is_default = 2 WHERE id = 'alice-c2'"); err == nil {
		t.Fatal("is_default outside 0/1 accepted")
	}
	if err := exec("UPDATE ai_profiles SET connectivity_status = 'bogus' WHERE id = 'alice-c2'"); err == nil {
		t.Fatal("unknown connectivity status accepted")
	}
	if err := exec("UPDATE ai_profiles SET handshake_timeout_seconds = 1 WHERE id = 'alice-c2'"); err == nil {
		t.Fatal("handshake timeout below 2 accepted")
	}
	if err := exec("UPDATE ai_profiles SET handshake_timeout_seconds = 31 WHERE id = 'alice-c2'"); err == nil {
		t.Fatal("handshake timeout above 30 accepted")
	}
	if err := exec("UPDATE ai_profiles SET handshake_timeout_seconds = 30, connectivity_status = 'verified' WHERE id = 'alice-c2'"); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if err := exec("UPDATE ai_profiles SET api_key_owned = 2 WHERE id = 'alice-c2'"); err == nil {
		t.Fatal("api_key_owned outside 0/1 accepted")
	}
	if err := exec("UPDATE ai_profiles SET api_key_owned = 1 WHERE id = 'alice-c2'"); err != nil {
		t.Fatalf("api_key_owned 1 rejected: %v", err)
	}
}

func TestMigration0013RollbackRestoresPriorSchema(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "m13down.db"))
	if err := s.MigrateDown(ctx, 12); err != nil {
		t.Fatalf("rollback 0013: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 12 {
		t.Fatalf("schema after rollback = %d, want 12", v)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM pragma_table_info('ai_profiles') WHERE name IN ('is_default', 'connectivity_status', 'connectivity_reason', 'connectivity_checked_at', 'handshake_timeout_seconds', 'api_key_owned')"); n != 0 {
		t.Fatalf("0013 columns survived rollback: %d", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE name = 'ai_profiles_one_default_idx'"); n != 0 {
		t.Fatal("default index survived rollback")
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE name = 'ai_profiles_one_default_idx'"); n != 1 {
		t.Fatal("default index missing after re-migrate")
	}
}
