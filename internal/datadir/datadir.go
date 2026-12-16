// Package datadir holds the names and helpers that the data directory's restore
// artifacts share. Backup, restore, the server's startup, and the retention
// sweep all agree on them, so they live here rather than in any one of those
// packages.
package datadir

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DatabaseFile is the database file name in the data directory, the same name
// the server uses.
const DatabaseFile = "callharbor.db"

// StagingPrefix names the staging directories a restore creates inside the
// data directory. Only directories with this prefix are ever removed as stale
// staging.
const StagingPrefix = ".restore-"

// RestoreMarker is a file written before the first commit rename and removed
// after the last one. A marker with no database means a commit was interrupted
// between its renames, so the data directory holds a partial recordings tree.
// While it exists, the server refuses to start.
const RestoreMarker = ".restore-in-progress"

// LockFile is the advisory lock that serializes the server with offline
// maintenance. The server holds it for its lifetime; rotate-key takes it before
// doing anything else. The lock is an flock on an open file, so the kernel
// releases it if the holder dies.
const LockFile = ".callharbor.lock"

// RotationMarker is written by rotate-key before any secret or recording is
// re-encrypted, and removed only after the database records the new key
// version. While it exists, the server and backup refuse to run, and a resumed
// rotation must match the keys recorded in it.
const RotationMarker = ".key-rotation-in-progress"

// RemoveStaleStaging removes every directory in dir whose name starts with
// StagingPrefix. Such a directory is left only by a restore that was killed
// before it could clean up. Entries are checked with Lstat: only real
// directories are removed, and a symlink or a file is left alone. It returns
// how many directories it removed. Callers must only run it when no restore
// is active on dir.
func RemoveStaleStaging(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("datadir: list data directory: %w", err)
	}
	removed := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), StagingPrefix) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := os.Lstat(path)
		if err != nil {
			return removed, fmt.Errorf("datadir: stat staging: %w", err)
		}
		if !info.IsDir() {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return removed, fmt.Errorf("datadir: remove stale staging: %w", err)
		}
		removed++
	}
	if removed > 0 {
		if err := SyncDir(dir); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// SyncDir makes directory entry changes in path durable.
func SyncDir(path string) error {
	// #nosec G304 -- path is a directory the caller created or was given as a data or output directory.
	d, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("datadir: open directory: %w", err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("datadir: sync directory: %w", err)
	}
	return nil
}
