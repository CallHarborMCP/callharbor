package storage

import (
	"context"
	"path/filepath"
	"testing"
)

// rollbackTo12 rolls the schema back to 0012 and keeps the rows. A profile
// inserted afterwards is a legacy row with no default, the shape an upgraded
// install has before 0013 runs.
func rollbackTo12(t *testing.T, s *Store) {
	t.Helper()
	if err := s.MigrateDown(context.Background(), 12); err != nil {
		t.Fatalf("rollback 0013: %v", err)
	}
}

func insertLegacyProfile(t *testing.T, s *Store, id, owner string) {
	t.Helper()
	execSeed(t, s, `INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, created_at, updated_at) VALUES
		('`+id+`', '`+owner+`', '`+id+`', 'live_ws', 'https://ai.example.test', 'm', 'v', '`+testTime+`', '`+testTime+`')`)
}

// TestMigration0013BackfillsSingleProfileOwner: an owner who already had exactly
// one profile was calling with it. The upgrade makes that profile the default,
// so make_call does not become ambiguous after the upgrade.
func TestMigration0013BackfillsSingleProfileOwner(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "backfill1.db"))
	seedTenants(t, s)
	rollbackTo12(t, s)
	ctx := context.Background()
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}
	if n := scalarInt(t, s, "SELECT is_default FROM ai_profiles WHERE id = 'alice-ai'"); n != 1 {
		t.Fatalf("alice single-profile default = %d, want 1", n)
	}
	if n := scalarInt(t, s, "SELECT is_default FROM ai_profiles WHERE id = 'bob-ai'"); n != 1 {
		t.Fatalf("bob single-profile default = %d, want 1", n)
	}
}

// TestMigration0013LeavesMultiProfileOwnerWithoutDefault: an owner with several
// profiles has no obvious default, so the upgrade must not pick one. Their
// calls stay ambiguous until they choose a default.
func TestMigration0013LeavesMultiProfileOwnerWithoutDefault(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "backfill2.db"))
	seedTenants(t, s)
	rollbackTo12(t, s)
	insertLegacyProfile(t, s, "alice-ai-2", "alice")
	ctx := context.Background()
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM ai_profiles WHERE owner_user_id = 'alice' AND is_default = 1"); n != 0 {
		t.Fatalf("multi-profile owner got %d default profiles, want 0", n)
	}
	if n := scalarInt(t, s, "SELECT is_default FROM ai_profiles WHERE id = 'bob-ai'"); n != 1 {
		t.Fatalf("single-profile owner next to a multi-profile owner default = %d, want 1", n)
	}
}

// TestCreatePromotesSoleProfileWhenNoDefault: an owner with one profile and no
// default is calling with that profile. Adding a second must keep the original
// as the default. The new profile must not take it.
func TestCreatePromotesSoleProfileWhenNoDefault(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "create-keep.db"))
	seedProfiles(t, s)
	ctx := context.Background()
	// alice-ai is the only profile and has no default, as a legacy row would.
	if err := s.CreateAIProfile(ctx, aiProfile("alice-second", "alice", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatal(err)
	}
	if n := scalarInt(t, s, "SELECT is_default FROM ai_profiles WHERE id = 'alice-ai'"); n != 1 {
		t.Fatalf("original profile lost its call target when a second was added: is_default = %d", n)
	}
	if n := scalarInt(t, s, "SELECT is_default FROM ai_profiles WHERE id = 'alice-second'"); n != 0 {
		t.Fatalf("new profile took the default without being chosen: is_default = %d", n)
	}
}

// TestCreateDoesNotPromoteAmongMultipleProfiles: with several profiles and no
// default, creating another must not choose one. The owner stays ambiguous
// until they pick a default.
func TestCreateDoesNotPromoteAmongMultipleProfiles(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "create-multi.db"))
	seedProfiles(t, s)
	insertLegacyProfile(t, s, "alice-ai-2", "alice")
	ctx := context.Background()
	if err := s.CreateAIProfile(ctx, aiProfile("alice-third", "alice", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatal(err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM ai_profiles WHERE owner_user_id = 'alice' AND is_default = 1"); n != 0 {
		t.Fatalf("create chose a default among several profiles: %d defaults", n)
	}
}

// TestCreateFirstProfileBecomesDefault: an owner with no profiles gets the new
// one as default, the behaviour the API already documents.
func TestCreateFirstProfileBecomesDefault(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "create-first.db"))
	seedProfiles(t, s)
	ctx := context.Background()
	execSeed(t, s, "DELETE FROM ai_profiles WHERE owner_user_id = 'bob'")
	if err := s.CreateAIProfile(ctx, aiProfile("bob-first", "bob", "live_ws", "wss://ai.example.test/live")); err != nil {
		t.Fatal(err)
	}
	if n := scalarInt(t, s, "SELECT is_default FROM ai_profiles WHERE id = 'bob-first'"); n != 1 {
		t.Fatalf("first profile default = %d, want 1", n)
	}
}
