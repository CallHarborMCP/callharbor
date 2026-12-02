package storage

import (
	"context"
	"path/filepath"
	"testing"
)

// openAtVersion14 returns a store migrated to 0014 with the tenant fixtures
// loaded, so the 0015 rebuild runs against rows written by the old schema.
func openAtVersion14(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "m15.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateDown(ctx, 14); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 14 {
		t.Fatalf("schema version = %d, want 14", v)
	}
	seedTenants(t, s)
	return s
}

// calls0015Triggers are the triggers on calls that must exist after 0015. The
// first three predate it and must survive the rebuild.
var calls0015Triggers = []string{
	"calls_guarded_delete",
	"calls_telephony_access_insert",
	"calls_telephony_access_update",
	"calls_ai_access_insert",
	"calls_ai_access_update",
	"calls_task_outcome_consistent_insert",
	"calls_task_outcome_consistent_update",
	"calls_task_outcome_write_once",
}

func TestMigration0015RebuildsCallsAndKeepsExistingRows(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion14(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate to head: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v < 15 {
		t.Fatalf("schema version = %d, want at least 15", v)
	}
	if n := scalarInt(t, s, "PRAGMA foreign_keys"); n != 1 {
		t.Fatalf("foreign_keys after migration = %d, want 1", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM pragma_foreign_key_check"); n != 0 {
		t.Fatalf("foreign_key_check violations after migration = %d, want 0", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM calls WHERE id = 'alice-call' AND ai_profile_id = 'alice-ai' AND telephony_profile_id = 'alice-tel'"); n != 1 {
		t.Fatalf("existing call lost or altered during rebuild: %d rows", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ('calls_owner_created_idx', 'calls_owner_status_idx', 'calls_outcome_pending_idx')"); n != 3 {
		t.Fatalf("calls indexes present = %d, want 3", n)
	}
	for _, name := range calls0015Triggers {
		if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name = ?", name); n != 1 {
			t.Fatalf("trigger %s missing after rebuild", name)
		}
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'ai_profile_grants'"); n != 1 {
		t.Fatal("ai_profile_grants table missing")
	}
	// The guarded delete still refuses a direct delete.
	expectExecError(t, s, "DELETE FROM calls WHERE id = 'alice-call'")
	// Child tables keep referencing calls and still enforce it.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO call_events (call_id, owner_user_id, seq, kind, occurred_at, recorded_at)
		VALUES ('alice-call', 'alice', 1, 'created', '`+testTime+`', '`+testTime+`')`); err != nil {
		t.Fatalf("child event insert after rebuild: %v", err)
	}
	expectExecError(t, s, `INSERT INTO call_events (call_id, owner_user_id, seq, kind, occurred_at, recorded_at)
		VALUES ('missing-call', 'alice', 1, 'created', '`+testTime+`', '`+testTime+`')`)
}

func TestMigration0015AIProfileAccessRules(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion14(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// alice grants her AI profile to bob. Grants are inserted directly here;
	// the service layer enforces the admin-owner rule on the API path.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO ai_profile_grants (profile_id, grantee_user_id, granted_by_user_id, created_at)
		VALUES ('alice-ai', 'bob', 'alice', ?)`, testTime); err != nil {
		t.Fatalf("grant insert: %v", err)
	}
	// bob places a call with alice's granted AI profile and his own telephony profile.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO calls
		(id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
		VALUES ('bob-via-ai-grant', 'bob', 'bob-tel', 'alice-ai', 'kg', '+14155550112', 'queued', 300, ?, ?)`,
		testTime, testTime); err != nil {
		t.Fatalf("grantee call insert with granted AI profile: %v", err)
	}
	// alice-ai2 is owned by alice and never granted. bob may not place a call with it.
	execSeed(t, s, `INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, created_at, updated_at)
		VALUES ('alice-ai2', 'alice', 'other', 'live_ws', 'https://ai.example.test', 'm', 'v', '`+testTime+`', '`+testTime+`')`)
	expectExecError(t, s, `INSERT INTO calls
		(id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
		VALUES ('bob-ungranted', 'bob', 'bob-tel', 'alice-ai2', 'ku', '+14155550113', 'queued', 300, ?, ?)`,
		testTime, testTime)
	// A profile that does not exist is refused by the plain foreign key.
	expectExecError(t, s, `INSERT INTO calls
		(id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
		VALUES ('bob-missing-ai', 'bob', 'bob-tel', 'no-such-ai', 'kx', '+14155550114', 'queued', 300, ?, ?)`,
		testTime, testTime)
	// Update of ai_profile_id is guarded: bob's granted call may not move to the ungranted profile.
	expectExecError(t, s, "UPDATE calls SET ai_profile_id = 'alice-ai2' WHERE id = 'bob-via-ai-grant'")
	// A profile referenced by a call cannot be deleted.
	expectExecError(t, s, "DELETE FROM ai_profiles WHERE id = 'alice-ai'")
	// Telephony access is still enforced by its trigger.
	expectExecError(t, s, `INSERT INTO calls
		(id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
		VALUES ('bob-alice-tel', 'bob', 'alice-tel', 'bob-ai', 'kt', '+14155550115', 'queued', 300, ?, ?)`,
		testTime, testTime)
	// Owner-scoped idempotency is still unique.
	expectExecError(t, s, `INSERT INTO calls
		(id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
		VALUES ('bob-dup', 'bob', 'bob-tel', 'bob-ai', 'kg', '+14155550116', 'queued', 300, ?, ?)`,
		testTime, testTime)
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM pragma_foreign_key_check"); n != 0 {
		t.Fatalf("foreign_key_check violations = %d, want 0", n)
	}
}

// Deleting a profile removes its grants, so a grant cannot outlive its profile.
func TestMigration0015GrantsCascadeWithProfile(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion14(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	execSeed(t, s, `INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, created_at, updated_at)
		VALUES ('bob-spare-ai', 'bob', 'spare', 'live_ws', 'https://ai.example.test', 'm', 'v', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO ai_profile_grants (profile_id, grantee_user_id, granted_by_user_id, created_at)
		VALUES ('bob-spare-ai', 'alice', 'bob', '`+testTime+`')`)
	if _, err := s.db.ExecContext(ctx, "DELETE FROM ai_profiles WHERE id = 'bob-spare-ai'"); err != nil {
		t.Fatalf("delete unused profile with grant: %v", err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM ai_profile_grants WHERE profile_id = 'bob-spare-ai'"); n != 0 {
		t.Fatalf("grant survived profile delete: %d", n)
	}
}

func TestMigration0015RollbackRefusedWhileGranteeCallExists(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion14(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	execSeed(t, s, `INSERT INTO ai_profile_grants (profile_id, grantee_user_id, granted_by_user_id, created_at)
		VALUES ('alice-ai', 'bob', 'alice', '`+testTime+`')`,
		`INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
		VALUES ('bob-via-ai-grant', 'bob', 'bob-tel', 'alice-ai', 'kg', '+14155550112', 'queued', 300, '`+testTime+`', '`+testTime+`')`)

	if err := s.MigrateDown(ctx, 14); err == nil {
		t.Fatal("rollback succeeded while a grantee call uses an unowned AI profile")
	}
	if v, _ := s.SchemaVersion(ctx); v != 15 {
		t.Fatalf("schema version after refused rollback = %d, want 15", v)
	}
	if n := scalarInt(t, s, "PRAGMA foreign_keys"); n != 1 {
		t.Fatalf("foreign_keys after refused rollback = %d, want 1", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM calls"); n != 2 {
		t.Fatalf("calls after refused rollback = %d, want 2", n)
	}
}

func TestMigration0015RollbackRestoresOwnerScopedAIKey(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion14(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateDown(ctx, 14); err != nil {
		t.Fatalf("rollback with owner-only calls: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 14 {
		t.Fatalf("schema version = %d, want 14", v)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM calls WHERE id = 'alice-call'"); n != 1 {
		t.Fatalf("call lost on rollback: %d rows", n)
	}
	if n := scalarInt(t, s, "PRAGMA foreign_keys"); n != 1 {
		t.Fatalf("foreign_keys after rollback = %d, want 1", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'ai_profile_grants'"); n != 0 {
		t.Fatal("ai_profile_grants survived rollback")
	}
	// The composite owner key is restored: a call may not name another owner's profile.
	expectExecError(t, s, `INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
		VALUES ('bob-wrong-ai', 'bob', 'bob-tel', 'alice-ai', 'kw', '+14155550117', 'queued', 300, '`+testTime+`', '`+testTime+`')`)
}

func TestMigration0015RoundTripKeepsCallRowsAndOutcomeTriggers(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion14(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// Outcome fields are set together. A partial update is refused after rebuild.
	expectExecError(t, s, "UPDATE calls SET outcome = 'success' WHERE id = 'alice-call'")
	if err := s.MigrateDown(ctx, 14); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM calls"); n != 1 {
		t.Fatalf("calls after round trip = %d, want 1", n)
	}
	for _, name := range calls0015Triggers {
		if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name = ?", name); n != 1 {
			t.Fatalf("trigger %s missing after round trip", name)
		}
	}
}
