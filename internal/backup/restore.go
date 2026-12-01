package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// RestoreOptions configures one restore run.
type RestoreOptions struct {
	// BackupDir is a finished backup directory. It is read, never written.
	BackupDir string
	// DataDir is the target data directory. It must hold no database and no
	// recordings tree, so a restore never overwrites live data.
	DataDir string
	// Master is the master key, or nil when none is configured.
	Master []byte
}

// Restore copies a verified backup into an empty data directory. Every file is
// checked against the manifest while it is copied, so the staged tree is only
// what the backup recorded. The staged database must pass integrity and schema
// checks, every secret must decrypt with the master key, and every complete or
// partial recording must authenticate. Only then does the commit rename the
// staged tree into place. Any failure before the commit removes the staging
// directory and leaves the target untouched.
//
// Restore does not migrate, run recovery, or change recording opt-in. Startup
// does those on the first boot after restore.
func Restore(ctx context.Context, opts RestoreOptions) (Summary, error) {
	if !filepath.IsAbs(opts.BackupDir) || !filepath.IsAbs(opts.DataDir) {
		return Summary{}, errors.New("restore: backup and data directories must be absolute paths")
	}
	interrupted, err := checkTarget(opts.DataDir)
	if err != nil {
		return Summary{}, err
	}
	m, err := readManifest(opts.BackupDir)
	if err != nil {
		return Summary{}, err
	}
	if err := checkManifest(m); err != nil {
		return Summary{}, err
	}
	if err := checkBackupTree(opts.BackupDir, m); err != nil {
		return Summary{}, err
	}
	if err := checkKey(m, opts.Master); err != nil {
		return Summary{}, err
	}
	// Only a backup that passed every check above may clear an interrupted
	// commit or stale staging, so a bad backup changes nothing in the target.
	if interrupted {
		if err := clearInterrupted(opts.DataDir); err != nil {
			return Summary{}, err
		}
	}
	// Staging left by a killed restore is dead: the target holds no database.
	if _, err := RemoveStaleStaging(opts.DataDir); err != nil {
		return Summary{}, err
	}

	staging, err := os.MkdirTemp(opts.DataDir, restoreStagingPrefix)
	if err != nil {
		return Summary{}, fmt.Errorf("restore: create staging directory: %w", err)
	}
	// The staging directory is the one this call created. Removing it is safe
	// on failure, and after a successful commit it is already empty.
	defer func() { _ = os.RemoveAll(staging) }()

	for _, mf := range m.Files {
		if err := copyVerified(opts.BackupDir, staging, mf); err != nil {
			return Summary{}, err
		}
	}
	if err := verifyStaged(ctx, staging, m, opts.Master); err != nil {
		return Summary{}, err
	}
	if err := commit(staging, opts.DataDir); err != nil {
		return Summary{}, err
	}
	var bytes int64
	for _, f := range m.Files {
		bytes += f.Size
	}
	return Summary{Backup: filepath.Base(opts.BackupDir), Files: len(m.Files), Bytes: bytes}, nil
}

// restoreStagingPrefix names the staging directories a restore creates inside
// the data directory. Only directories with this prefix are ever removed as
// stale staging.
const restoreStagingPrefix = ".restore-"

// restoreMarker is a file written before the first commit rename and removed
// after the last one. A marker with no database means a commit was interrupted
// between its renames, so the target holds a partial recordings tree.
const restoreMarker = ".restore-in-progress"

// checkTarget refuses a data directory that is not a directory, or that already
// holds a database or a recordings tree. The one exception is a directory left
// by an interrupted commit: a restore marker with no database. It reports that
// case as interrupted, and the caller clears it only after the backup has
// passed every check. The check uses Lstat, so a symlink counts as present.
func checkTarget(dataDir string) (interrupted bool, err error) {
	info, err := os.Stat(dataDir)
	if err != nil {
		return false, fmt.Errorf("restore: data directory: %w", err)
	}
	if !info.IsDir() {
		return false, errors.New("restore: data directory is not a directory")
	}
	markerPresent, err := entryExists(dataDir, restoreMarker)
	if err != nil {
		return false, err
	}
	for _, name := range []string{dbFileName, dbFileName + "-wal", dbFileName + "-shm"} {
		exists, err := entryExists(dataDir, name)
		if err != nil {
			return false, err
		}
		if exists {
			if markerPresent {
				return false, fmt.Errorf("restore: data directory already holds %s and a %s marker; if the restore finished, remove the marker by hand", name, restoreMarker)
			}
			return false, fmt.Errorf("restore: data directory already holds %s; restore needs an empty data directory", name)
		}
	}
	recExists, err := entryExists(dataDir, "recordings")
	if err != nil {
		return false, err
	}
	if recExists && !markerPresent {
		return false, errors.New("restore: data directory already holds recordings; restore needs an empty data directory")
	}
	return markerPresent, nil
}

// entryExists reports whether dataDir/name exists, without following symlinks.
func entryExists(dataDir, name string) (bool, error) {
	_, err := os.Lstat(filepath.Join(dataDir, name))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("restore: stat %s: %w", name, err)
}

// clearInterrupted removes what an interrupted commit left behind: the partial
// recordings tree and the marker. It is called only when checkTarget reported
// an interrupted commit, so the database is absent.
func clearInterrupted(dataDir string) error {
	if err := os.RemoveAll(filepath.Join(dataDir, "recordings")); err != nil {
		return fmt.Errorf("restore: clear interrupted commit: %w", err)
	}
	if err := os.Remove(filepath.Join(dataDir, restoreMarker)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("restore: clear interrupted commit marker: %w", err)
	}
	return syncDir(dataDir)
}

// RemoveStaleStaging removes every directory in dataDir whose name starts with
// the restore staging prefix. Such a directory is left only by a restore that
// was killed before it could clean up. Entries are checked with Lstat: only
// real directories are removed, and a symlink or a file is left alone. The
// function returns how many directories it removed. Callers must only run it
// when no restore is active on dataDir. It is safe to run at startup, where
// the database is already open and any staging is dead.
func RemoveStaleStaging(dataDir string) (int, error) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return 0, fmt.Errorf("restore: list data directory: %w", err)
	}
	removed := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), restoreStagingPrefix) {
			continue
		}
		path := filepath.Join(dataDir, e.Name())
		info, err := os.Lstat(path)
		if err != nil {
			return removed, fmt.Errorf("restore: stat staging: %w", err)
		}
		if !info.IsDir() {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return removed, fmt.Errorf("restore: remove stale staging: %w", err)
		}
		removed++
	}
	if removed > 0 {
		if err := syncDir(dataDir); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// checkManifest validates the manifest's paths and schema before any file is
// read. Every path must be clean and relative, names must be unique, the
// database must be listed, and the manifest itself must not be listed.
func checkManifest(m Manifest) error {
	latest, err := storage.LatestSchemaVersion()
	if err != nil {
		return err
	}
	if m.SchemaVersion < 1 || m.SchemaVersion > latest {
		return fmt.Errorf("restore: backup schema version %d is not supported (this binary supports up to %d)", m.SchemaVersion, latest)
	}
	seen := map[string]bool{}
	hasDB := false
	for _, f := range m.Files {
		if !validManifestPath(f.Path) {
			return fmt.Errorf("restore: manifest path %q is not a safe relative path", f.Path)
		}
		if f.Path == manifestName {
			return errors.New("restore: manifest must not list itself")
		}
		if seen[f.Path] {
			return fmt.Errorf("restore: manifest lists %q twice", f.Path)
		}
		seen[f.Path] = true
		if f.Size < 0 {
			return fmt.Errorf("restore: manifest size for %q is negative", f.Path)
		}
		if f.Path == dbFileName {
			hasDB = true
		}
	}
	if !hasDB {
		return errors.New("restore: manifest does not list the database")
	}
	return nil
}

// checkBackupTree refuses any entry in the backup directory the manifest does
// not describe. Symlinks are refused anywhere. The only files allowed are the
// manifest and the listed files, and the only directories allowed are the
// parents of listed files.
func checkBackupTree(backupDir string, m Manifest) error {
	info, err := os.Lstat(backupDir)
	if err != nil {
		return fmt.Errorf("restore: backup directory: %w", err)
	}
	if !info.IsDir() {
		return errors.New("restore: backup is not a directory")
	}
	files := map[string]bool{manifestName: true}
	dirs := map[string]bool{}
	for _, f := range m.Files {
		files[f.Path] = true
		for d := filepath.ToSlash(filepath.Dir(f.Path)); d != "." && d != "/"; d = filepath.ToSlash(filepath.Dir(d)) {
			dirs[d] = true
		}
	}
	return filepath.WalkDir(backupDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("restore: read backup: %w", err)
		}
		if path == backupDir {
			return nil
		}
		rel, err := filepath.Rel(backupDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.Type()&os.ModeSymlink != 0:
			return fmt.Errorf("restore: backup contains a symlink %q", rel)
		case d.IsDir():
			if !dirs[rel] {
				return fmt.Errorf("restore: backup contains unlisted directory %q", rel)
			}
		case !files[rel]:
			return fmt.Errorf("restore: backup contains unlisted file %q", rel)
		}
		return nil
	})
}

// checkKey requires the master key when the backup holds secrets or recordings,
// and checks the key against the manifest when both are present. A key that does
// not match is refused before any data is written.
func checkKey(m Manifest, master []byte) error {
	needKey := m.SecretsCount > 0 || m.RecordingsCount > 0
	if needKey && (len(master) == 0 || m.KeyCheck == "") {
		return errors.New("restore: this backup holds secrets or recordings and needs the master key that encrypted them")
	}
	if len(master) == 0 || m.KeyCheck == "" {
		return nil
	}
	ok, err := keyCheckMatches(m.KeyCheck, master)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("restore: the master key does not match this backup")
	}
	return nil
}

// copyVerified copies one listed file from the backup into staging and checks
// its size and SHA-256 while copying. A file that is not a regular file, a
// file whose size or digest differs from the manifest, or one that changed
// while being read, fails the restore.
func copyVerified(backupDir, staging string, mf ManifestFile) error {
	src := filepath.Join(backupDir, filepath.FromSlash(mf.Path))
	before, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("restore: stat %s: %w", mf.Path, err)
	}
	if !before.Mode().IsRegular() {
		return fmt.Errorf("restore: %s is not a regular file", mf.Path)
	}
	// #nosec G304 -- src is a manifest-listed path that checkManifest validated as a clean relative path, inside the backup directory checkBackupTree verified.
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("restore: open %s: %w", mf.Path, err)
	}
	defer func() { _ = in.Close() }()
	opened, err := in.Stat()
	if err != nil {
		return fmt.Errorf("restore: stat %s: %w", mf.Path, err)
	}
	if !os.SameFile(before, opened) {
		return fmt.Errorf("restore: %s changed while opening", mf.Path)
	}

	dst := filepath.Join(staging, filepath.FromSlash(mf.Path))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("restore: create directory for %s: %w", mf.Path, err)
	}
	// #nosec G304 -- dst is inside the staging directory this process created, at a validated relative path.
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("restore: create %s: %w", mf.Path, err)
	}
	h := sha256.New()
	// Reading one byte past the listed size exposes a file that grew.
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, mf.Size+1))
	if err != nil {
		_ = out.Close()
		return fmt.Errorf("restore: copy %s: %w", mf.Path, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return fmt.Errorf("restore: sync %s: %w", mf.Path, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("restore: close %s: %w", mf.Path, err)
	}
	if n != mf.Size {
		return fmt.Errorf("restore: %s has %d bytes, manifest says %d", mf.Path, n, mf.Size)
	}
	if hex.EncodeToString(h.Sum(nil)) != mf.SHA256 {
		return fmt.Errorf("restore: %s does not match its manifest checksum", mf.Path)
	}
	return nil
}

// verifyStaged checks the copied tree before anything is committed. It opens
// the staged database, checks integrity and schema, decrypts every secret, and
// authenticates every complete or partial recording. Recording rows in 'failed'
// or 'recording' status are copied but not authenticated here: 'failed' files
// are kept as evidence and never served, and startup recovery settles
// 'recording' rows.
func verifyStaged(ctx context.Context, staging string, m Manifest, master []byte) error {
	dbPath := filepath.Join(staging, dbFileName)
	st, err := storage.Open(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("restore: open staged database: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = st.Close()
		}
	}()

	if err := st.IntegrityCheck(ctx); err != nil {
		return fmt.Errorf("restore: staged database: %w", err)
	}
	schema, err := st.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	if schema != m.SchemaVersion {
		return fmt.Errorf("restore: database schema %d does not match manifest %d", schema, m.SchemaVersion)
	}

	if err := verifySecrets(ctx, st, m, master); err != nil {
		return err
	}
	if err := verifyRecordings(ctx, st, staging, m, master); err != nil {
		return err
	}

	closed = true
	if err := st.Close(); err != nil {
		return fmt.Errorf("restore: close staged database: %w", err)
	}
	for _, sidecar := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(dbPath + sidecar); err == nil {
			return fmt.Errorf("restore: staged database left a %s file behind", sidecar)
		}
	}
	return nil
}

// verifySecrets opens every secret row with the master key. A row that does not
// decrypt, or a row count that differs from the manifest, fails the restore.
// Messages name the row, never the key or the plaintext.
func verifySecrets(ctx context.Context, st *storage.Store, m Manifest, master []byte) error {
	rows, err := st.ListAllSecretRows(ctx)
	if err != nil {
		return err
	}
	if len(rows) != m.SecretsCount {
		return fmt.Errorf("restore: database holds %d secrets, manifest says %d", len(rows), m.SecretsCount)
	}
	if len(rows) == 0 {
		return nil
	}
	// Only key version 1 exists: rotation is not implemented. Restore holds a
	// keyring with only version 1, so refuse any other version with a clear
	// error rather than a decrypt failure.
	ring, err := secrets.NewKeyring(1, map[int][]byte{1: master})
	if err != nil {
		return err
	}
	box, err := secrets.NewBox(ring)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := requireKeyVersionOne(r.KeyVersion, "secret "+r.ID); err != nil {
			return err
		}
		_, err := box.Open(r.ID, r.OwnerUserID, r.Purpose, secrets.Sealed{
			Ciphertext: r.Ciphertext, Nonce: r.Nonce, KeyVersion: r.KeyVersion,
		})
		if err != nil {
			return fmt.Errorf("restore: secret %s does not decrypt with the master key", r.ID)
		}
	}
	return nil
}

// verifyRecordings checks that every file in the manifest is one a live row
// names, that every complete or partial row has its file, and that those files
// authenticate. The count of rows with files must match the manifest.
func verifyRecordings(ctx context.Context, st *storage.Store, staging string, m Manifest, master []byte) error {
	rows, err := st.ListRecordingFileRows(ctx)
	if err != nil {
		return err
	}
	inManifest := map[string]bool{}
	for _, f := range m.Files {
		inManifest[f.Path] = true
	}

	allowed := map[string]bool{dbFileName: true}
	withFile := 0
	for _, r := range rows {
		if r.StoragePath != recording.RelPath(r.OwnerUserID, r.ID) {
			return fmt.Errorf("restore: recording %s has a path outside its id", r.ID)
		}
		allowed[r.StoragePath] = true
		allowed[r.StoragePath+damagedSuffix] = true
		present := inManifest[r.StoragePath]
		if present {
			withFile++
		}
		if !present && (r.Status == storage.RecordingStatusComplete || r.Status == storage.RecordingStatusPartial) {
			return fmt.Errorf("restore: recording %s has no file in the backup", r.ID)
		}
	}
	for _, f := range m.Files {
		if !allowed[f.Path] {
			return fmt.Errorf("restore: backup file %q is not referenced by the database", f.Path)
		}
	}
	if withFile != m.RecordingsCount {
		return fmt.Errorf("restore: %d recording files found, manifest says %d", withFile, m.RecordingsCount)
	}

	if withFile == 0 {
		return nil
	}
	if len(master) == 0 {
		return errors.New("restore: recordings need the master key to authenticate")
	}
	// Only key version 1 exists: rotation is not implemented. See verifySecrets.
	ring, err := secrets.NewKeyring(1, map[int][]byte{1: master})
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Status != storage.RecordingStatusComplete && r.Status != storage.RecordingStatusPartial {
			continue
		}
		if err := requireKeyVersionOne(r.KeyVersion, "recording "+r.ID); err != nil {
			return err
		}
		if _, err := recording.Authenticate(recording.RecoverInput{
			DataDir: staging, RelPath: r.StoragePath, RecordingID: r.ID,
			OwnerID: r.OwnerUserID, KeyVersion: r.KeyVersion, Ring: ring,
		}); err != nil {
			return fmt.Errorf("restore: recording %s does not authenticate: %w", r.ID, err)
		}
	}
	return nil
}

// requireKeyVersionOne refuses a secret or recording encrypted under any key
// version other than 1. Key rotation is not implemented, so restore holds only
// version 1. The refusal names the item and the version.
func requireKeyVersionOne(version int, what string) error {
	if version != 1 {
		return fmt.Errorf("restore: %s uses key version %d; only key version 1 is supported (key rotation is not implemented)", what, version)
	}
	return nil
}

// commit moves the staged recordings tree and then the database into the data
// directory. A marker file is written before the first rename and removed
// after the last one, so a commit interrupted between the renames is
// recognized by the next restore, which clears it. The database moves last, so
// its presence marks a committed restore. If a rename fails, the moves already
// made are undone and the marker is removed, so the target is left as it was.
func commit(staging, dataDir string) error {
	markerPath := filepath.Join(dataDir, restoreMarker)
	// O_EXCL: the marker must not already exist, so a leftover one is never
	// silently reused.
	// #nosec G304 -- the path is a fixed name inside the data directory.
	mf, err := os.OpenFile(markerPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("restore: create commit marker: %w", err)
	}
	if err := mf.Close(); err != nil {
		_ = os.Remove(markerPath)
		return fmt.Errorf("restore: create commit marker: %w", err)
	}
	if err := syncDir(dataDir); err != nil {
		_ = os.Remove(markerPath)
		return err
	}

	stagedRec := filepath.Join(staging, "recordings")
	movedRec := false
	if _, err := os.Lstat(stagedRec); err == nil {
		if err := os.Rename(stagedRec, filepath.Join(dataDir, "recordings")); err != nil {
			_ = os.Remove(markerPath)
			return fmt.Errorf("restore: move recordings: %w", err)
		}
		movedRec = true
	}
	if err := os.Rename(filepath.Join(staging, dbFileName), filepath.Join(dataDir, dbFileName)); err != nil {
		if movedRec {
			// Undo the recordings move so the target is unchanged.
			_ = os.Rename(filepath.Join(dataDir, "recordings"), stagedRec)
		}
		_ = os.Remove(markerPath)
		return fmt.Errorf("restore: move database: %w", err)
	}
	if err := os.Remove(markerPath); err != nil {
		// The database is in place, so the restore is complete. Only the marker
		// is left, and checkTarget reports that case with a clear message.
		return fmt.Errorf("restore: remove commit marker: %w", err)
	}
	return syncDir(dataDir)
}
