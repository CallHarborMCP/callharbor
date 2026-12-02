package storage

import (
	"context"
	"path/filepath"
	"testing"
)

// audit0014Indexes are the indexes migration 0014 adds for the audit log read.
var audit0014Indexes = []string{"audit_events_target_id_idx", "audit_events_actor_id_idx", "audit_events_action_id_idx"}

func countAudit0014Indexes(t *testing.T, s *Store) int {
	t.Helper()
	n := 0
	for _, name := range audit0014Indexes {
		n += scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", name)
	}
	return n
}

func TestMigration0014AddsAuditReadIndexes(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "m14.db"))
	if n := countAudit0014Indexes(t, s); n != 3 {
		t.Fatalf("audit read indexes present = %d, want 3", n)
	}
	// Each index ends in id, so the keyset ORDER BY needs no sort step.
	for _, name := range audit0014Indexes {
		if n := scalarInt(t, s, "SELECT COUNT(*) FROM pragma_index_info(?) WHERE name = 'id'", name); n != 1 {
			t.Fatalf("%s does not cover id", name)
		}
	}
}

// TestMigration0014DownUpRoundTripKeepsAuditRows checks the migration both ways
// on a database that already holds audit rows: down removes only the indexes,
// the rows survive, and up restores the indexes.
func TestMigration0014DownUpRoundTripKeepsAuditRows(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "m14rt.db"))
	seedProfiles(t, s)
	execSeed(t, s, `INSERT INTO audit_events (occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
		('`+testTime+`', 'alice', 'user', 'bob', 'test.roundtrip', 'user', 'bob', 'success', '{}'),
		('`+testTime+`', 'alice', 'user', 'alice', 'test.roundtrip', 'user', 'alice', 'denied', '{}')`)
	before := scalarInt(t, s, "SELECT COUNT(*) FROM audit_events")

	if err := s.MigrateDown(ctx, 13); err != nil {
		t.Fatalf("down to 13: %v", err)
	}
	if n := countAudit0014Indexes(t, s); n != 0 {
		t.Fatalf("indexes after down = %d, want 0", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM audit_events"); n != before {
		t.Fatalf("audit rows after down = %d, want %d", n, before)
	}

	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if n := countAudit0014Indexes(t, s); n != 3 {
		t.Fatalf("indexes after up = %d, want 3", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM audit_events"); n != before {
		t.Fatalf("audit rows after up = %d, want %d", n, before)
	}
}
