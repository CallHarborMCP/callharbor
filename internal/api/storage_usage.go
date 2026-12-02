package api

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/retention"
	"github.com/CallHarborMCP/callharbor/internal/service"
)

// RecordingCounter reports the number of recording rows per status. The storage
// store satisfies it.
type RecordingCounter interface {
	RecordingStatusCounts(ctx context.Context) (map[string]int, error)
}

// StorageDeps are the sources the admin storage view reads. The app passes them
// in, so this package opens no database and runs no sweep itself.
type StorageDeps struct {
	// DatabasePath is the main database file. The -wal and -shm files beside it
	// are counted too.
	DatabasePath string
	// DataDir holds the recordings tree, which is measured under DataDir/recordings.
	DataDir string
	Counts  RecordingCounter
	// Policy is the installation retention policy in effect.
	Policy config.RetentionPolicy
	// LastSweep returns the last completed sweep summary, and false before the
	// first pass has finished.
	LastSweep func() (retention.Summary, bool)
}

// WithStorage attaches the storage view sources. Without them GET
// /api/v1/storage answers an internal error, so the route is never silently empty.
func (h *Handler) WithStorage(d StorageDeps) *Handler {
	h.storage = &d
	return h
}

// storagePolicy is the retention policy as the storage view reports it. The
// sweep interval is whole seconds, so the value is unambiguous.
type storagePolicy struct {
	RecordingDefaultDays  int `json:"recording_default_days"`
	RecordingMaxDays      int `json:"recording_max_days"`
	TranscriptDefaultDays int `json:"transcript_default_days"`
	TranscriptMaxDays     int `json:"transcript_max_days"`
	AuditRetentionDays    int `json:"audit_retention_days"`
	BackupRetentionDays   int `json:"backup_retention_days"`
	SweepIntervalSeconds  int `json:"sweep_interval_seconds"`
}

// storageView is the GET /api/v1/storage body. It carries no filesystem paths.
type storageView struct {
	DatabaseBytes      int64              `json:"database_bytes"`
	RecordingsBytes    int64              `json:"recordings_bytes"`
	RecordingFiles     int                `json:"recording_files"`
	RecordingsByStatus map[string]int     `json:"recordings_by_status"`
	RetentionPolicy    storagePolicy      `json:"retention_policy"`
	LastSweep          *retention.Summary `json:"last_sweep"`
}

// getStorage serves GET /api/v1/storage to an administrator. A non-admin
// session gets 403 before any measurement. Anonymous gets 401.
func (h *Handler) getStorage(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.adminActor(w, r, false)
	if !ok {
		return
	}
	if !actor.Admin {
		h.fail(w, service.AsErrorWith(service.CodeForbidden, "administrator role required"))
		return
	}
	if h.storage == nil {
		h.fail(w, service.InternalWithCause(errors.New("storage view is not configured")))
		return
	}
	view, err := h.storage.view(r.Context())
	if err != nil {
		h.fail(w, service.InternalWithCause(err))
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// storageSizes is the on-disk measurement of the database and the recordings
// tree. The storage view and the diagnostics view both report it.
type storageSizes struct {
	DatabaseBytes   int64
	RecordingsBytes int64
	RecordingFiles  int
}

// measure is the one place the database and recordings sizes are computed. Both
// GET /api/v1/storage and GET /api/v1/admin/diagnostics call it, so the two
// views cannot disagree about a size.
func (d *StorageDeps) measure() (storageSizes, error) {
	dbBytes, err := regularFileBytes(d.DatabasePath, d.DatabasePath+"-wal", d.DatabasePath+"-shm")
	if err != nil {
		return storageSizes{}, err
	}
	recBytes, recFiles, err := recordingTree(d.DataDir)
	if err != nil {
		return storageSizes{}, err
	}
	return storageSizes{DatabaseBytes: dbBytes, RecordingsBytes: recBytes, RecordingFiles: recFiles}, nil
}

func (d *StorageDeps) view(ctx context.Context) (storageView, error) {
	sizes, err := d.measure()
	if err != nil {
		return storageView{}, err
	}
	counts, err := d.Counts.RecordingStatusCounts(ctx)
	if err != nil {
		return storageView{}, err
	}
	p := d.Policy.Resolved()
	out := storageView{
		DatabaseBytes:      sizes.DatabaseBytes,
		RecordingsBytes:    sizes.RecordingsBytes,
		RecordingFiles:     sizes.RecordingFiles,
		RecordingsByStatus: counts,
		RetentionPolicy: storagePolicy{
			RecordingDefaultDays:  p.RecordingDefaultDays,
			RecordingMaxDays:      p.RecordingMaxDays,
			TranscriptDefaultDays: p.TranscriptDefaultDays,
			TranscriptMaxDays:     p.TranscriptMaxDays,
			AuditRetentionDays:    p.AuditDays,
			BackupRetentionDays:   p.BackupDays,
			SweepIntervalSeconds:  int(p.Interval.Seconds()),
		},
	}
	if d.LastSweep != nil {
		if last, ok := d.LastSweep(); ok {
			out.LastSweep = &last
		}
	}
	return out, nil
}

// regularFileBytes sums the sizes of the named files that are regular files.
// A missing file counts as zero. A symlink or other non-regular entry counts as
// zero too, because it is never followed.
func regularFileBytes(paths ...string) (int64, error) {
	var total int64
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if fi.Mode().IsRegular() {
			total += fi.Size()
		}
	}
	return total, nil
}

// recordingTree counts the regular files under DataDir/recordings and their
// bytes. It walks with Lstat semantics: a symlink is neither followed nor
// counted, and a symlinked recordings root counts as nothing.
func recordingTree(dataDir string) (int64, int, error) {
	root := filepath.Join(dataDir, "recordings")
	fi, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	if !fi.IsDir() {
		return 0, 0, nil
	}
	var bytes int64
	var files int
	err = filepath.WalkDir(root, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		bytes += info.Size()
		files++
		return nil
	})
	return bytes, files, err
}
