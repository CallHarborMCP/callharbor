// Package retention runs the bounded, in-process cleanup that enforces the
// installation's retention policy. Every pass is bounded, every deletion is
// audited by counts only, and nothing here logs a path, a call id or content.
package retention

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const (
	// DefaultBatch bounds how many rows one category touches per pass.
	DefaultBatch = 500
	// sessionGrace keeps expired or revoked sessions for one day.
	sessionGrace = 24 * time.Hour
	// receiptRetention keeps provider webhook receipts for seven days.
	receiptRetention = 7 * 24 * time.Hour
	// orphanGrace protects recording files whose row may still be in flight.
	orphanGrace = 24 * time.Hour
	// probeGrace protects a write probe that a starting process may still hold.
	probeGrace  = time.Hour
	probePrefix = ".write-probe-"
)

// Store is what the sweep reads and writes. storage.Store satisfies it.
type Store interface {
	ListExpiredRecordings(ctx context.Context, now string, maxDays, limit int) ([]storage.ExpiredRecording, error)
	MarkRecordingDeleted(ctx context.Context, id string) error
	ListCallsPastTranscriptRetention(ctx context.Context, now string, maxDays, limit int) ([]storage.CallPastTranscriptRetention, error)
	PurgeCall(ctx context.Context, callID, now string) error
	PurgeCallContent(ctx context.Context, callID, now string) error
	PurgeAudit(ctx context.Context, cutoff, now string) error
	PurgeExpiredSessions(ctx context.Context, cutoff string) (int64, error)
	PurgeWebhookReceipts(ctx context.Context, cutoff string) (int64, error)
	PurgeStaleThrottles(ctx context.Context, cutoff string) (int64, error)
	RecordingRowExists(ctx context.Context, id string) (bool, error)
}

// Summary is the outcome of one pass. Counts only, never ids or paths.
type Summary struct {
	FinishedAt         time.Time `json:"finished_at"`
	RecordingsDeleted  int       `json:"recordings_deleted"`
	RecordingsSkipped  int       `json:"recordings_skipped"`
	CallsPurged        int       `json:"calls_purged"`
	CallContentPurged  int       `json:"call_content_purged"`
	AuditPurged        bool      `json:"audit_purged"`
	SessionsPurged     int64     `json:"sessions_purged"`
	ReceiptsPurged     int64     `json:"receipts_purged"`
	ThrottlesPurged    int64     `json:"throttles_purged"`
	OrphanFilesRemoved int       `json:"orphan_files_removed"`
	ProbesRemoved      int       `json:"probes_removed"`
	StagingDirsRemoved int       `json:"staging_dirs_removed"`
	Errors             int       `json:"errors"`
}

// Sweeper runs retention passes against one data directory.
type Sweeper struct {
	store   Store
	dataDir string
	policy  config.RetentionPolicy
	now     func() time.Time
	logger  *slog.Logger
	batch   int

	mu      sync.Mutex
	last    Summary
	hasLast bool
	stop    chan struct{}
	stopped sync.Once
}

// New builds a sweeper. A nil clock is time.Now, a nil logger discards, and a
// non-positive batch uses DefaultBatch.
func New(store Store, dataDir string, policy config.RetentionPolicy, now func() time.Time, logger *slog.Logger, batch int) (*Sweeper, error) {
	if store == nil {
		return nil, errors.New("retention: nil store")
	}
	if !filepath.IsAbs(dataDir) {
		return nil, errors.New("retention: data directory must be absolute")
	}
	if now == nil {
		now = time.Now
	}
	// A zero day window would expire everything, so an unset field takes its
	// default here as well, even when the caller did not resolve the policy.
	policy = policy.Resolved()
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if batch <= 0 {
		batch = DefaultBatch
	}
	return &Sweeper{
		store: store, dataDir: dataDir, policy: policy, now: now,
		logger: logger, batch: batch, stop: make(chan struct{}),
	}, nil
}

// LastSummary returns the most recent pass, and whether one has run.
func (s *Sweeper) LastSummary() (Summary, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last, s.hasLast
}

// Run performs a pass immediately and then one every interval until ctx ends
// or Stop is called. It returns nil on a clean stop.
func (s *Sweeper) Run(ctx context.Context) error {
	interval := s.policy.Interval
	if interval <= 0 {
		// A zero interval is an unset policy, not a request to spin. The
		// configured default applies, as it does when config.Load runs.
		interval = config.DefaultRetentionPolicy().Interval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.stop:
			return nil
		case <-ticker.C:
			if _, err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
				s.logger.Error("retention pass failed", "error", err.Error())
			}
		}
	}
}

// Stop ends Run. It is safe to call more than once.
func (s *Sweeper) Stop() {
	s.stopped.Do(func() { close(s.stop) })
}

// RunOnce performs one bounded pass in the documented order. A failure in one
// category is counted and logged, and the next category still runs. The
// returned error is non-nil only when the clock or the store is unusable.
func (s *Sweeper) RunOnce(ctx context.Context) (Summary, error) {
	now := s.now().UTC()
	nowStr := now.Format(storage.TimeLayout)
	var sum Summary
	var firstErr error
	note := func(what string, err error) {
		sum.Errors++
		if firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", what, err)
		}
		s.logger.Error("retention step failed", "step", what, "error", err.Error())
	}

	s.sweepRecordings(ctx, nowStr, &sum, note)
	s.sweepTranscripts(ctx, nowStr, &sum, note)
	if err := s.store.PurgeAudit(ctx, now.Add(-time.Duration(s.policy.AuditDays)*24*time.Hour).Format(storage.TimeLayout), nowStr); err != nil {
		note("audit", err)
	} else {
		sum.AuditPurged = true
	}
	s.sweepCleanup(ctx, now, &sum, note)
	s.sweepOrphans(ctx, now, &sum, note)
	s.sweepRestoreStaging(note, &sum)

	sum.FinishedAt = now
	s.mu.Lock()
	s.last = sum
	s.hasLast = true
	s.mu.Unlock()
	s.logger.Info("retention pass finished",
		"recordings_deleted", sum.RecordingsDeleted, "recordings_skipped", sum.RecordingsSkipped,
		"calls_purged", sum.CallsPurged, "call_content_purged", sum.CallContentPurged,
		"sessions_purged", sum.SessionsPurged, "receipts_purged", sum.ReceiptsPurged,
		"throttles_purged", sum.ThrottlesPurged, "orphan_files_removed", sum.OrphanFilesRemoved,
		"probes_removed", sum.ProbesRemoved, "staging_dirs_removed", sum.StagingDirsRemoved, "errors", sum.Errors)
	return sum, firstErr
}

// sweepRecordings removes expired recording files and then marks their rows
// deleted. A file that cannot be removed leaves its row untouched, so the next
// pass retries it. A row whose stored path is not the one its id derives is
// skipped and never touched on disk.
func (s *Sweeper) sweepRecordings(ctx context.Context, nowStr string, sum *Summary, note func(string, error)) {
	rows, err := s.store.ListExpiredRecordings(ctx, nowStr, s.policy.RecordingMaxDays, s.batch)
	if err != nil {
		note("list expired recordings", err)
		return
	}
	for _, r := range rows {
		if r.StoragePath != recording.RelPath(r.OwnerUserID, r.ID) {
			sum.RecordingsSkipped++
			s.logger.Warn("recording skipped: stored path does not match its id", "recording_id", r.ID)
			continue
		}
		path, err := recording.Path(s.dataDir, r.OwnerUserID, r.ID)
		if err != nil {
			sum.RecordingsSkipped++
			continue
		}
		if err := removeIfExists(path); err != nil {
			note("remove recording file", err)
			continue
		}
		if err := removeIfExists(path + ".damaged"); err != nil {
			note("remove damaged copy", err)
			continue
		}
		if err := s.store.MarkRecordingDeleted(ctx, r.ID); err != nil {
			note("mark recording deleted", err)
			continue
		}
		sum.RecordingsDeleted++
	}
}

// sweepTranscripts purges terminal calls past their owner's transcript window.
// A call keeps its row when its recording is still retained, and loses only
// its text. A call with no live recording is purged in full.
func (s *Sweeper) sweepTranscripts(ctx context.Context, nowStr string, sum *Summary, note func(string, error)) {
	calls, err := s.store.ListCallsPastTranscriptRetention(ctx, nowStr, s.policy.TranscriptMaxDays, s.batch)
	if err != nil {
		note("list calls past transcript retention", err)
		return
	}
	for _, c := range calls {
		if c.RecordingRetained {
			if err := s.store.PurgeCallContent(ctx, c.CallID, nowStr); err != nil {
				note("purge call content", err)
				continue
			}
			sum.CallContentPurged++
			continue
		}
		if err := s.store.PurgeCall(ctx, c.CallID, nowStr); err != nil {
			note("purge call", err)
			continue
		}
		sum.CallsPurged++
	}
}

// sweepCleanup removes sessions, webhook receipts and stale login throttles.
func (s *Sweeper) sweepCleanup(ctx context.Context, now time.Time, sum *Summary, note func(string, error)) {
	n, err := s.store.PurgeExpiredSessions(ctx, now.Add(-sessionGrace).Format(storage.TimeLayout))
	if err != nil {
		note("purge sessions", err)
	} else {
		sum.SessionsPurged = n
	}
	n, err = s.store.PurgeWebhookReceipts(ctx, now.Add(-receiptRetention).Format(storage.TimeLayout))
	if err != nil {
		note("purge webhook receipts", err)
	} else {
		sum.ReceiptsPurged = n
	}
	// The throttle is stale a full day after its last change. Its window and
	// lockout are both 15 minutes, so a row this old decides nothing.
	n, err = s.store.PurgeStaleThrottles(ctx, now.Add(-24*time.Hour).Format(storage.TimeLayout))
	if err != nil {
		note("purge login throttles", err)
	} else {
		sum.ThrottlesPurged = n
	}
}

// sweepRestoreStaging removes .restore-* staging directories left by a restore
// that was killed. It runs on every pass, not only at startup. The database is
// open at this point, and no restore can be running against the data directory
// while the server is up, so any staging is dead. Only real directories are removed; see datadir.RemoveStaleStaging.
func (s *Sweeper) sweepRestoreStaging(note func(string, error), sum *Summary) {
	n, err := datadir.RemoveStaleStaging(s.dataDir)
	sum.StagingDirsRemoved = n
	if err != nil {
		note("restore staging", err)
	}
}

// sweepOrphans removes write probes left by an interrupted start, and recording
// files with no live row, when they are older than their grace period. It never
// follows a symlink and never leaves the recordings tree.
func (s *Sweeper) sweepOrphans(ctx context.Context, now time.Time, sum *Summary, note func(string, error)) {
	s.sweepProbes(now, sum)
	s.sweepRecordingOrphans(ctx, now, sum, note)
}

func (s *Sweeper) sweepProbes(now time.Time, sum *Summary) {
	entries, err := os.ReadDir(s.dataDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), probePrefix) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < probeGrace {
			continue
		}
		if err := os.Remove(filepath.Join(s.dataDir, e.Name())); err == nil {
			sum.ProbesRemoved++
		}
	}
}

func (s *Sweeper) sweepRecordingOrphans(ctx context.Context, now time.Time, sum *Summary, note func(string, error)) {
	root := filepath.Join(s.dataDir, "recordings")
	owners, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, owner := range owners {
		// Only real directories are descended into. A symlink is never followed.
		if !owner.IsDir() {
			continue
		}
		ownerDir := filepath.Join(root, owner.Name())
		files, err := os.ReadDir(ownerDir)
		if err != nil {
			note("read owner recordings", err)
			continue
		}
		for _, f := range files {
			if !f.Type().IsRegular() {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			id := recordingIDOf(f.Name())
			if id == "" {
				continue
			}
			info, err := f.Info()
			if err != nil || now.Sub(info.ModTime()) < orphanGrace {
				continue
			}
			live, err := s.store.RecordingRowExists(ctx, id)
			if err != nil {
				note("check recording row", err)
				continue
			}
			if live {
				continue
			}
			if err := os.Remove(filepath.Join(ownerDir, f.Name())); err == nil {
				sum.OrphanFilesRemoved++
			} else if !errors.Is(err, fs.ErrNotExist) {
				note("remove orphan recording file", err)
			}
		}
	}
}

// recordingIDOf returns the recording id a file name belongs to, or "" when
// the name is not a recording file. A temp file's id is its prefix before the
// first dot, so <id>.chrec, <id>.chrec.damaged and any <id>.<suffix> match.
func recordingIDOf(name string) string {
	id, _, ok := strings.Cut(name, ".")
	if !ok || id == "" {
		return ""
	}
	return id
}

// removeIfExists removes path and treats a missing file as already removed.
func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
