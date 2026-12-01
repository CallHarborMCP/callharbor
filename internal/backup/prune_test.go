package backup

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// seedFinished writes a finished backup directory with a valid manifest created
// at the given time. The directory holds only the manifest, which is enough for
// prune, since prune reads the manifest and nothing else.
func seedFinished(t *testing.T, out string, created time.Time) string {
	t.Helper()
	name := dirPrefix + created.UTC().Format(stampLayout)
	dir := filepath.Join(out, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m := Manifest{Format: formatName, FormatVersion: formatVersion, CreatedAt: created.UTC().Format(time.RFC3339),
		SchemaVersion: 1, Files: []ManifestFile{}}
	if err := writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestPruneRemovesOnlyOldValidBackupsAndStalePartials(t *testing.T) {
	out := t.TempDir()
	now := fixedNow
	oldBackup := seedFinished(t, out, now.Add(-31*24*time.Hour))
	youngBackup := seedFinished(t, out, now.Add(-29*24*time.Hour))

	// A stale partial and a fresh partial. Partials are judged by mtime.
	stalePartial := filepath.Join(out, partialPrefix+"20260101T000000Z"+partialSuffix)
	freshPartial := filepath.Join(out, partialPrefix+"20261201T115900Z"+partialSuffix)
	for _, p := range []string{stalePartial, freshPartial} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := now.Add(-48 * time.Hour)
	if err := os.Chtimes(stalePartial, old, old); err != nil {
		t.Fatal(err)
	}

	// An old-looking name with an invalid manifest, an unrelated directory, and
	// a stray file. None of them is a backup this program wrote.
	badName := dirPrefix + "20200101T000000Z"
	if err := os.Mkdir(filepath.Join(out, badName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, badName, manifestName), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(out, "keep-me")
	if err := os.Mkdir(unrelated, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	removed, err := prune(out, 30, now, "callharbor-backup-20261201T120000Z")
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want 2 (old backup and stale partial)", removed)
	}

	got := entryNames(t, out)
	want := []string{badName, "keep-me", "notes.txt", youngBackup, filepath.Base(freshPartial)}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("entries after prune = %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(out, oldBackup)); !os.IsNotExist(err) {
		t.Fatal("old valid backup was not removed")
	}
}

func TestPruneNeverFollowsSymlinks(t *testing.T) {
	out := t.TempDir()
	outside := t.TempDir()
	// A symlink named like an old backup, pointing at a real old backup outside
	// the output tree. Prune must not follow it or remove its target.
	seedFinished(t, outside, fixedNow.Add(-60*24*time.Hour))
	target := filepath.Join(outside, dirPrefix+fixedNow.Add(-60*24*time.Hour).UTC().Format(stampLayout))
	link := filepath.Join(out, dirPrefix+"20200101T000000Z")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if _, err := prune(out, 30, fixedNow, "none"); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal("symlink was removed")
	}
	if _, err := os.Stat(filepath.Join(target, manifestName)); err != nil {
		t.Fatal("prune followed the symlink and touched its target")
	}
}

func TestPruneKeepsBackupWithinRetention(t *testing.T) {
	out := t.TempDir()
	young := seedFinished(t, out, fixedNow.Add(-29*24*time.Hour))
	removed, err := prune(out, 30, fixedNow, "none")
	if err != nil {
		t.Fatal(err)
	}
	if removed != 0 {
		t.Fatalf("removed = %d, want 0", removed)
	}
	if _, err := os.Stat(filepath.Join(out, young)); err != nil {
		t.Fatal("backup within retention was removed")
	}
}

// Create prunes after publishing, and the new backup is never removed even when
// its own created_at is older than the window (a clock set far back).
func TestCreatePrunesOldBackupAndKeepsNewOne(t *testing.T) {
	f := newFixture(t)
	out := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	old := seedFinished(t, out, fixedNow.Add(-90*24*time.Hour))

	sum, err := Create(context.Background(), f.opts(t, out, fixedNow))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sum.Pruned != 1 {
		t.Fatalf("pruned = %d, want 1", sum.Pruned)
	}
	if _, err := os.Stat(filepath.Join(out, old)); !os.IsNotExist(err) {
		t.Fatal("old backup survived Create")
	}
	if _, err := os.Stat(filepath.Join(out, sum.Backup)); err != nil {
		t.Fatal("new backup was pruned")
	}
}
