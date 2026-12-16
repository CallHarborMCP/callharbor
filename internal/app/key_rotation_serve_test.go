package app

import (
	"context"
	"database/sql"
	"encoding/base64"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/observability"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// A rotation in progress leaves its marker in the data directory. The server
// must refuse to start before it opens the database, and must not remove the
// marker or create a database beside a half re-encrypted directory.
func TestRunRefusesRotationMarker(t *testing.T) {
	cfg := testConfig(t)
	marker := filepath.Join(cfg.DataDir, datadir.RotationMarker)
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	logger := observability.NewLogger(io.Discard, slog.LevelError)
	err := run(context.Background(), cfg, logger, listen(t), runOptions{})
	if err == nil {
		t.Fatal("server started with a rotation marker present")
	}
	if !strings.Contains(err.Error(), "rotate-key") {
		t.Fatalf("error %q does not say how to finish the rotation", err)
	}
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("marker removed by a refused start: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(cfg.DataDir, databaseFileName)); !os.IsNotExist(statErr) {
		t.Fatalf("database created before the refusal: %v", statErr)
	}
}

// The data directory lock is held for the server's lifetime. A second server
// on the same directory is refused with a message that says to stop the other.
func TestRunRefusesDataDirHeldByAnotherProcess(t *testing.T) {
	cfg := testConfig(t)
	held, err := datadir.AcquireLock(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	logger := observability.NewLogger(io.Discard, slog.LevelError)
	err = run(context.Background(), cfg, logger, listen(t), runOptions{})
	if err == nil || !strings.Contains(err.Error(), "stop it first") {
		t.Fatalf("second server on a held data directory: %v", err)
	}
}

// After a rotation the stored key check names the new key. Startup accepts that
// key and refuses the old one, before any secret or recording is read.
func TestCheckKeyStateAcceptsRotatedKeyOnly(t *testing.T) {
	ctx := context.Background()
	store, dbPath := openTestStoreAt(t)
	oldKey := make([]byte, secrets.KeySize)
	newKey := make([]byte, secrets.KeySize)
	for i := range newKey {
		newKey[i] = byte(i + 100)
	}
	check, err := secrets.KeyCheck(newKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeKeyState(ctx, dbPath, storage.MasterKeyState{Version: 2, Check: check}); err != nil {
		t.Fatal(err)
	}

	envFor := func(k []byte) func(string) string {
		return envOf(map[string]string{secrets.EnvKey: base64.StdEncoding.EncodeToString(k)})
	}
	state, err := checkKeyState(ctx, store, envFor(newKey))
	if err != nil || state.Version != 2 {
		t.Fatalf("rotated key refused: state=%+v err=%v", state, err)
	}
	if _, err := checkKeyState(ctx, store, envFor(oldKey)); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("old key accepted after rotation: %v", err)
	}
}

// writeKeyState persists the key state the way the rotation's final transaction
// does, through storage.SetMasterKeyState inside a transaction on the store's
// database file.
func writeKeyState(ctx context.Context, dbPath string, st storage.MasterKeyState) error {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := storage.SetMasterKeyState(ctx, tx, st, time.Now()); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// openTestStoreAt is openTestStore that also returns the database path, so a
// test can write to the same file through a second handle.
func openTestStoreAt(t *testing.T) (*storage.Store, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), databaseFileName)
	copyTemplateAs(t, path)
	store, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return store, path
}
