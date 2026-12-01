package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
)

const (
	// formatName and formatVersion identify a backup manifest. Restore refuses
	// any other value.
	formatName    = "callharbor-backup"
	formatVersion = 1

	// dbFileName is the database file within a backup and the data directory.
	dbFileName = datadir.DatabaseFile
	// manifestName is written last, after every file it describes.
	manifestName = "manifest.json"
	// damagedSuffix marks the preserved copy of a damaged recording.
	damagedSuffix = ".damaged"

	// dirPrefix names a finished backup: callharbor-backup-<UTC stamp>.
	dirPrefix = "callharbor-backup-"
	// partialPrefix and partialSuffix name an in-progress backup, which is
	// renamed to its final name only after it is complete and synced.
	partialPrefix = ".callharbor-backup-"
	partialSuffix = ".partial"
	// stampLayout is the UTC timestamp in a backup name.
	stampLayout = "20060102T150405Z"
	// partialMaxAge is how long an abandoned partial directory is kept before
	// prune removes it.
	partialMaxAge = 24 * time.Hour
	// maxManifestBytes bounds how much of a manifest is read.
	maxManifestBytes = 1 << 20
)

var (
	finalNamePattern   = regexp.MustCompile(`^callharbor-backup-\d{8}T\d{6}Z$`)
	partialNamePattern = regexp.MustCompile(`^\.callharbor-backup-\d{8}T\d{6}Z\.partial$`)
)

// Manifest describes one backup. It is the only file that names the others, so
// restore can refuse anything the backup did not write.
type Manifest struct {
	Format          string         `json:"format"`
	FormatVersion   int            `json:"format_version"`
	CreatedAt       string         `json:"created_at"`
	AppVersion      string         `json:"app_version"`
	SchemaVersion   int            `json:"schema_version"`
	Files           []ManifestFile `json:"files"`
	KeyCheck        string         `json:"key_check,omitempty"`
	SecretsCount    int            `json:"secrets_count"`
	RecordingsCount int            `json:"recordings_count"`
}

// ManifestFile is one file in the backup tree. Path is relative to the backup
// directory and uses forward slashes.
type ManifestFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// errNotFound reports that a manifest-listed or row-listed file is absent from
// the data directory. Callers decide whether that is a skip or a refusal.
var errNotFound = errors.New("backup: file not found")

// validManifestPath accepts only clean, relative, forward-slash paths. It
// rejects absolute paths, traversal, empty segments, and backslashes.
func validManifestPath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") {
		return false
	}
	if path := filepath.ToSlash(p); path != p || filepath.IsAbs(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// isFinalName reports whether name is a finished backup directory name.
func isFinalName(name string) bool { return finalNamePattern.MatchString(name) }

// isPartialName reports whether name is an in-progress backup directory name.
func isPartialName(name string) bool { return partialNamePattern.MatchString(name) }

// readManifest reads and validates the manifest in dir. The manifest must be a
// regular file, must parse within the size limit, and must carry the expected
// format and version.
func readManifest(dir string) (Manifest, error) {
	path := filepath.Join(dir, manifestName)
	info, err := os.Lstat(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("backup: manifest: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Manifest{}, errors.New("backup: manifest is not a regular file")
	}
	// #nosec G304 -- path is the fixed manifest name inside a directory the caller already checked; it is not user-supplied.
	f, err := os.Open(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("backup: open manifest: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return Manifest{}, fmt.Errorf("backup: read manifest: %w", err)
	}
	if len(data) > maxManifestBytes {
		return Manifest{}, errors.New("backup: manifest is too large")
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("backup: parse manifest: %w", err)
	}
	if m.Format != formatName {
		return Manifest{}, fmt.Errorf("backup: manifest format %q is not %q", m.Format, formatName)
	}
	if m.FormatVersion != formatVersion {
		return Manifest{}, fmt.Errorf("backup: manifest format version %d is not supported", m.FormatVersion)
	}
	return m, nil
}

// writeManifest creates manifest.json in dir with exclusive create, 0600, and
// syncs it. It is called only after every file it lists is in place.
func writeManifest(dir string, m Manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("backup: encode manifest: %w", err)
	}
	data = append(data, '\n')
	// #nosec G304 -- manifestName is a fixed name inside the partial directory this process just created.
	f, err := os.OpenFile(filepath.Join(dir, manifestName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("backup: create manifest: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("backup: write manifest: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("backup: sync manifest: %w", err)
	}
	return f.Close()
}
