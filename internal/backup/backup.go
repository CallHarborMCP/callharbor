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
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Options configures one backup run.
type Options struct {
	// DataDir is the live data directory. It is read, never written.
	DataDir string
	// OutDir receives finished backups. It must not be inside DataDir.
	OutDir string
	// RetentionDays is how long finished backups are kept, at least 1.
	RetentionDays int
	// Master is the master key, or nil when none is configured. With no key,
	// the manifest has no key check.
	Master []byte
	// Now supplies the clock. Tests inject it.
	Now func() time.Time
}

// Summary is the one-line result the CLI prints.
type Summary struct {
	Backup string `json:"backup"`
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
	Pruned int    `json:"pruned"`
}

// Create writes a verified backup of the data directory into OutDir. It takes
// a transactionally consistent database snapshot while the server may keep
// running, copies every file a non-deleted recording row names, writes the
// manifest last, and renames the staged directory into place. A failure before
// the rename removes the staged directory and leaves OutDir with no new entry.
//
// Prune runs after a successful rename. A prune error is returned alongside
// the summary, because the new backup exists.
func Create(ctx context.Context, opts Options) (Summary, error) {
	if err := checkOptions(opts); err != nil {
		return Summary{}, err
	}
	now := opts.Now().UTC()
	stamp := now.Format(stampLayout)
	finalName := dirPrefix + stamp
	finalDir := filepath.Join(opts.OutDir, finalName)
	partialDir := filepath.Join(opts.OutDir, partialPrefix+stamp+partialSuffix)

	if _, err := os.Lstat(finalDir); err == nil {
		return Summary{}, fmt.Errorf("backup: %s already exists", finalName)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Summary{}, fmt.Errorf("backup: stat destination: %w", err)
	}
	if err := os.Mkdir(partialDir, 0o700); err != nil {
		return Summary{}, fmt.Errorf("backup: create staging directory: %w", err)
	}
	renamed := false
	defer func() {
		if !renamed {
			// partialDir is the directory this call just created, so removing
			// it cannot reach anything the backup did not write.
			_ = os.RemoveAll(partialDir)
		}
	}()

	m, err := stage(ctx, opts, partialDir, now)
	if err != nil {
		return Summary{}, err
	}
	// Backup takes no lock, so a rotation may have started while staging ran.
	// Check again before the backup is published.
	if err := refuseRotationInProgress(opts.DataDir); err != nil {
		return Summary{}, err
	}
	// Restore refuses a backup that holds secrets or recordings and has no key
	// check. Refuse here, before publish and prune, so no unrestorable backup
	// is written and no older good backup is pruned on its account.
	if len(opts.Master) == 0 && (m.SecretsCount > 0 || m.RecordingsCount > 0) {
		return Summary{}, errNoKeyForBackup
	}
	if err := writeManifest(partialDir, m); err != nil {
		return Summary{}, err
	}
	if err := datadir.SyncDir(partialDir); err != nil {
		return Summary{}, err
	}
	if err := os.Rename(partialDir, finalDir); err != nil {
		return Summary{}, fmt.Errorf("backup: publish: %w", err)
	}
	renamed = true
	if err := datadir.SyncDir(opts.OutDir); err != nil {
		return summaryOf(finalName, m, 0), err
	}

	pruned, err := prune(opts.OutDir, opts.RetentionDays, now, finalName)
	summary := summaryOf(finalName, m, pruned)
	if err != nil {
		return summary, fmt.Errorf("backup: prune: %w", err)
	}
	return summary, nil
}

// errNoKeyForBackup is returned when the data holds secrets or recordings and
// no master key is configured. Such a backup could never be restored, so it is
// not written.
var errNoKeyForBackup = errors.New("backup: this data holds secrets or recordings, so the backup needs the master key; set CALLHARBOR_MASTER_KEY_FILE (or CALLHARBOR_MASTER_KEY) and run the backup again")

func summaryOf(name string, m Manifest, pruned int) Summary {
	var bytes int64
	for _, f := range m.Files {
		bytes += f.Size
	}
	return Summary{Backup: name, Files: len(m.Files), Bytes: bytes, Pruned: pruned}
}

func checkOptions(opts Options) error {
	if !filepath.IsAbs(opts.DataDir) || !filepath.IsAbs(opts.OutDir) {
		return errors.New("backup: data and output directories must be absolute paths")
	}
	if opts.RetentionDays < 1 {
		return errors.New("backup: retention must be at least 1 day")
	}
	if opts.Now == nil {
		return errors.New("backup: clock is required")
	}
	dbInfo, err := os.Lstat(filepath.Join(opts.DataDir, dbFileName))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("backup: no database at %s; nothing to back up", filepath.Join(opts.DataDir, dbFileName))
	}
	if err != nil {
		return fmt.Errorf("backup: stat database: %w", err)
	}
	if !dbInfo.Mode().IsRegular() {
		return errors.New("backup: database is not a regular file")
	}
	if err := refuseRotationInProgress(opts.DataDir); err != nil {
		return err
	}
	// The output directory must sit outside the data directory, or a backup
	// would copy its own output and prune could touch live data. A relative path
	// that starts with ".." is outside; "..name" is an ordinary inside name.
	// Check the path as given first.
	if err := refuseOutputInsideData(opts.DataDir, opts.OutDir); err != nil {
		return err
	}
	// Symlinks are resolved before anything is created. The directory may not
	// exist yet, so resolve its nearest existing ancestor and append the rest.
	// Then a path such as link/sub, where link points into the data directory,
	// is refused without MkdirAll leaving sub behind.
	dataResolved, err := filepath.EvalSymlinks(opts.DataDir)
	if err != nil {
		return fmt.Errorf("backup: resolve data directory: %w", err)
	}
	outResolved, err := resolveNearestExisting(opts.OutDir)
	if err != nil {
		return err
	}
	if err := refuseOutputInsideData(dataResolved, outResolved); err != nil {
		return err
	}
	if err := os.MkdirAll(opts.OutDir, 0o700); err != nil {
		return fmt.Errorf("backup: create output directory: %w", err)
	}
	return nil
}

// refuseRotationInProgress refuses a backup while a master key rotation is
// running or interrupted. A backup taken then would mix key versions, and its
// manifest key check would name one key while rows use another.
func refuseRotationInProgress(dataDir string) error {
	if _, err := os.Lstat(filepath.Join(dataDir, datadir.RotationMarker)); err == nil {
		return fmt.Errorf("backup: a master key rotation is in progress in %s; finish it before backing up", dataDir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("backup: check rotation marker: %w", err)
	}
	return nil
}

// refuseOutputInsideData refuses an output path that is the data directory or
// sits inside it, comparing the paths as given.
func refuseOutputInsideData(dataDir, outDir string) error {
	rel, err := filepath.Rel(dataDir, outDir)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("backup: output directory must not be the data directory or inside it")
	}
	return nil
}

// resolveNearestExisting returns path with symlinks resolved in its longest
// existing prefix. The components after that prefix do not exist yet, so they
// are appended lexically. A dangling symlink is an error, not a missing path.
func resolveNearestExisting(path string) (string, error) {
	cur := filepath.Clean(path)
	rest := ""
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", fmt.Errorf("backup: resolve output directory: %w", err)
			}
			return filepath.Join(resolved, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("backup: stat output directory: %w", err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", errors.New("backup: output directory has no existing ancestor")
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// stage fills dir with the database snapshot, the recording files, and the
// manifest's file list, and returns the manifest. It does not write the
// manifest itself.
func stage(ctx context.Context, opts Options, dir string, now time.Time) (Manifest, error) {
	snapPath := filepath.Join(dir, dbFileName)
	if err := snapshot(ctx, filepath.Join(opts.DataDir, dbFileName), snapPath); err != nil {
		return Manifest{}, err
	}

	snap, err := storage.Open(ctx, snapPath)
	if err != nil {
		return Manifest{}, fmt.Errorf("backup: open snapshot: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = snap.Close()
		}
	}()
	schema, err := snap.SchemaVersion(ctx)
	if err != nil {
		return Manifest{}, err
	}
	secretsN, err := snap.CountSecrets(ctx)
	if err != nil {
		return Manifest{}, err
	}
	rows, err := snap.ListRecordingFileRows(ctx)
	if err != nil {
		return Manifest{}, err
	}
	// A database rotated to another key would be backed up under the supplied
	// key's check, and restore would then accept a backup its rows cannot open.
	// Refuse a supplied key that does not match the persisted one.
	keyState, err := snap.GetMasterKeyState(ctx)
	if err != nil {
		return Manifest{}, err
	}
	if keyState.Check != "" && len(opts.Master) > 0 {
		match, err := secrets.KeyCheckMatches(keyState.Check, opts.Master)
		if err != nil {
			return Manifest{}, err
		}
		if !match {
			return Manifest{}, fmt.Errorf("backup: the master key does not match this database (key version %d); supply the current key", keyState.Version)
		}
	}

	var files []ManifestFile
	recordings := 0
	for _, r := range rows {
		copied, err := copyRecording(opts.DataDir, dir, r)
		switch {
		case errors.Is(err, errNotFound):
			// A finalized row whose file has vanished is marked deleted in the
			// snapshot, so restore does not expect a file that is not there. A
			// 'recording' row is left alone: startup recovery settles it there.
			if r.Status != storage.RecordingStatusRecording {
				if err := snap.MarkRecordingDeleted(ctx, r.ID); err != nil {
					return Manifest{}, err
				}
			}
			continue
		case err != nil:
			return Manifest{}, err
		}
		recordings++
		files = append(files, copied...)
	}

	closed = true
	if err := snap.Close(); err != nil {
		return Manifest{}, fmt.Errorf("backup: close snapshot: %w", err)
	}
	for _, sidecar := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(snapPath + sidecar); err == nil {
			return Manifest{}, fmt.Errorf("backup: snapshot left a %s sidecar behind", sidecar)
		}
	}

	dbFile, err := sealFile(dir, dbFileName)
	if err != nil {
		return Manifest{}, err
	}
	files = append(files, dbFile)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	m := Manifest{
		Format:          formatName,
		FormatVersion:   formatVersion,
		CreatedAt:       now.Format(time.RFC3339),
		AppVersion:      appVersion(),
		SchemaVersion:   schema,
		Files:           files,
		SecretsCount:    secretsN,
		RecordingsCount: recordings,
	}
	if len(opts.Master) > 0 {
		kc, err := secrets.KeyCheck(opts.Master)
		if err != nil {
			return Manifest{}, err
		}
		m.KeyCheck = kc
	}
	return m, nil
}

// snapshot writes a consistent copy of the live database to dst. It opens the
// source read-write only through storage.Open, which never migrates or sweeps.
func snapshot(ctx context.Context, src, dst string) error {
	live, err := storage.Open(ctx, src)
	if err != nil {
		return fmt.Errorf("backup: open database: %w", err)
	}
	defer func() { _ = live.Close() }()
	if err := live.Backup(ctx, dst); err != nil {
		return err
	}
	return os.Chmod(dst, 0o600)
}

// copyRecording copies one recording file and its damaged copy, if any, into
// dir under the same relative layout. It returns errNotFound when the primary
// file is gone. The row's path must be the id-derived path, so a corrupt row
// cannot point the copy somewhere else.
func copyRecording(dataDir, dir string, r storage.Recording) ([]ManifestFile, error) {
	if _, err := recording.Path(dataDir, r.OwnerUserID, r.ID); err != nil {
		return nil, fmt.Errorf("backup: recording %s: %w", r.ID, err)
	}
	if r.StoragePath != recording.RelPath(r.OwnerUserID, r.ID) {
		return nil, fmt.Errorf("backup: recording %s has a path outside its id", r.ID)
	}
	mf, err := copyRegular(dataDir, dir, r.StoragePath)
	if err != nil {
		return nil, err
	}
	out := []ManifestFile{mf}
	dmg, err := copyRegular(dataDir, dir, r.StoragePath+damagedSuffix)
	switch {
	case errors.Is(err, errNotFound):
	case err != nil:
		return nil, err
	default:
		out = append(out, dmg)
	}
	return out, nil
}

// copyRegular copies one regular file from dataDir to dir at the same
// relative path. It hashes while copying, syncs the copy, and creates it
// exclusively with mode 0600. Symlinks and non-regular files are refused.
func copyRegular(dataDir, dir, rel string) (ManifestFile, error) {
	src := filepath.Join(dataDir, filepath.FromSlash(rel))
	before, err := os.Lstat(src)
	if errors.Is(err, os.ErrNotExist) {
		return ManifestFile{}, errNotFound
	}
	if err != nil {
		return ManifestFile{}, fmt.Errorf("backup: stat %s: %w", rel, err)
	}
	if !before.Mode().IsRegular() {
		return ManifestFile{}, fmt.Errorf("backup: %s is not a regular file", rel)
	}
	// #nosec G304 -- src is joined from the data directory and a relative path the caller validated against recording.RelPath; the SameFile check below refuses a path swapped for a symlink.
	in, err := os.Open(src)
	if err != nil {
		return ManifestFile{}, fmt.Errorf("backup: open %s: %w", rel, err)
	}
	defer func() { _ = in.Close() }()
	opened, err := in.Stat()
	if err != nil {
		return ManifestFile{}, fmt.Errorf("backup: stat %s: %w", rel, err)
	}
	if !os.SameFile(before, opened) {
		return ManifestFile{}, fmt.Errorf("backup: %s changed while opening", rel)
	}

	dst := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return ManifestFile{}, fmt.Errorf("backup: create directory for %s: %w", rel, err)
	}
	// #nosec G304 -- dst is inside the staging directory this process created, at a path validated above.
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return ManifestFile{}, fmt.Errorf("backup: create %s: %w", rel, err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), in)
	if err != nil {
		_ = out.Close()
		return ManifestFile{}, fmt.Errorf("backup: copy %s: %w", rel, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return ManifestFile{}, fmt.Errorf("backup: sync %s: %w", rel, err)
	}
	if err := out.Close(); err != nil {
		return ManifestFile{}, fmt.Errorf("backup: close %s: %w", rel, err)
	}
	return ManifestFile{Path: rel, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

// sealFile hashes and syncs a file already in dir, and sets its mode to 0600.
// It is used for the database snapshot, which SQLite wrote itself.
func sealFile(dir, name string) (ManifestFile, error) {
	path := filepath.Join(dir, name)
	// #nosec G304 -- name is the fixed database file name inside the staging directory.
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return ManifestFile{}, fmt.Errorf("backup: open %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Chmod(0o600); err != nil {
		return ManifestFile{}, fmt.Errorf("backup: chmod %s: %w", name, err)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return ManifestFile{}, fmt.Errorf("backup: hash %s: %w", name, err)
	}
	if err := f.Sync(); err != nil {
		return ManifestFile{}, fmt.Errorf("backup: sync %s: %w", name, err)
	}
	return ManifestFile{Path: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

// appVersion reports the module version, as the server does, or "dev".
func appVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return info.Main.Version
}
