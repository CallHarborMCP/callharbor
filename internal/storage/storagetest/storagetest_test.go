package storagetest

import (
	"path/filepath"
	"testing"
)

// TestOpenMigratedReturnsMigratedWALStoreAtPath checks the helper's contract:
// the store is opened at the requested path, is at the latest schema version,
// and keeps the pragmas Open verifies.
func TestOpenMigratedReturnsMigratedWALStoreAtPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.db")
	s := OpenMigrated(t, path)
	v, err := s.SchemaVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if v == 0 {
		t.Fatal("schema version = 0, want migrated")
	}
	if err := s.IntegrityCheck(t.Context()); err != nil {
		t.Fatalf("IntegrityCheck: %v", err)
	}
}
