package storage

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const retNow = "2026-12-01T00:00:00.000Z"

// seedEndedCall inserts a terminal call for alice that ended at endedAt, with
// one transcript turn, one event and one brief.
func seedEndedCall(t *testing.T, s *Store, callID, endedAt string) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at)
		VALUES (?, 'alice', 'alice-tel', 'alice-ai', ?, '+14155550111', 'ended', 300, ?, ?, ?)`, callID, "k-"+callID, endedAt, endedAt, endedAt); err != nil {
		t.Fatal(err)
	}
	seedContent(t, s, callID, endedAt)
}

func seedContent(t *testing.T, s *Store, callID, ts string) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO transcript_turns (call_id, owner_user_id, seq, speaker, finality, started_ms, text, recorded_at)
		VALUES (?, 'alice', 1, 'callee', 'final', 0, 'hi', ?)`, callID, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO call_events (call_id, owner_user_id, seq, kind, occurred_at, recorded_at)
		VALUES (?, 'alice', 1, 'call.created', ?, ?)`, callID, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO call_briefs (call_id, owner_user_id, version, content_json, content_sha256, created_at)
		VALUES (?, 'alice', 1, '{}', ?, ?)`, callID, strings.Repeat("c", 64), ts); err != nil {
		t.Fatal(err)
	}
}

func seedRecordingRow(t *testing.T, s *Store, id, callID, status, createdAt, expiresAt string) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(), `INSERT INTO recordings
		(id, call_id, owner_user_id, status, storage_path, byte_count, key_version, created_at, finalized_at, expires_at)
		VALUES (?, ?, 'alice', ?, ?, 10, 1, ?, ?, ?)`,
		id, callID, status, "recordings/alice/"+id+".chrec", createdAt, createdAt, expiresAt); err != nil {
		t.Fatal(err)
	}
}

// TestPurgeCallRemovesEveryChildTable checks that a full purge removes each
// table that references calls, including the recording row and its text.
func TestPurgeCallRemovesEveryChildTable(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "purge-full.db"))
	seedTenants(t, s)
	seedEndedCall(t, s, "gone", "2026-01-01T00:00:00.000Z")
	seedRecordingRow(t, s, "rec-gone", "gone", "complete", testTime, testTime)
	if _, err := s.db.ExecContext(ctx, `UPDATE calls SET outcome = 'success', outcome_reason_codes = '[]',
		outcome_evidence = '[]', outcome_source = 'technical', outcome_assessed_at = ? WHERE id = 'gone'`, testTime); err != nil {
		t.Fatal(err)
	}

	if err := s.PurgeCall(ctx, "gone", testTime); err != nil {
		t.Fatalf("PurgeCall: %v", err)
	}
	for _, table := range []string{"calls", "recordings", "transcript_turns", "call_events", "call_briefs"} {
		if n := scalarInt(t, s, "SELECT COUNT(*) FROM "+table+" WHERE "+callColumn(table)+" = 'gone'"); n != 0 {
			t.Fatalf("%s rows after full purge = %d", table, n)
		}
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM retention_purge_markers"); n != 0 {
		t.Fatalf("marker left open: %d", n)
	}
}

func callColumn(table string) string {
	if table == "calls" {
		return "id"
	}
	return "call_id"
}

// TestPurgeCallContentKeepsCallAndRecording removes the text and keeps the
// call row and the recording row, and the append-only guards hold afterwards.
func TestPurgeCallContentKeepsCallAndRecording(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "purge-content.db"))
	seedTenants(t, s)
	seedEndedCall(t, s, "kept", "2026-01-01T00:00:00.000Z")
	seedRecordingRow(t, s, "rec-kept", "kept", "complete", testTime, testTime)

	if err := s.PurgeCallContent(ctx, "kept", testTime); err != nil {
		t.Fatalf("PurgeCallContent: %v", err)
	}
	for _, table := range []string{"transcript_turns", "call_events", "call_briefs"} {
		if n := scalarInt(t, s, "SELECT COUNT(*) FROM "+table+" WHERE call_id = 'kept'"); n != 0 {
			t.Fatalf("%s rows after content purge = %d", table, n)
		}
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM calls WHERE id = 'kept'"); n != 1 {
		t.Fatalf("call row missing after content purge")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM recordings WHERE call_id = 'kept' AND status = 'complete'"); n != 1 {
		t.Fatalf("recording row changed by content purge")
	}
	expectExecError(t, s, "DELETE FROM calls WHERE id = 'kept'")
	// The content is gone, so re-seed one row to prove the guard still holds.
	seedContent(t, s, "kept", "2026-01-01T00:00:00.000Z")
	expectExecError(t, s, "DELETE FROM transcript_turns WHERE call_id = 'kept'")
}

func TestPurgeCallContentRejectsEmptyID(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "purge-content-empty.db"))
	if err := s.PurgeCallContent(context.Background(), "", testTime); err == nil {
		t.Fatal("empty call id accepted")
	}
}

// TestGuardedDeleteStillRejectsPlainDelete confirms the triggers still refuse a
// delete outside a purge marker on every guarded table.
func TestGuardedDeleteStillRejectsPlainDelete(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "guards.db"))
	seedTenants(t, s)
	seedEndedCall(t, s, "guarded", "2026-01-01T00:00:00.000Z")
	seedRecordingRow(t, s, "rec-guarded", "guarded", "complete", testTime, testTime)
	expectExecError(t, s, "DELETE FROM calls WHERE id = 'guarded'")
	expectExecError(t, s, "DELETE FROM transcript_turns WHERE call_id = 'guarded'")
	expectExecError(t, s, "DELETE FROM recordings WHERE id = 'rec-guarded'")
	if _, err := s.db.ExecContext(context.Background(), `INSERT INTO audit_events (occurred_at, actor_user_id, actor_role, action, resource_type, outcome)
		VALUES ('2026-01-01T00:00:00.000Z', 'alice', 'user', 'login', 'session', 'success')`); err != nil {
		t.Fatal(err)
	}
	expectExecError(t, s, "DELETE FROM audit_events")
}

func TestListExpiredRecordingsHonoursExpiryAndAdminMax(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "expired.db"))
	seedTenants(t, s)
	seedEndedCall(t, s, "c1", "2026-01-01T00:00:00.000Z")
	seedEndedCall(t, s, "c2", "2026-01-01T00:00:00.000Z")
	seedEndedCall(t, s, "c3", "2026-01-01T00:00:00.000Z")
	seedEndedCall(t, s, "c4", "2026-01-01T00:00:00.000Z")
	const old = "2026-01-01T00:00:00.000Z"
	const fresh = "2026-11-30T00:00:00.000Z"
	// created before the 365-day admin cutoff (2025-12-01), so the maximum applies
	const ancient = "2025-06-01T00:00:00.000Z"
	// past its own expiry
	seedRecordingRow(t, s, "r-expired", "c1", "complete", fresh, old)
	// unexpired by expires_at, but older than the admin maximum (365 days)
	seedRecordingRow(t, s, "r-maxed", "c2", "partial", ancient, "2099-01-01T00:00:00.000Z")
	// unexpired and within the maximum
	seedRecordingRow(t, s, "r-kept", "c3", "complete", fresh, "2099-01-01T00:00:00.000Z")
	// a recording still being written is never listed
	seedRecordingRow(t, s, "r-live", "c4", "recording", ancient, "")

	got, err := s.ListExpiredRecordings(ctx, retNow, 365, 10)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	if want := []string{"r-expired", "r-maxed"}; !slices.Equal(ids, want) {
		t.Fatalf("expired ids = %v, want %v", ids, want)
	}
	if got[0].StoragePath == "" || got[0].OwnerUserID != "alice" {
		t.Fatalf("row = %+v", got[0])
	}
}

func TestMarkRecordingDeletedKeepsRowAndMetadata(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "mark.db"))
	seedTenants(t, s)
	seedEndedCall(t, s, "c1", "2026-01-01T00:00:00.000Z")
	seedRecordingRow(t, s, "r1", "c1", "complete", testTime, testTime)
	if err := s.MarkRecordingDeleted(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM recordings WHERE id = 'r1' AND status = 'deleted' AND byte_count = 10"); n != 1 {
		t.Fatal("deleted row lost its metadata or status")
	}
	// A recording that is still being written is not marked.
	seedEndedCall(t, s, "c2", "2026-01-01T00:00:00.000Z")
	seedRecordingRow(t, s, "r2", "c2", "recording", testTime, "")
	if err := s.MarkRecordingDeleted(ctx, "r2"); err != nil {
		t.Fatal(err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM recordings WHERE id = 'r2' AND status = 'recording'"); n != 1 {
		t.Fatal("a recording in progress was marked deleted")
	}
}

func TestListCallsPastTranscriptRetentionPerOwnerWindow(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "transcript.db"))
	seedTenants(t, s)
	// alice's transcript window is 90 days by default; a call ended 100 days ago is past it.
	seedEndedCall(t, s, "old", "2026-08-23T00:00:00.000Z")
	seedEndedCall(t, s, "recent", "2026-11-20T00:00:00.000Z")
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET transcript_retention_days = 365 WHERE id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	// with alice at 365 days, neither call is past its window
	got, err := s.ListCallsPastTranscriptRetention(ctx, retNow, 365, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("365-day owner listed %v", got)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET transcript_retention_days = 90 WHERE id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	got, err = s.ListCallsPastTranscriptRetention(ctx, retNow, 365, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].CallID != "old" {
		t.Fatalf("90-day owner listed %+v, want only old", got)
	}
}

func TestListCallsPastTranscriptRetentionSkipsNonTerminalAndPurgedCalls(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "transcript-skip.db"))
	seedTenants(t, s)
	// A queued call has no ended_at and is never listed.
	if _, err := s.db.ExecContext(ctx, `UPDATE calls SET ended_at = NULL WHERE id = 'alice-call'`); err != nil {
		t.Fatal(err)
	}
	// An old terminal call with no content and a retained recording is already settled.
	seedEndedCall(t, s, "settled", "2026-01-01T00:00:00.000Z")
	seedRecordingRow(t, s, "r-settled", "settled", "complete", testTime, "2099-01-01T00:00:00.000Z")
	if err := s.PurgeCallContent(ctx, "settled", testTime); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListCallsPastTranscriptRetention(ctx, retNow, 365, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("listed %+v, want none", got)
	}
}

func TestPurgeSessionsThrottlesAndReceipts(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "cleanup.db"))
	seedTenants(t, s)
	const cutoff = "2026-11-30T00:00:00.000Z"
	const old = "2026-11-01T00:00:00.000Z"
	const recent = "2026-11-30T12:00:00.000Z"
	hash := strings.Repeat("a", 64)
	stmts := []string{
		// expired long ago: purged
		`INSERT INTO sessions (token_hash, csrf_token, user_id, created_at, last_seen_at, expires_at) VALUES ('` + hash + `', '` + strings.Repeat("x", 40) + `', 'alice', '` + old + `', '` + old + `', '` + old + `')`,
		// revoked long ago: purged
		`INSERT INTO sessions (token_hash, csrf_token, user_id, created_at, last_seen_at, expires_at, revoked_at) VALUES ('` + strings.Repeat("b", 64) + `', '` + strings.Repeat("x", 40) + `', 'alice', '` + old + `', '` + old + `', '2099-01-01T00:00:00.000Z', '` + old + `')`,
		// live: kept
		`INSERT INTO sessions (token_hash, csrf_token, user_id, created_at, last_seen_at, expires_at) VALUES ('` + strings.Repeat("c", 64) + `', '` + strings.Repeat("x", 40) + `', 'alice', '` + recent + `', '` + recent + `', '2099-01-01T00:00:00.000Z')`,
		`INSERT INTO provider_webhook_receipts (provider, provider_event_id, received_at) VALUES ('telnyx', 'old-evt', '` + old + `')`,
		`INSERT INTO provider_webhook_receipts (provider, provider_event_id, received_at) VALUES ('telnyx', 'new-evt', '` + recent + `')`,
		`INSERT INTO login_throttle (key, failures, window_started_at, locked_until, updated_at) VALUES ('user:old', 1, '` + old + `', NULL, '` + old + `')`,
		`INSERT INTO login_throttle (key, failures, window_started_at, locked_until, updated_at) VALUES ('user:locked', 5, '` + old + `', '2099-01-01T00:00:00.000Z', '` + old + `')`,
		`INSERT INTO login_throttle (key, failures, window_started_at, updated_at) VALUES ('user:recent', 1, '` + recent + `', '` + recent + `')`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.PurgeExpiredSessions(ctx, cutoff); err != nil || n != 2 {
		t.Fatalf("sessions purged = %d, %v; want 2", n, err)
	}
	if n, err := s.PurgeWebhookReceipts(ctx, cutoff); err != nil || n != 1 {
		t.Fatalf("receipts purged = %d, %v; want 1", n, err)
	}
	if n, err := s.PurgeStaleThrottles(ctx, cutoff); err != nil || n != 1 {
		t.Fatalf("throttles purged = %d, %v; want 1", n, err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM login_throttle WHERE key = 'user:locked'"); n != 1 {
		t.Fatal("a still-locked throttle was purged")
	}
}

func TestRecordingRowExistsIgnoresDeleted(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "exists.db"))
	seedTenants(t, s)
	seedEndedCall(t, s, "c1", "2026-01-01T00:00:00.000Z")
	seedRecordingRow(t, s, "live", "c1", "complete", testTime, testTime)
	seedEndedCall(t, s, "c2", "2026-01-01T00:00:00.000Z")
	seedRecordingRow(t, s, "gone", "c2", "deleted", testTime, testTime)
	if ok, err := s.RecordingRowExists(ctx, "live"); err != nil || !ok {
		t.Fatalf("live = %v, %v", ok, err)
	}
	if ok, err := s.RecordingRowExists(ctx, "gone"); err != nil || ok {
		t.Fatalf("deleted row reported as live: %v, %v", ok, err)
	}
	if ok, err := s.RecordingRowExists(ctx, "unknown"); err != nil || ok {
		t.Fatalf("unknown = %v, %v", ok, err)
	}
}

func TestEffectiveRecordingRetentionClampsToAdminMax(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "clamp.db"))
	seedTenants(t, s)
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET recording_retention_days = 400 WHERE id = 'alice'`); err != nil {
		t.Fatal(err)
	}
	got, err := s.EffectiveRecordingRetentionDays(ctx, "alice", 365)
	if err != nil || got != 365 {
		t.Fatalf("clamped = %d, %v; want 365", got, err)
	}
	got, err = s.EffectiveRecordingRetentionDays(ctx, "alice", 500)
	if err != nil || got != 400 {
		t.Fatalf("unclamped = %d, %v; want 400", got, err)
	}
}
