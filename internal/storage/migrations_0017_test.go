package storage

import (
	"context"
	"path/filepath"
	"testing"
)

// openAtVersion16Seeded returns a store at schema 16 with one call that has a
// control id and one call that has none. The rows are written at head, where
// the control-id writers set dialed_at, and then rolled back to 16, which drops
// the column. That leaves rows as a pre-0017 installation has them, so the
// backfill runs on real data.
func openAtVersion16Seeded(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "m17.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	seedTenants(t, s)
	seedLiveCall(t, s, "m17-dialed", "ringing", "v3:m17")
	seedLiveCall(t, s, "m17-queued", "queued", "")
	if err := s.MigrateDown(ctx, 16); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 16 {
		t.Fatalf("schema version = %d, want 16", v)
	}
	return s
}

func TestMigration0017BackfillsDialedAtFromUpdatedAt(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion16Seeded(t)
	updated := scalarString(t, s, `SELECT updated_at FROM calls WHERE id = 'm17-dialed'`)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate to head: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v < 17 {
		t.Fatalf("schema version = %d, want at least 17", v)
	}
	if got := scalarString(t, s, `SELECT dialed_at FROM calls WHERE id = 'm17-dialed'`); got != updated {
		t.Fatalf("dialed_at for a call with a control id = %q, want its updated_at %q", got, updated)
	}
	if got := scalarString(t, s, `SELECT COALESCE(dialed_at, 'NULL') FROM calls WHERE id = 'm17-queued'`); got != "NULL" {
		t.Fatalf("dialed_at for a call with no control id = %q, want NULL", got)
	}
}

func TestMigration0017DownDropsDialedAt(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion16Seeded(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateDown(ctx, 16); err != nil {
		t.Fatalf("MigrateDown to 16: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 16 {
		t.Fatalf("schema version = %d, want 16", v)
	}
	if n := scalarInt(t, s, `SELECT COUNT(*) FROM pragma_table_info('calls') WHERE name = 'dialed_at'`); n != 0 {
		t.Fatalf("dialed_at column after rollback = %d, want none", n)
	}
	if n := scalarInt(t, s, `SELECT COUNT(*) FROM calls WHERE id = 'm17-dialed' AND provider_call_control_id = 'v3:m17'`); n != 1 {
		t.Fatalf("call row lost its control id across the rollback = %d, want 1", n)
	}
}
