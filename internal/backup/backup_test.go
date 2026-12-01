package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/recording"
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
