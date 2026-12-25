package backup

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const fixedBackupName = "callharbor-backup-20261201T120000Z"

// makeBackup runs Create against a fresh fixture and returns the fixture and
// the finished backup directory.
func makeBackup(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	out := filepath.Join(t.TempDir(), "out")
	if _, err := Create(context.Background(), f.opts(t, out, fixedNow)); err != nil {
		t.Fatalf("Create: %v", err)
	}
	return f, filepath.Join(out, fixedBackupName)
}

func restoreOpts(backupDir, dataDir string, master []byte) RestoreOptions {
	return RestoreOptions{BackupDir: backupDir, DataDir: dataDir, Master: master}
}

// editManifest rewrites the manifest in dir through edit. It removes the old
// file first, because writeManifest creates exclusively.
func editManifest(t *testing.T, dir string, edit func(*Manifest)) {
	t.Helper()
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	edit(&m)
	if err := os.Remove(filepath.Join(dir, manifestName)); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}
}

// refreshEntry recomputes one manifest entry's size and digest from the file on
// disk, so a test can tamper with a file and still pass the checksum step, to
// exercise the authentication step on its own.
func refreshEntry(t *testing.T, dir, rel string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	editManifest(t, dir, func(m *Manifest) {
		for i := range m.Files {
			if m.Files[i].Path == rel {
				m.Files[i].Size = int64(len(data))
				m.Files[i].SHA256 = hex.EncodeToString(sum[:])
			}
		}
	})
}

// listTree returns every entry under dir, relative and sorted, for checking that
// a refused restore left the target exactly as it was.
func listTree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel != "." {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// readPlainRecording decrypts a recording file under dataDir through the
// production reader and returns its plaintext.
func readPlainRecording(t *testing.T, dataDir string, ring *secrets.Keyring, id, owner string, plainLen int) []byte {
	t.Helper()
	rel := recording.RelPath(owner, id)
	data, err := os.ReadFile(filepath.Join(dataDir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	h, err := recording.DecodeHeader(data[:recording.HeaderSize])
	if err != nil {
		t.Fatal(err)
	}
	key, err := ring.DeriveRecordingKey(h.KeyVersion, h.Salt[:])
	if err != nil {
		t.Fatal(err)
	}
	r, err := recording.NewReader(bytes.NewReader(data), int64(len(data)), data[:recording.HeaderSize],
		h, key, id, owner, int64(plainLen))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRestoreRoundTripRestoresSecretRecordingAndTranscript(t *testing.T) {
	ctx := context.Background()
	f, backupDir := makeBackup(t)
	target := t.TempDir()

	sum, err := Restore(ctx, restoreOpts(backupDir, target, f.master))
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if sum.Backup != fixedBackupName || sum.Files == 0 {
		t.Fatalf("summary = %+v", sum)
	}
	// Nothing is left in the target but the restored tree.
	for _, e := range listTree(t, target) {
		if strings.HasPrefix(filepath.Base(e), ".restore-") {
			t.Fatalf("staging directory left behind: %s", e)
		}
	}

	st, err := storage.Open(ctx, filepath.Join(target, dbFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	box, err := secrets.NewBox(f.ring)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := secrets.NewService(box, st, time.Now, func() string { return "unused" })
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.Resolve(ctx, "alice", f.secretID, "telnyx_api_key")
	if err != nil {
		t.Fatalf("resolve restored secret: %v", err)
	}
	if !bytes.Equal(got, f.secretVal) {
		t.Fatal("restored secret does not resolve to its plaintext")
	}

	rec, err := st.GetRecordingForCall(ctx, "alice", "alice-call")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != storage.RecordingStatusComplete {
		t.Fatalf("restored recording status = %q", rec.Status)
	}
	if pt := readPlainRecording(t, target, f.ring, f.recID, "alice", len(f.plain)); !bytes.Equal(pt, f.plain) {
		t.Fatal("restored recording does not read back the original audio")
	}

	turns, err := st.ListTranscriptTurns(ctx, "alice", "alice-call", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || turns[0].Text != "hello there" {
		t.Fatalf("restored transcript = %+v", turns)
	}
}

func TestRestoreRefusesWrongKeyAndLeavesTargetUntouched(t *testing.T) {
	_, backupDir := makeBackup(t)
	target := t.TempDir()
	before := listTree(t, target)

	wrong := bytes.Repeat([]byte{0x77}, secrets.KeySize)
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, wrong)); err == nil {
		t.Fatal("wrong key accepted")
	}
	if got := listTree(t, target); !slices.Equal(before, got) {
		t.Fatalf("target changed after refusal: %v", got)
	}
}

func TestRestoreRefusesMissingKeyWhenSecretsPresent(t *testing.T) {
	_, backupDir := makeBackup(t)
	target := t.TempDir()
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, nil)); err == nil {
		t.Fatal("restore without a key accepted a backup with secrets")
	}
	if got := listTree(t, target); len(got) != 0 {
		t.Fatalf("target changed: %v", got)
	}
}

func TestRestoreRefusesTamperedRecordingByte(t *testing.T) {
	f, backupDir := makeBackup(t)
	path := filepath.Join(backupDir, filepath.FromSlash(recording.RelPath("alice", f.recID)))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[recording.HeaderSize+5] ^= 0x80
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err == nil {
		t.Fatal("tampered recording accepted")
	}
	if got := listTree(t, target); len(got) != 0 {
		t.Fatalf("target changed: %v", got)
	}
}

// A recording whose manifest checksum was recomputed to match the tampered
// bytes passes the checksum step. Only authentication can refuse it, so this
// test proves the authenticate step runs.
func TestRestoreRefusesRehashedButUnauthenticatedRecording(t *testing.T) {
	f, backupDir := makeBackup(t)
	rel := recording.RelPath("alice", f.recID)
	path := filepath.Join(backupDir, filepath.FromSlash(rel))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[recording.HeaderSize+(recording.SegmentSize+recording.TagSize)+5] ^= 0x80
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	refreshEntry(t, backupDir, rel)

	target := t.TempDir()
	_, err = Restore(context.Background(), restoreOpts(backupDir, target, f.master))
	if err == nil || !strings.Contains(err.Error(), "does not authenticate") {
		t.Fatalf("err = %v, want an authentication refusal", err)
	}
	if got := listTree(t, target); len(got) != 0 {
		t.Fatalf("target changed: %v", got)
	}
}

func TestRestoreRefusesTamperedDatabase(t *testing.T) {
	f, backupDir := makeBackup(t)
	path := filepath.Join(backupDir, dbFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 0xff
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err == nil {
		t.Fatal("tampered database accepted")
	}
	if got := listTree(t, target); len(got) != 0 {
		t.Fatalf("target changed: %v", got)
	}
}

func TestRestoreRefusesUnlistedFile(t *testing.T) {
	f, backupDir := makeBackup(t)
	if err := os.WriteFile(filepath.Join(backupDir, "extra.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err == nil || !strings.Contains(err.Error(), "unlisted") {
		t.Fatalf("err = %v, want an unlisted-file refusal", err)
	}
}

func TestRestoreRefusesPathTraversalInManifest(t *testing.T) {
	f, backupDir := makeBackup(t)
	editManifest(t, backupDir, func(m *Manifest) {
		m.Files = append(m.Files, ManifestFile{Path: "../escape.txt", Size: 1, SHA256: strings.Repeat("0", 64)})
	})
	target := t.TempDir()
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err == nil || !strings.Contains(err.Error(), "safe relative path") {
		t.Fatalf("err = %v, want a path refusal", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(target), "escape.txt")); err == nil {
		t.Fatal("traversal wrote outside the target")
	}
}

// TestValidManifestPathRejectsUnsafeForms covers every rejection branch of the
// manifest path check, not only "../", which the restore test exercises.
func TestValidManifestPathRejectsUnsafeForms(t *testing.T) {
	bad := []string{
		"", "/etc/passwd", "../x", "a/../b", "a/./b", "./a", "a//b", "a/", `a\b`, "a\x00b", "..",
	}
	for _, p := range bad {
		if validManifestPath(p) {
			t.Errorf("unsafe manifest path %q accepted", p)
		}
	}
	for _, p := range []string{"data.db", "recordings/alice/rec-1.chrec", "wal/x_y.log"} {
		if !validManifestPath(p) {
			t.Errorf("safe manifest path %q refused", p)
		}
	}
}

func TestRestoreRefusesNonEmptyTarget(t *testing.T) {
	f, backupDir := makeBackup(t)
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, dbFileName), []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := listTree(t, target)
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err == nil {
		t.Fatal("restore overwrote an existing database")
	}
	if got := listTree(t, target); !slices.Equal(before, got) {
		t.Fatalf("target changed: %v", got)
	}
}

func TestRestoreRefusesNewerManifestSchema(t *testing.T) {
	f, backupDir := makeBackup(t)
	latest, err := storage.LatestSchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	editManifest(t, backupDir, func(m *Manifest) { m.SchemaVersion = latest + 1 })
	target := t.TempDir()
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("err = %v, want a schema refusal", err)
	}
}

// The database itself claims a newer schema than the manifest. The checksum
// matches, so only the staged-schema check can refuse it.
func TestRestoreRefusesDatabaseNewerThanManifest(t *testing.T) {
	ctx := context.Background()
	f, backupDir := makeBackup(t)
	latest, err := storage.LatestSchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(backupDir, dbFileName)
	raw := openRaw(t, dbPath)
	mustExec(t, raw, `INSERT INTO schema_migrations (version, name) VALUES (?, 'future')`, latest+1)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	refreshEntry(t, backupDir, dbFileName)

	target := t.TempDir()
	if _, err := Restore(ctx, restoreOpts(backupDir, target, f.master)); err == nil || !strings.Contains(err.Error(), "does not match manifest") {
		t.Fatalf("err = %v, want a database-schema refusal", err)
	}
	if got := listTree(t, target); len(got) != 0 {
		t.Fatalf("target changed: %v", got)
	}
}

// A backup taken at an older schema restores without migrating, and a later
// Migrate brings it to the latest version.
func TestRestoreOlderSchemaThenMigrate(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if err := f.store.MigrateDown(ctx, 9); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}
	out := filepath.Join(t.TempDir(), "out")
	if _, err := Create(ctx, f.opts(t, out, fixedNow)); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := Restore(ctx, restoreOpts(filepath.Join(out, fixedBackupName), target, f.master)); err != nil {
		t.Fatalf("Restore older schema: %v", err)
	}

	st, err := storage.Open(ctx, filepath.Join(target, dbFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if v, _ := st.SchemaVersion(ctx); v != 9 {
		t.Fatalf("restore migrated the database: schema = %d, want 9", v)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate after restore: %v", err)
	}
	latest, _ := storage.LatestSchemaVersion()
	if v, _ := st.SchemaVersion(ctx); v != latest {
		t.Fatalf("schema after Migrate = %d, want %d", v, latest)
	}
}

// insertRetiredChatGPTSecret writes a chatgpt_credentials row the way releases
// v1.0.0 to v1.2.0 sealed it. Seal refuses the retired purpose, so the test
// builds the ciphertext itself. The value is longer than MaxPlaintext, as real
// token sets could be.
func insertRetiredChatGPTSecret(t *testing.T, f *fixture) {
	t.Helper()
	block, err := aes.NewCipher(f.master)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, secrets.NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	plain := bytes.Repeat([]byte("t"), secrets.MaxPlaintext+1)
	ct := gcm.Seal(nil, nonce, plain, []byte("sec-chatgpt\x00alice\x00chatgpt_credentials"))
	if err := f.store.InsertSecret(context.Background(), storage.Secret{
		ID: "sec-chatgpt", OwnerUserID: "alice", Name: "chatgpt", Purpose: "chatgpt_credentials",
		Ciphertext: ct, Nonce: nonce, KeyVersion: 1, CreatedAt: fxTime,
	}); err != nil {
		t.Fatal(err)
	}
}

// A backup from a release with ChatGPT sign-in restores with this release. The
// restore authenticates the retired credential, and the next Migrate deletes it.
func TestRestoreBackupWithRetiredChatGPTCredential(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if err := f.store.MigrateDown(ctx, 18); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}
	insertRetiredChatGPTSecret(t, f)
	out := filepath.Join(t.TempDir(), "out")
	if _, err := Create(ctx, f.opts(t, out, fixedNow)); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := Restore(ctx, restoreOpts(filepath.Join(out, fixedBackupName), target, f.master)); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	st, err := storage.Open(ctx, filepath.Join(target, dbFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate after restore: %v", err)
	}
	rows, err := st.ListAllSecretRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != f.secretID {
		t.Fatalf("secrets after Migrate = %+v, want only %s", rows, f.secretID)
	}
	box, err := secrets.NewBox(f.ring)
	if err != nil {
		t.Fatal(err)
	}
	r := rows[0]
	got, err := box.Open(r.ID, r.OwnerUserID, r.Purpose, secrets.Sealed{Ciphertext: r.Ciphertext, Nonce: r.Nonce, KeyVersion: r.KeyVersion})
	if err != nil || !bytes.Equal(got, f.secretVal) {
		t.Fatalf("kept secret does not decrypt to its value: %v", err)
	}
}

// A damaged retired credential still fails the restore. It is not skipped.
func TestRestoreRefusesDamagedRetiredChatGPTCredential(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if err := f.store.MigrateDown(ctx, 18); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}
	insertRetiredChatGPTSecret(t, f)
	raw := openRaw(t, filepath.Join(f.dataDir, dbFileName))
	mustExec(t, raw, `UPDATE secrets SET ciphertext = zeroblob(length(ciphertext)) WHERE id = 'sec-chatgpt'`)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out")
	if _, err := Create(ctx, f.opts(t, out, fixedNow)); err != nil {
		t.Fatal(err)
	}
	_, err := Restore(ctx, restoreOpts(filepath.Join(out, fixedBackupName), t.TempDir(), f.master))
	if err == nil || !strings.Contains(err.Error(), "secret sec-chatgpt does not decrypt") {
		t.Fatalf("Restore = %v, want a decrypt failure for sec-chatgpt", err)
	}
}

// A recording whose file vanished before backup is marked deleted in the
// snapshot. The backup still succeeds, and restore does not expect the file.
func TestBackupMarksVanishedRecordingDeletedInSnapshot(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.dataDir, recording.RelPath("alice", f.recID))); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out")
	sum, err := Create(ctx, f.opts(t, out, fixedNow))
	if err != nil {
		t.Fatalf("Create with vanished file: %v", err)
	}
	backupDir := filepath.Join(out, sum.Backup)
	m, err := readManifest(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if m.RecordingsCount != 0 {
		t.Fatalf("recordings_count = %d, want 0", m.RecordingsCount)
	}

	target := t.TempDir()
	if _, err := Restore(ctx, restoreOpts(backupDir, target, f.master)); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	st, err := storage.Open(ctx, filepath.Join(target, dbFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	rec, err := st.GetRecordingForCall(ctx, "alice", "alice-call")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != storage.RecordingStatusDeleted {
		t.Fatalf("status = %q, want deleted", rec.Status)
	}
}

func TestCreateRefusesOutputInsideDataDir(t *testing.T) {
	f := newFixture(t)
	inside := filepath.Join(f.dataDir, "backups")
	if _, err := Create(context.Background(), f.opts(t, inside, fixedNow)); err == nil {
		t.Fatal("backup into the data directory was accepted")
	}
}

func TestCreateRefusesMissingDatabase(t *testing.T) {
	dataDir := t.TempDir()
	opts := Options{DataDir: dataDir, OutDir: filepath.Join(t.TempDir(), "out"), RetentionDays: 30,
		Now: func() time.Time { return fixedNow }}
	if _, err := Create(context.Background(), opts); err == nil {
		t.Fatal("backup of a missing database was accepted")
	}
}

// A backup of a data directory with a rotation marker is refused before any
// staging, so a mid-rotation snapshot is never published.
func TestCreateRefusesDuringKeyRotation(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.dataDir, datadir.RotationMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out")
	if _, err := Create(context.Background(), f.opts(t, out, fixedNow)); err == nil {
		t.Fatal("backup during a key rotation was accepted")
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused backup created the output directory: %v", err)
	}
}

// A restore killed mid-run leaves a .restore-* staging directory. The next
// restore into the same empty target removes it and succeeds.
func TestRestoreRemovesStaleStagingBeforeRunning(t *testing.T) {
	f, backupDir := makeBackup(t)
	target := t.TempDir()
	stale := filepath.Join(target, datadir.StagingPrefix+"killed")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "callharbor.db"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err != nil {
		t.Fatalf("Restore after a killed run: %v", err)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale staging survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, dbFileName)); err != nil {
		t.Fatalf("restored database missing: %v", err)
	}
}

// A symlink with the staging prefix is never followed or removed: the Lstat
// check leaves it alone, and the link target survives.
func TestRemoveStaleStagingNeverFollowsSymlink(t *testing.T) {
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	link := filepath.Join(data, datadir.StagingPrefix+"link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	n, err := datadir.RemoveStaleStaging(data)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("removed %d entries, want 0 for a symlink", n)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("symlink removed: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("symlink target removed: %v", err)
	}
}

// A regular file with the staging prefix is not a directory and is left alone.
func TestRemoveStaleStagingLeavesFilesAlone(t *testing.T) {
	data := t.TempDir()
	file := filepath.Join(data, datadir.StagingPrefix+"file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := datadir.RemoveStaleStaging(data); err != nil || n != 0 {
		t.Fatalf("RemoveStaleStaging = %d, %v; want 0, nil", n, err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("regular file removed: %v", err)
	}
}

// A commit killed between the recordings rename and the database rename leaves
// a recordings tree, the marker, and no database. A restore of a valid backup
// clears that state and completes.
func TestRestoreResumesInterruptedCommit(t *testing.T) {
	f, backupDir := makeBackup(t)
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(target, "recordings", "stale"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, datadir.RestoreMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err != nil {
		t.Fatalf("Restore after an interrupted commit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, datadir.RestoreMarker)); !os.IsNotExist(err) {
		t.Fatalf("commit marker survived a completed restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "recordings", "stale")); !os.IsNotExist(err) {
		t.Fatalf("partial recordings from the interrupted commit survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, dbFileName)); err != nil {
		t.Fatalf("restored database missing: %v", err)
	}
}

// Without the marker, a recordings tree with no database is not resumable. The
// restore refuses it and changes nothing.
func TestRestoreRefusesRecordingsWithoutMarker(t *testing.T) {
	f, backupDir := makeBackup(t)
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(target, "recordings"), 0o700); err != nil {
		t.Fatal(err)
	}
	before := listTree(t, target)
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err == nil {
		t.Fatal("restore accepted a recordings tree with no marker")
	}
	if got := listTree(t, target); !slices.Equal(before, got) {
		t.Fatalf("target changed: %v", got)
	}
}

// A marker next to a database is not an interrupted commit. Restore refuses,
// names the marker, and changes nothing.
func TestRestoreRefusesMarkerWithDatabase(t *testing.T) {
	f, backupDir := makeBackup(t)
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, dbFileName), []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, datadir.RestoreMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := listTree(t, target)
	_, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master))
	if err == nil {
		t.Fatal("restore overwrote a target holding a database")
	}
	if !strings.Contains(err.Error(), datadir.RestoreMarker) {
		t.Fatalf("error %q does not name the marker", err)
	}
	if got := listTree(t, target); !slices.Equal(before, got) {
		t.Fatalf("target changed: %v", got)
	}
}

// An interrupted commit is not cleared by a bad backup. The check runs first,
// so a corrupt manifest leaves the partial recordings and marker in place.
func TestBadBackupDoesNotClearInterruptedCommit(t *testing.T) {
	f, backupDir := makeBackup(t)
	editManifest(t, backupDir, func(m *Manifest) { m.Format = "not-callharbor" })
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(target, "recordings", "stale"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, datadir.RestoreMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := listTree(t, target)
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err == nil {
		t.Fatal("restore accepted a bad manifest")
	}
	if got := listTree(t, target); !slices.Equal(before, got) {
		t.Fatalf("bad backup changed the interrupted target: %v", got)
	}
}

// Restore holds a keyring at the database's persisted key version, so a row at
// any other version is refused with a clear error, not a decrypt failure. Both
// cases use the same table: a version-1 database with a row at version 2, and a
// database rotated to version 2 that still has rows at version 1.
func TestRestoreRefusesRowAtVersionOtherThanPersisted(t *testing.T) {
	cases := []struct {
		name     string
		edit     string
		wantRow  string
		wantText string
	}{
		{"secret at version 2 in a version-1 database", `UPDATE secrets SET key_version = 2`, "secret", "key version 2, but the database is at key version 1"},
		{"recording at version 2 in a version-1 database", `UPDATE recordings SET key_version = 2`, "recording", "key version 2, but the database is at key version 1"},
		{"secret at version 1 in a version-2 database", `UPDATE secrets SET key_version = 1`, "secret", "key version 1, but the database is at key version 2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, backupDir := makeBackup(t)
			backupRaw := openRaw(t, filepath.Join(backupDir, dbFileName))
			mustExec(t, backupRaw, c.edit)
			if strings.Contains(c.name, "version-2 database") {
				mustExec(t, backupRaw, `INSERT INTO settings (key, value, updated_at) VALUES ('master_key_version', '2', ?)`, fxTime)
			}
			if err := backupRaw.Close(); err != nil {
				t.Fatal(err)
			}
			refreshEntry(t, backupDir, dbFileName)
			_, err := Restore(context.Background(), restoreOpts(backupDir, t.TempDir(), f.master))
			if err == nil {
				t.Fatalf("restore accepted a %s", c.wantRow)
			}
			if !strings.Contains(err.Error(), c.wantText) {
				t.Fatalf("error %q does not name the key versions (want %q)", err, c.wantText)
			}
		})
	}
}

// A database that appears between staging and commit must not be overwritten.
// commit refuses, names the file, removes its marker, and leaves the target and
// the staged files as they were.
func TestCommitRefusesTargetThatGainedDatabaseAfterStaging(t *testing.T) {
	staging := t.TempDir()
	if err := os.WriteFile(filepath.Join(staging, datadir.DatabaseFile), []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	// The race: a live database appears after staging, before commit.
	if err := os.WriteFile(filepath.Join(target, datadir.DatabaseFile), []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := listTree(t, target)
	err := commit(staging, target)
	if err == nil {
		t.Fatal("commit overwrote a database that appeared after staging")
	}
	if !strings.Contains(err.Error(), datadir.DatabaseFile) {
		t.Fatalf("error %q does not name the database", err)
	}
	if got := listTree(t, target); !slices.Equal(before, got) {
		t.Fatalf("target changed: %v", got)
	}
	live, err := os.ReadFile(filepath.Join(target, datadir.DatabaseFile))
	if err != nil || string(live) != "live" {
		t.Fatalf("live database = %q, %v; want unchanged", live, err)
	}
	if _, err := os.Stat(filepath.Join(staging, datadir.DatabaseFile)); err != nil {
		t.Fatalf("staged database removed: %v", err)
	}
}

// The same guard covers a recordings tree and the sidecar files.
func TestCommitRefusesTargetWithRecordingsOrSidecars(t *testing.T) {
	for _, name := range []string{datadir.DatabaseFile + "-wal", datadir.DatabaseFile + "-shm", "recordings"} {
		t.Run(name, func(t *testing.T) {
			staging := t.TempDir()
			if err := os.WriteFile(filepath.Join(staging, datadir.DatabaseFile), []byte("staged"), 0o600); err != nil {
				t.Fatal(err)
			}
			target := t.TempDir()
			path := filepath.Join(target, name)
			if name == "recordings" {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte("live"), 0o600); err != nil {
				t.Fatal(err)
			}
			before := listTree(t, target)
			if err := commit(staging, target); err == nil {
				t.Fatalf("commit proceeded with %s present", name)
			}
			if got := listTree(t, target); !slices.Equal(before, got) {
				t.Fatalf("target changed with %s present: %v", name, got)
			}
		})
	}
}

// A tampered recording is not a good backup either. The interrupted commit is
// kept: the copy or verification step refuses before anything is cleared.
func TestTamperedBackupDoesNotClearInterruptedCommit(t *testing.T) {
	f, backupDir := makeBackup(t)
	path := filepath.Join(backupDir, filepath.FromSlash(recording.RelPath("alice", f.recID)))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[recording.HeaderSize+5] ^= 0x80
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(target, "recordings", "stale"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, datadir.RestoreMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := listTree(t, target)
	if _, err := Restore(context.Background(), restoreOpts(backupDir, target, f.master)); err == nil {
		t.Fatal("restore accepted a tampered recording")
	}
	if got := listTree(t, target); !slices.Equal(before, got) {
		t.Fatalf("tampered backup changed the interrupted target: %v", got)
	}
	if _, err := os.Stat(filepath.Join(target, datadir.RestoreMarker)); err != nil {
		t.Fatalf("commit marker removed by a tampered backup: %v", err)
	}
}
