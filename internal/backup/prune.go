package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
)

// prune removes old backups from outDir and returns how many it removed. It
// touches only entries whose names match a backup pattern exactly. A finished
// backup is removed only when its manifest parses with the expected format and
// its created_at is older than retention. A partial directory is removed when
// it is older than partialMaxAge. Symlinks and anything else are left alone, and
// keep names the backup just created, which is never pruned.
func prune(outDir string, retentionDays int, now time.Time, keep string) (int, error) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return 0, fmt.Errorf("read output directory: %w", err)
	}
	cutoff := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	removed := 0
	var errs []error
	for _, e := range entries {
		name := e.Name()
		if name == keep {
			continue
		}
		path := filepath.Join(outDir, name)
		// Lstat, not Stat: a symlink must never be followed to a directory
		// outside the output tree.
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		switch {
		case isFinalName(name):
			ok, err := expiredBackup(path, cutoff)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if ok {
				if err := os.RemoveAll(path); err != nil {
					errs = append(errs, fmt.Errorf("remove %s: %w", name, err))
					continue
				}
				removed++
			}
		case isPartialName(name):
			if now.Sub(info.ModTime()) < partialMaxAge {
				continue
			}
			if err := os.RemoveAll(path); err != nil {
				errs = append(errs, fmt.Errorf("remove %s: %w", name, err))
				continue
			}
			removed++
		}
	}
	if len(errs) > 0 {
		return removed, errors.Join(errs...)
	}
	if removed > 0 {
		if err := datadir.SyncDir(outDir); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// expiredBackup reports whether the finished backup at path is valid and older
// than cutoff. A backup whose manifest is missing or does not parse is never
// removed: it is not a backup this program can prove it wrote.
func expiredBackup(path string, cutoff time.Time) (bool, error) {
	m, err := readManifest(path)
	if err != nil {
		return false, nil //nolint:nilerr // intentional: an unreadable manifest is never pruned, so the error is not a prune failure
	}
	created, err := time.Parse(time.RFC3339, m.CreatedAt)
	if err != nil {
		return false, nil //nolint:nilerr // intentional: an unparseable timestamp is never pruned, so the error is not a prune failure
	}
	return created.Before(cutoff), nil
}
