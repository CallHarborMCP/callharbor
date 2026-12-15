// Package storagetest opens migrated SQLite fixtures for tests outside package
// storage. It is imported only by tests.
package storagetest

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// template holds the bytes of a database with every migration applied, closed
// cleanly so its WAL is checkpointed. Migrate dominates fixture cost, so it
// runs once per test binary. Each OpenMigrated call writes its own copy and
// opens it through storage.Open, so every test still uses a real file and the
// pragma checks run.
var template struct {
	once sync.Once
	db   []byte
	err  error
}

// OpenMigrated writes a migrated copy of the schema to path, opens it, and
// closes the store when the test ends. path must not already exist.
func OpenMigrated(t testing.TB, path string) *storage.Store {
	t.Helper()
	template.once.Do(func() {
		template.db, template.err = buildTemplate()
	})
	if template.err != nil {
		t.Fatalf("build migrated template: %v", template.err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- test path under t.TempDir
	if err != nil {
		t.Fatalf("create migrated copy: %v", err)
	}
	if _, err := f.Write(template.db); err != nil {
		_ = f.Close()
		t.Fatalf("write migrated copy: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close migrated copy: %v", err)
	}
	s, err := storage.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// buildTemplate migrates a new database through Open and Migrate, closes it, and
// returns its bytes. The directory is removed before it returns.
func buildTemplate() ([]byte, error) {
	dir, err := os.MkdirTemp("", "callharbor-storage-template-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "template.db")
	ctx := context.Background()
	s, err := storage.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := s.Migrate(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := s.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path) // #nosec G304 -- template path created by os.MkdirTemp above
}
