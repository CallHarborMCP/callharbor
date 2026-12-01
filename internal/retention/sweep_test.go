package retention

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// fixture is a real store, a temp data dir and a sweeper with a fixed clock.
type fixture struct {
	t       *testing.T
	store   *storage.Store
	db      *sql.DB
	dataDir string
	now     time.Time
	sweeper *Sweeper
}

const stamp = "2026-12-01T00:00:00.000Z"

func newFixture(t *testing.T, policy config.RetentionPolicy) *fixture {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := storage.Open(ctx, filepath.Join(dataDir, "callharbor.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	// A second handle on the same file seeds rows directly. Store.db is unexported.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "callharbor.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &fixture{t: t, store: store, db: db, dataDir: dataDir, now: mustTime(t, stamp)}
	s, err := New(store, dataDir, policy, func() time.Time { return f.now }, slog.New(slog.DiscardHandler), 0)
	if err != nil {
		t.Fatal(err)
	}
	f.sweeper = s
	f.seedUsers()
	return f
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(storage.TimeLayout, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// exec runs a SQL statement against the store's database through the public
// fixture helper, so a test seeds the exact shape a real call would have.
func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.ExecContext(context.Background(), q, args...); err != nil {
		f.t.Fatalf("seed: %v\n%s", err, q)
	}
}

func (f *fixture) seedUsers() {
	f.exec(`INSERT INTO users (id, username, role, password_hash, created_at, updated_at) VALUES
		('alice', 'alice', 'user', 'h', ?, ?), ('bob', 'bob', 'user', 'h', ?, ?)`, stamp, stamp, stamp, stamp)
	f.exec(`INSERT INTO secrets (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at) VALUES
		('alice-key', 'alice', 'key', 'telnyx_api_key', x'00', x'00', 1, ?)`, stamp)
	f.exec(`INSERT INTO telephony_profiles (id, owner_user_id, name, provider, caller_number, api_secret_id, created_at, updated_at) VALUES
		('alice-tel', 'alice', 'main', 'telnyx', '+14155550100', 'alice-key', ?, ?)`, stamp, stamp)
	f.exec(`INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, created_at, updated_at) VALUES
		('alice-ai', 'alice', 'live', 'live_ws', 'https://ai.example.test', 'm', 'v', ?, ?)`, stamp, stamp)
}

// seedCall inserts a call for alice. An ended call gets ended_at and content.
func (f *fixture) seedCall(id string, endedAt string) {
	f.t.Helper()
	status, ended := "queued", any(nil)
	if endedAt != "" {
		status, ended = "ended", endedAt
	}
	f.exec(`INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at)
		VALUES (?, 'alice', 'alice-tel', 'alice-ai', ?, '+14155550111', ?, 300, ?, ?, ?)`, id, "k-"+id, status, stamp, stamp, ended)
	if endedAt != "" {
		f.exec(`INSERT INTO transcript_turns (call_id, owner_user_id, seq, speaker, finality, started_ms, text, recorded_at)
			VALUES (?, 'alice', 1, 'callee', 'final', 0, 'hi', ?)`, id, endedAt)
		f.exec(`INSERT INTO call_events (call_id, owner_user_id, seq, kind, occurred_at, recorded_at)
			VALUES (?, 'alice', 1, 'call.created', ?, ?)`, id, endedAt, endedAt)
	}
}

// seedRecording writes a finalized row and, when withFile is set, the encrypted
// file and its damaged copy at the path the id derives.
func (f *fixture) seedRecording(id, callID, status, createdAt, expiresAt string, withFile bool) string {
	f.t.Helper()
	rel := recording.RelPath("alice", id)
	f.exec(`INSERT INTO recordings (id, call_id, owner_user_id, status, storage_path, byte_count, key_version, created_at, finalized_at, expires_at)
		VALUES (?, ?, 'alice', ?, ?, 10, 1, ?, ?, ?)`, id, callID, status, rel, createdAt, createdAt, expiresAt)
	path := filepath.Join(f.dataDir, rel)
	if withFile {
		f.writeFile(path, "audio")
		f.writeFile(path+".damaged", "damaged")
	}
	return path
}

func (f *fixture) writeFile(path, body string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) run() Summary {
	f.t.Helper()
	sum, err := f.sweeper.RunOnce(context.Background())
	if err != nil {
		f.t.Fatalf("RunOnce: %v", err)
	}
	return sum
}

func defaultPolicy() config.RetentionPolicy {
	return config.DefaultRetentionPolicy()
}

// old is far enough before the fixture clock that every default window has passed.
const old = "2026-01-01T00:00:00.000Z"

// TestExpiredRecordingRemovedWithDamagedCopyAndRowDeleted covers the main path:
// an expired file, its damaged copy and the row all end up gone or deleted.
func TestExpiredRecordingRemovedWithDamagedCopyAndRowDeleted(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	// The call ended now, so its transcript window has not passed. Only the
	// recording has expired, and its row must keep its metadata.
	f.seedCall("c1", stamp)
	path := f.seedRecording("rec-expired", "c1", "complete", old, old, true)

	sum := f.run()
	if sum.RecordingsDeleted != 1 {
		t.Fatalf("RecordingsDeleted = %d, want 1", sum.RecordingsDeleted)
	}
	if exists(path) || exists(path+".damaged") {
		t.Fatal("expired audio or its damaged copy survived")
	}
	if n := f.count(`SELECT COUNT(*) FROM recordings WHERE id = 'rec-expired' AND status = 'deleted' AND byte_count = 10`); n != 1 {
		t.Fatal("row is not 'deleted' with metadata kept")
	}
}

// TestUnexpiredRecordingKept checks that a recording inside its window is untouched.
func TestUnexpiredRecordingKept(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.seedCall("c1", stamp)
	path := f.seedRecording("rec-fresh", "c1", "complete", stamp, "2099-01-01T00:00:00.000Z", true)
	sum := f.run()
	if sum.RecordingsDeleted != 0 || !exists(path) {
		t.Fatalf("unexpired recording removed: %+v", sum)
	}
}

// TestRecordingRowsInRecordingStateUntouched checks that an in-progress row
// and its file are never removed, even when they look old.
func TestRecordingRowsInRecordingStateUntouched(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.seedCall("c1", stamp)
	path := f.seedRecording("rec-live", "c1", "recording", old, "", true)
	f.run()
	if !exists(path) {
		t.Fatal("a recording in progress was removed")
	}
	if n := f.count(`SELECT COUNT(*) FROM recordings WHERE id = 'rec-live' AND status = 'recording'`); n != 1 {
		t.Fatal("in-progress row changed")
	}
}

// TestAdminMaxClampsRecordingRetention checks that a row is removed by the
// admin maximum even when its own expires_at is in the future.
func TestAdminMaxClampsRecordingRetention(t *testing.T) {
	policy := defaultPolicy()
	policy.RecordingMaxDays = 30
	f := newFixture(t, policy)
	f.seedCall("c1", old)
	// created 60 days ago but expiring far in the future: the 30-day max wins
	created := "2026-10-02T00:00:00.000Z"
	path := f.seedRecording("rec-maxed", "c1", "complete", created, "2099-01-01T00:00:00.000Z", true)
	f.run()
	if exists(path) {
		t.Fatal("recording older than the admin maximum survived")
	}
}

// TestRecordingPathMismatchSkipped checks that a row naming another path is
// skipped, and the file it names is not touched.
func TestRecordingPathMismatchSkipped(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.seedCall("c1", old)
	victim := filepath.Join(f.dataDir, "victim.txt")
	f.writeFile(victim, "keep me")
	f.exec(`INSERT INTO recordings (id, call_id, owner_user_id, status, storage_path, byte_count, key_version, created_at, finalized_at, expires_at)
		VALUES ('rec-bad', 'c1', 'alice', 'complete', 'victim.txt', 10, 1, ?, ?, ?)`, old, old, old)
	sum := f.run()
	if sum.RecordingsSkipped != 1 || sum.RecordingsDeleted != 0 {
		t.Fatalf("summary = %+v, want one skip", sum)
	}
	if !exists(victim) {
		t.Fatal("a file outside the recordings tree was removed")
	}
	if n := f.count(`SELECT COUNT(*) FROM recordings WHERE id = 'rec-bad' AND status = 'complete'`); n != 1 {
		t.Fatal("skipped row changed")
	}
}

// TestSymlinkRecordingNotFollowed checks that a symlink in the owner directory is
// never followed, so a target outside the tree is safe.
func TestSymlinkRecordingNotFollowed(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	outside := filepath.Join(t.TempDir(), "outside.bin")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	ownerDir := filepath.Join(f.dataDir, "recordings", "alice")
	if err := os.MkdirAll(ownerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(ownerDir, "rec-link.chrec")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	// Old enough to be an orphan, and with no row.
	aged := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(outside, aged, aged); err != nil {
		t.Fatal(err)
	}
	f.now = time.Now()
	f.run()
	if !exists(outside) {
		t.Fatal("the symlink target outside the tree was removed")
	}
}

// TestOrphanFilesAgeGuard checks that an orphan is removed only after 24 hours,
// and a file with a live row is never removed.
func TestOrphanFilesAgeGuard(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.seedCall("c1", stamp)
	owner := filepath.Join(f.dataDir, "recordings", "alice")
	young := filepath.Join(owner, "rec-young.chrec")
	aged := filepath.Join(owner, "rec-aged.chrec")
	live := f.seedRecording("rec-live2", "c1", "complete", stamp, "2099-01-01T00:00:00.000Z", true)
	f.writeFile(young, "x")
	f.writeFile(aged, "x")

	now := f.now
	setAge := func(p string, age time.Duration) {
		ts := now.Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	setAge(young, 23*time.Hour)
	setAge(aged, 25*time.Hour)
	setAge(live, 100*time.Hour)

	sum := f.run()
	if !exists(young) {
		t.Fatal("orphan younger than 24h was removed")
	}
	if exists(aged) {
		t.Fatal("orphan older than 24h survived")
	}
	if !exists(live) {
		t.Fatal("a file with a live row was removed")
	}
	if sum.OrphanFilesRemoved != 1 {
		t.Fatalf("OrphanFilesRemoved = %d, want 1", sum.OrphanFilesRemoved)
	}
}

// TestProbeFileGuard removes a write probe older than an hour and keeps a fresh one.
func TestProbeFileGuard(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	fresh := filepath.Join(f.dataDir, ".write-probe-fresh")
	stale := filepath.Join(f.dataDir, ".write-probe-stale")
	f.writeFile(fresh, "")
	f.writeFile(stale, "")
	if err := os.Chtimes(stale, f.now.Add(-2*time.Hour), f.now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fresh, f.now.Add(-10*time.Minute), f.now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	sum := f.run()
	if exists(stale) || !exists(fresh) || sum.ProbesRemoved != 1 {
		t.Fatalf("probe handling wrong: stale=%v fresh=%v removed=%d", exists(stale), exists(fresh), sum.ProbesRemoved)
	}
}

// TestCallContentPurgedWhileRecordingKept checks that a call past its transcript
// window loses its text and keeps its row and retained recording.
func TestCallContentPurgedWhileRecordingKept(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.seedCall("c1", old)
	f.seedRecording("rec-c1", "c1", "complete", stamp, "2099-01-01T00:00:00.000Z", true)
	sum := f.run()
	if sum.CallContentPurged != 1 || sum.CallsPurged != 0 {
		t.Fatalf("summary = %+v, want one content purge", sum)
	}
	if n := f.count(`SELECT COUNT(*) FROM transcript_turns WHERE call_id = 'c1'`); n != 0 {
		t.Fatal("transcript survived its window")
	}
	if n := f.count(`SELECT COUNT(*) FROM calls WHERE id = 'c1'`); n != 1 {
		t.Fatal("call row removed while its recording is retained")
	}
	if n := f.count(`SELECT COUNT(*) FROM recordings WHERE call_id = 'c1' AND status = 'complete'`); n != 1 {
		t.Fatal("recording row changed by a content purge")
	}
}

// TestCallWithoutRecordingPurgedInFull checks that a call with no recording at
// all is removed in full, including the call row.
func TestCallWithoutRecordingPurgedInFull(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.seedCall("c1", old)
	sum := f.run()
	if sum.CallsPurged != 1 {
		t.Fatalf("CallsPurged = %d, want 1", sum.CallsPurged)
	}
	if n := f.count(`SELECT COUNT(*) FROM calls WHERE id = 'c1'`); n != 0 {
		t.Fatal("call row survived a full purge")
	}
}

// TestCallWithDeletedRecordingPurgedInFull checks that a call whose recording
// was already marked deleted is treated as having no retained recording.
func TestCallWithDeletedRecordingPurgedInFull(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.seedCall("c1", old)
	f.seedRecording("rec-gone", "c1", "deleted", old, old, false)
	sum := f.run()
	if sum.CallsPurged != 1 {
		t.Fatalf("CallsPurged = %d, want 1", sum.CallsPurged)
	}
}

// TestNonTerminalCallsNeverPurged checks that a call still in progress is never
// touched, however old its creation time.
func TestNonTerminalCallsNeverPurged(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.seedCall("live", "")
	f.run()
	if n := f.count(`SELECT COUNT(*) FROM calls WHERE id = 'live'`); n != 1 {
		t.Fatal("a non-terminal call was purged")
	}
}

// TestTranscriptWindowShorterThanRecording checks that a transcript window
// shorter than the recording window purges text while the recording stays.
func TestTranscriptWindowShorterThanRecording(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.exec(`UPDATE users SET transcript_retention_days = 10, recording_retention_days = 365 WHERE id = 'alice'`)
	// ended 20 days ago: past the 10-day transcript window, inside the recording window
	ended := "2026-11-11T00:00:00.000Z"
	f.seedCall("c1", ended)
	f.seedRecording("rec-c1", "c1", "complete", ended, "2099-01-01T00:00:00.000Z", true)
	sum := f.run()
	if sum.CallContentPurged != 1 {
		t.Fatalf("content purged = %d, want 1", sum.CallContentPurged)
	}
	if n := f.count(`SELECT COUNT(*) FROM recordings WHERE call_id = 'c1' AND status = 'complete'`); n != 1 {
		t.Fatal("recording removed by a shorter transcript window")
	}
}

// TestRecordingWindowShorterThanTranscript checks the other order: the
// recording expires while the transcript is still in its longer window.
func TestRecordingWindowShorterThanTranscript(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	f.exec(`UPDATE users SET transcript_retention_days = 365, recording_retention_days = 10 WHERE id = 'alice'`)
	ended := "2026-11-11T00:00:00.000Z"
	f.seedCall("c1", ended)
	path := f.seedRecording("rec-c1", "c1", "complete", ended, "2026-11-21T00:00:00.000Z", true)
	sum := f.run()
	if sum.RecordingsDeleted != 1 || exists(path) {
		t.Fatalf("expired recording kept: %+v", sum)
	}
	// The transcript is inside its 365-day window and stays.
	if n := f.count(`SELECT COUNT(*) FROM transcript_turns WHERE call_id = 'c1'`); n != 1 {
		t.Fatal("transcript removed inside its window")
	}
}

// TestAuditPurgeCutoff checks that audit events older than the configured
// window are removed and newer ones are kept.
func TestAuditPurgeCutoff(t *testing.T) {
	policy := defaultPolicy()
	policy.AuditDays = 30
	f := newFixture(t, policy)
	f.exec(`INSERT INTO audit_events (occurred_at, actor_user_id, actor_role, action, resource_type, outcome) VALUES
		('2026-01-01T00:00:00.000Z', 'alice', 'user', 'login', 'session', 'success'),
		('2026-11-25T00:00:00.000Z', 'alice', 'user', 'login', 'session', 'success')`)
	sum := f.run()
	if !sum.AuditPurged {
		t.Fatal("audit purge did not run")
	}
	if n := f.count(`SELECT COUNT(*) FROM audit_events`); n != 1 {
		t.Fatalf("audit rows = %d, want 1", n)
	}
}

// TestSessionsReceiptsThrottlesCleaned checks the cleanup categories end to end.
func TestSessionsReceiptsThrottlesCleaned(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	hash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	f.exec(`INSERT INTO sessions (token_hash, csrf_token, user_id, created_at, last_seen_at, expires_at) VALUES (?, ?, 'alice', ?, ?, ?)`,
		hash, "cccccccccccccccccccccccccccccccccccccccc", old, old, old)
	f.exec(`INSERT INTO provider_webhook_receipts (provider, provider_event_id, received_at) VALUES ('telnyx', 'old-evt', ?)`, old)
	f.exec(`INSERT INTO login_throttle (key, failures, window_started_at, updated_at) VALUES ('user:old', 1, ?, ?)`, old, old)
	sum := f.run()
	if sum.SessionsPurged != 1 || sum.ReceiptsPurged != 1 || sum.ThrottlesPurged != 1 {
		t.Fatalf("summary = %+v", sum)
	}
}

// TestLastSummaryAndStop checks that the last pass is kept and Stop ends Run.
func TestLastSummaryAndStop(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	if _, ok := f.sweeper.LastSummary(); ok {
		t.Fatal("summary reported before any pass")
	}
	f.run()
	sum, ok := f.sweeper.LastSummary()
	if !ok || sum.FinishedAt.IsZero() {
		t.Fatalf("LastSummary = %+v, %v", sum, ok)
	}
	done := make(chan error, 1)
	go func() { done <- f.sweeper.Run(context.Background()) }()
	f.sweeper.Stop()
	f.sweeper.Stop() // idempotent
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}

// TestZeroPolicyDoesNotExpireEverything is the regression for a zero-value
// policy: a terminal call that ended just now must survive a pass, because a
// zero transcript window would otherwise make every terminal call expired.
func TestZeroPolicyDoesNotExpireEverything(t *testing.T) {
	f := newFixture(t, config.RetentionPolicy{})
	f.seedCall("fresh", stamp)
	f.run()
	if n := f.count(`SELECT COUNT(*) FROM calls WHERE id = 'fresh'`); n != 1 {
		t.Fatal("a call that ended now was purged under a zero-value policy")
	}
}

// TestNewRejectsRelativeDataDir keeps a relative data directory out of the sweep.
func TestNewRejectsRelativeDataDir(t *testing.T) {
	if _, err := New(new(storage.Store), "relative", defaultPolicy(), nil, nil, 0); err == nil {
		t.Fatal("relative data dir accepted")
	}
}

// A restore killed mid-run leaves a .restore-* staging directory in the data
// directory. The startup sweep removes it, since the open database means any
// staging is dead.
func TestSweepRemovesRestoreStagingDirectories(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	stale := filepath.Join(f.dataDir, ".restore-killed")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	f.writeFile(filepath.Join(stale, "callharbor.db"), "partial")
	f.run()
	if exists(stale) {
		t.Fatal("sweep left a stale restore staging directory")
	}
}

// A symlink with the staging prefix is never removed or followed by the sweep.
func TestSweepLeavesRestoreStagingSymlinkAlone(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.dataDir, ".restore-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	f.run()
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("sweep removed the symlink: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("sweep followed the symlink: %v", err)
	}
}

// Staging removal runs on every pass, not only at startup. The summary reports
// how many directories each pass removed, so a later pass that finds new
// staging reports it too.
func TestSweepReportsStagingRemovedOnEveryPass(t *testing.T) {
	f := newFixture(t, defaultPolicy())
	stale := filepath.Join(f.dataDir, ".restore-first")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	first, err := f.sweeper.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first.StagingDirsRemoved != 1 {
		t.Fatalf("first pass StagingDirsRemoved = %d, want 1", first.StagingDirsRemoved)
	}

	later := filepath.Join(f.dataDir, ".restore-later")
	if err := os.Mkdir(later, 0o700); err != nil {
		t.Fatal(err)
	}
	second, err := f.sweeper.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.StagingDirsRemoved != 1 || exists(later) {
		t.Fatalf("second pass StagingDirsRemoved = %d, exists=%v; want 1 and removed", second.StagingDirsRemoved, exists(later))
	}
}
