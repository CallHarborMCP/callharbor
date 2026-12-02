package storage

import (
	"context"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

// TestDiagnosticsSnapshotCountsSeededRows seeds users, calls in several states
// and windows, and profiles with each connectivity result, then checks every
// aggregate against the rows it was built from.
func TestDiagnosticsSnapshotCountsSeededRows(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()

	// Users: alice and bob are active users from seedProfiles. Add an active
	// admin, an inactive admin and an inactive user.
	execSeed(t, s,
		`INSERT INTO users (id, username, role, password_hash, active, created_at, updated_at) VALUES
			('root', 'root', 'admin', 'hash', 1, '`+testTime+`', '`+testTime+`'),
			('gone-admin', 'gone-admin', 'admin', 'hash', 0, '`+testTime+`', '`+testTime+`'),
			('gone-user', 'gone-user', 'user', 'hash', 0, '`+testTime+`', '`+testTime+`')`,
	)

	// Calls. The window is the last 24 hours before now. Recent failures carry
	// reasons; older failures must not count in the window.
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-2 * time.Hour).Format(storageTime)
	older := now.Add(-48 * time.Hour).Format(storageTime)
	execSeed(t, s,
		// Active calls: queued, ringing, active count as active; ended and failed do not.
		`INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at) VALUES
			('c-queued', 'alice', 'alice-tel', 'alice-ai', 'k-q', '+14155550111', 'queued', 300, '`+recent+`', '`+recent+`'),
			('c-ringing', 'alice', 'alice-tel', 'alice-ai', 'k-r', '+14155550112', 'ringing', 300, '`+recent+`', '`+recent+`'),
			('c-active', 'bob', 'bob-tel', 'bob-ai', 'k-a', '+14155550113', 'active', 300, '`+recent+`', '`+recent+`')`,
		`INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at) VALUES
			('c-ended', 'alice', 'alice-tel', 'alice-ai', 'k-e', '+14155550114', 'ended', 300, '`+recent+`', '`+recent+`', '`+recent+`'),
			('c-fail-1', 'alice', 'alice-tel', 'alice-ai', 'k-f1', '+14155550115', 'failed', 300, '`+recent+`', '`+recent+`', '`+recent+`'),
			('c-fail-2', 'alice', 'alice-tel', 'alice-ai', 'k-f2', '+14155550116', 'failed', 300, '`+recent+`', '`+recent+`', '`+recent+`'),
			('c-fail-3', 'bob', 'bob-tel', 'bob-ai', 'k-f3', '+14155550117', 'failed', 300, '`+recent+`', '`+recent+`', '`+recent+`'),
			('c-old-fail', 'bob', 'bob-tel', 'bob-ai', 'k-of', '+14155550118', 'failed', 300, '`+older+`', '`+older+`', '`+older+`')`,
	)
	// Failure reasons on the failed calls. The old failure carries a reason
	// that must not appear in the 24-hour list.
	execSeed(t, s,
		`UPDATE calls SET outcome_reason_code = 'carrier_busy' WHERE id IN ('c-fail-1', 'c-fail-3')`,
		`UPDATE calls SET outcome_reason_code = 'no_answer' WHERE id = 'c-fail-2'`,
		`UPDATE calls SET outcome_reason_code = 'stale_reason' WHERE id = 'c-old-fail'`,
	)

	// Profile connectivity: telephony has one verified, one failed, and the
	// rest unknown. AI has one failed and one unknown.
	execSeed(t, s,
		`UPDATE telephony_profiles SET connectivity_status = 'verified' WHERE id = 'alice-tel'`,
		`UPDATE telephony_profiles SET connectivity_status = 'failed' WHERE id = 'bob-tel'`,
		`UPDATE ai_profiles SET connectivity_status = 'failed' WHERE id = 'alice-ai'`,
	)

	snap, err := s.DiagnosticsSnapshot(ctx, now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("DiagnosticsSnapshot: %v", err)
	}

	// Users: alice, bob, root, gone-admin, gone-user. Active: alice, bob, root.
	// Active admins: root only.
	if snap.Users != (DiagnosticsUsers{Total: 5, Active: 3, AdminsActive: 1}) {
		t.Fatalf("users = %+v, want total 5, active 3, admins_active 1", snap.Users)
	}

	wantStatus := map[string]int{"queued": 1, "initiating": 0, "ringing": 1, "active": 1, "ending": 0, "ended": 1, "failed": 4}
	if !reflect.DeepEqual(snap.CallsByStatus, wantStatus) {
		t.Fatalf("calls by status = %v, want %v", snap.CallsByStatus, wantStatus)
	}
	// Active: queued, ringing, active.
	if snap.CallsActive != 3 {
		t.Fatalf("calls active = %d, want 3", snap.CallsActive)
	}

	// The 24-hour window holds the seven recent calls and excludes the old
	// failure. Failed inside the window: three.
	if snap.RecentCalls.Total != 7 || snap.RecentCalls.Failed != 3 {
		t.Fatalf("recent = total %d failed %d, want 7 and 3", snap.RecentCalls.Total, snap.RecentCalls.Failed)
	}
	// carrier_busy twice, no_answer once. stale_reason is outside the window.
	wantReasons := []DiagnosticsReason{{Reason: "carrier_busy", Count: 2}, {Reason: "no_answer", Count: 1}}
	if !reflect.DeepEqual(snap.RecentCalls.FailureReasons, wantReasons) {
		t.Fatalf("failure reasons = %+v, want %+v", snap.RecentCalls.FailureReasons, wantReasons)
	}

	if snap.TelephonyProfiles != (DiagnosticsConnectivity{Verified: 1, Failed: 1, Unknown: 0}) {
		t.Fatalf("telephony profiles = %+v, want verified 1 failed 1 unknown 0", snap.TelephonyProfiles)
	}
	if snap.AIProfiles != (DiagnosticsConnectivity{Verified: 0, Failed: 1, Unknown: 1}) {
		t.Fatalf("ai profiles = %+v, want verified 0 failed 1 unknown 1", snap.AIProfiles)
	}
}

// TestDiagnosticsSnapshotEmptyDatabase: a fresh database still returns every
// status key with zero, and an empty reason list, never a nil map or list.
func TestDiagnosticsSnapshotEmptyDatabase(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

	snap, err := s.DiagnosticsSnapshot(context.Background(), now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("DiagnosticsSnapshot: %v", err)
	}
	if len(snap.CallsByStatus) != 7 {
		t.Fatalf("calls by status has %d keys, want all 7 states: %v", len(snap.CallsByStatus), snap.CallsByStatus)
	}
	if snap.RecentCalls.FailureReasons == nil || len(snap.RecentCalls.FailureReasons) != 0 {
		t.Fatalf("failure reasons = %#v, want an empty non-nil list", snap.RecentCalls.FailureReasons)
	}
}

// TestDiagnosticsFailureReasonsAreCappedAtTen: more than ten distinct reasons
// list only the ten most frequent.
func TestDiagnosticsFailureReasonsAreCappedAtTen(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-time.Hour).Format(storageTime)
	for i := 0; i < 12; i++ {
		// Reason i occurs i+1 times, so the first ten by count are reasons 11 down to 2.
		for n := 0; n <= i; n++ {
			execSeed(t, s, `INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, outcome_reason_code, max_duration_seconds, created_at, updated_at, ended_at)
				VALUES ('c-`+strconv.Itoa(i)+`-`+strconv.Itoa(n)+`', 'alice', 'alice-tel', 'alice-ai', 'k-`+strconv.Itoa(i)+`-`+strconv.Itoa(n)+`', '+14155550111', 'failed', 'reason_`+strconv.Itoa(i)+`', 300, '`+ts+`', '`+ts+`', '`+ts+`')`)
		}
	}
	snap, err := s.DiagnosticsSnapshot(context.Background(), now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("DiagnosticsSnapshot: %v", err)
	}
	if len(snap.RecentCalls.FailureReasons) != DiagnosticsReasonLimit {
		t.Fatalf("reasons = %d, want %d", len(snap.RecentCalls.FailureReasons), DiagnosticsReasonLimit)
	}
	if top := snap.RecentCalls.FailureReasons[0]; top.Reason != "reason_11" || top.Count != 12 {
		t.Fatalf("top reason = %+v, want reason_11 x12", top)
	}
}
