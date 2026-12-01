package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

// A backup of data that holds secrets or recordings cannot be restored without
// the master key. Create must refuse it when no key is configured, publish
// nothing, leave no staging directory, and prune nothing.
func TestCreateWithoutKeyRefusesDataWithSecrets(t *testing.T) {
	f := newFixture(t)
	out := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	// An old, valid backup that a successful run would prune at 30 days.
	old := seedFinished(t, out, fixedNow.Add(-40*24*time.Hour))

	opts := f.opts(t, out, fixedNow)
	opts.Master = nil
	_, err := Create(context.Background(), opts)
	if err == nil {
		t.Fatal("Create without a master key succeeded for data with secrets")
	}
	if !strings.Contains(err.Error(), "CALLHARBOR_MASTER_KEY_FILE") {
		t.Fatalf("error %q does not name the key setting", err)
	}
	if got := entryNames(t, out); len(got) != 1 || got[0] != old {
		t.Fatalf("output entries = %v, want only the older backup %s", got, old)
	}
}

// Without secrets or recordings there is nothing a key could decrypt, so a
// keyless backup is valid and must still succeed.
func TestCreateWithoutKeyAllowsDataWithoutSecretsOrRecordings(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := storage.Open(ctx, filepath.Join(dataDir, dbFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "out")
	sum, err := Create(ctx, Options{
		DataDir: dataDir, OutDir: out, RetentionDays: 30, Master: nil, Now: func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("keyless Create on data with no secrets or recordings: %v", err)
	}
	m, err := readManifest(filepath.Join(out, sum.Backup))
	if err != nil {
		t.Fatal(err)
	}
	if m.SecretsCount != 0 || m.RecordingsCount != 0 || m.KeyCheck != "" {
		t.Fatalf("manifest = %+v, want no secrets, recordings or key check", m)
	}
}

// An output path that is a symlink into the data directory must be refused,
// even though its textual path is outside the data directory.
func TestCreateRefusesSymlinkedOutputIntoData(t *testing.T) {
	f := newFixture(t)
	// The link text is outside the data directory, but its target is a
	// directory inside it. Only the check after MkdirAll, which resolves
	// symlinks, can see that.
	inside := filepath.Join(f.dataDir, "inside")
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "out-link")
	if err := os.Symlink(inside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := Create(context.Background(), f.opts(t, link, fixedNow)); err == nil {
		t.Fatal("Create wrote into the data directory through a symlink")
	}
	entries, err := os.ReadDir(f.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), dirPrefix) || strings.HasPrefix(e.Name(), partialPrefix) {
			t.Fatalf("backup artifact %s written into the data directory", e.Name())
		}
	}

	// A path that does not exist yet, below the symlink, must be refused
	// before MkdirAll creates it. Nothing new may appear in the data directory.
	before := listTree(t, f.dataDir)
	missing := filepath.Join(link, "sub")
	if _, err := Create(context.Background(), f.opts(t, missing, fixedNow)); err == nil {
		t.Fatal("Create accepted a missing output path below a symlink into the data directory")
	}
	if got := listTree(t, f.dataDir); !slices.Equal(before, got) {
		t.Fatalf("refused output left entries in the data directory: %v", got)
	}
	if _, err := os.Lstat(filepath.Join(inside, "sub")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused output created sub inside the data directory: %v", err)
	}
}
