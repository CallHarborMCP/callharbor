package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestCreateWritesFinishedBackupWithManifest(t *testing.T) {
	f := newFixture(t)
	out := filepath.Join(t.TempDir(), "out")

	sum, err := Create(context.Background(), f.opts(t, out, fixedNow))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	wantName := "callharbor-backup-20261201T120000Z"
	if sum.Backup != wantName {
		t.Fatalf("backup = %q, want %q", sum.Backup, wantName)
	}
	dir := filepath.Join(out, wantName)
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if m.SecretsCount != 1 || m.RecordingsCount != 1 || m.KeyCheck == "" || m.SchemaVersion < 1 {
		t.Fatalf("manifest = %+v", m)
	}
	paths := map[string]bool{}
	for _, mf := range m.Files {
		paths[mf.Path] = true
	}
	if !paths[dbFileName] || !paths[recording.RelPath("alice", "rec-1")] {
		t.Fatalf("manifest files missing db or recording: %v", paths)
	}
	if sum.Files != len(m.Files) || sum.Bytes <= 0 {
		t.Fatalf("summary = %+v", sum)
	}
	// Only the finished backup remains: no partial directory is left behind.
	if got := entryNames(t, out); len(got) != 1 || got[0] != wantName {
		t.Fatalf("output entries = %v, want only %s", got, wantName)
	}
	// The live data directory gains no journal or other stray file from backup.
	if _, err := os.Stat(filepath.Join(f.dataDir, dbFileName+"-journal")); err == nil {
		t.Fatal("live database gained a journal file")
	}
}

// Backup runs while the server would keep writing. A writer goroutine inserts
// transcript rows throughout Create, and the backup must still succeed and
// produce a snapshot that opens and passes integrity.
func TestCreateSucceedsWhileWritesContinue(t *testing.T) {
	f := newFixture(t)
	raw := openRaw(t, filepath.Join(f.dataDir, dbFileName))
	defer func() { _ = raw.Close() }()

	stop := make(chan struct{})
	writerErr := make(chan error, 1)
	go func() {
		for seq := 2; ; seq++ {
			select {
			case <-stop:
				writerErr <- nil
				return
			default:
			}
			if _, err := raw.Exec(`INSERT INTO transcript_turns (call_id, owner_user_id, seq, speaker, finality, started_ms, text, recorded_at)
				VALUES ('alice-call', 'alice', ?, 'callee', 'final', 0, 'live', ?)`, seq, fxTime); err != nil {
				writerErr <- err
				return
			}
		}
	}()

	out := filepath.Join(t.TempDir(), "out")
	_, createErr := Create(context.Background(), f.opts(t, out, fixedNow))
	close(stop)
	if err := <-writerErr; err != nil {
		t.Fatalf("concurrent writer failed: %v", err)
	}
	if createErr != nil {
		t.Fatalf("Create during writes: %v", createErr)
	}

	snap, err := storage.Open(context.Background(), filepath.Join(out, fixedBackupName, dbFileName))
	if err != nil {
		t.Fatalf("open snapshot: %v", err)
	}
	defer func() { _ = snap.Close() }()
	if err := snap.IntegrityCheck(context.Background()); err != nil {
		t.Fatalf("snapshot integrity: %v", err)
	}
}
