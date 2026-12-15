package storagetest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// TestOpenMigratedReturnsLatestSchemaAtPath checks the helper's contract: the
// store is opened at the requested path, is at the latest schema version, and
// passes the integrity check.
func TestOpenMigratedReturnsLatestSchemaAtPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.db")
	s := OpenMigrated(t, path)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("fixture not at path: %v", err)
	}
	want, err := storage.LatestSchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.SchemaVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("schema version = %d, want latest %d", got, want)
	}
	if err := s.IntegrityCheck(t.Context()); err != nil {
		t.Fatalf("IntegrityCheck: %v", err)
	}
}
