package api

import (
	"net/http"
	"strings"
	"testing"
)

// seedSearchRows adds terminal calls with recipients, an answer, an outcome and
// a provider cost to the shared fixture through the raw handle. The fixture's
// alice-call and alice-call-2 stay queued and are not touched.
func seedSearchRows(t *testing.T, f *fixture) {
	t.Helper()
	stmts := []string{
		`INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, outcome, outcome_reason_codes, outcome_evidence, outcome_source, outcome_assessed_at, max_duration_seconds, created_at, updated_at, ended_at)
		 VALUES ('alice-done', 'alice', 'alice-tel', 'alice-ai', 'k-done', '+14155550199', 'ended', 'success', '[]', '[]', 'technical', '2026-11-23T10:00:00.000Z', 300, '2026-11-23T10:00:00.000Z', '2026-11-23T10:02:00.000Z', '2026-11-23T10:02:00.000Z')`,
		`INSERT INTO call_briefs (call_id, owner_user_id, version, content_json, content_sha256, created_at)
		 VALUES ('alice-done', 'alice', 1, '{"version":1,"objective":"o","recipient":"Dr. Lopez"}', '` + strings.Repeat("0", 64) + `', '2026-11-23T10:00:00.000Z')`,
		`INSERT INTO call_events (call_id, owner_user_id, seq, kind, occurred_at, recorded_at, payload_json)
		 VALUES ('alice-done', 'alice', 2, 'answered', '2026-11-23T10:00:30.000Z', '2026-11-23T10:00:30.000Z', '{}')`,
		`UPDATE calls SET provider_cost_status = 'success', provider_cost_amount_micros = 10600, provider_cost_currency = 'USD', provider_cost_event_id = 'pc-api' WHERE id = 'alice-done'`,
		// Bob's terminal call, with a recipient alice must never find. Bob has no
		// AI profile in the shared fixture, so one is added for the foreign key.
		`INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, created_at, updated_at)
		 VALUES ('bob-ai', 'bob', 'live', 'live_ws', 'wss://ai.example.test/live', 'model-x', 'alloy', '2026-11-23T10:00:00.000Z', '2026-11-23T10:00:00.000Z')`,
		`INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at)
		 VALUES ('bob-done', 'bob', 'bob-tel', 'bob-ai', 'k-bob-done', '+14155550200', 'failed', 300, '2026-11-23T10:00:00.000Z', '2026-11-23T10:00:00.000Z', '2026-11-23T10:00:00.000Z')`,
		`INSERT INTO call_briefs (call_id, owner_user_id, version, content_json, content_sha256, created_at)
		 VALUES ('bob-done', 'bob', 1, '{"version":1,"objective":"o","recipient":"Zed Private"}', '` + strings.Repeat("0", 64) + `', '2026-11-23T10:00:00.000Z')`,
	}
	for _, s := range stmts {
		if _, err := f.raw.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("seed: %v\n%s", err, s)
		}
	}
}

func TestV1CallsSearchByRecipientAndOutcome(t *testing.T) {
	f := newFixture(t)
	seedSearchRows(t, f)

	rec := get(t, f.mux, "/api/v1/calls?q=LOPEZ", f.aliceCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("q search = %d %s", rec.Code, rec.Body.String())
	}
	calls := decodeMap(t, rec)["calls"].([]any)
	if len(calls) != 1 || calls[0].(map[string]any)["call_id"] != "alice-done" {
		t.Fatalf("q=LOPEZ matched %v, want only alice-done", calls)
	}
	rec = get(t, f.mux, "/api/v1/calls?q=zed", f.aliceCk)
	if rec.Code != http.StatusOK || len(decodeMap(t, rec)["calls"].([]any)) != 0 {
		t.Fatalf("alice found bob's recipient: %s", rec.Body.String())
	}

	rec = get(t, f.mux, "/api/v1/calls?outcome=success", f.aliceCk)
	if rec.Code != http.StatusOK || len(decodeMap(t, rec)["calls"].([]any)) != 1 {
		t.Fatalf("outcome=success = %d %s", rec.Code, rec.Body.String())
	}
	rec = get(t, f.mux, "/api/v1/calls?outcome=pending", f.aliceCk)
	if rec.Code != http.StatusOK || len(decodeMap(t, rec)["calls"].([]any)) != 2 {
		t.Fatalf("outcome=pending should match the two queued calls: %s", rec.Body.String())
	}
	for _, bad := range []string{"/api/v1/calls?outcome=maybe", "/api/v1/calls?q=" + strings.Repeat("a", 101)} {
		rec = get(t, f.mux, bad, f.aliceCk)
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != "invalid_input" {
			t.Fatalf("%s = %d %s, want invalid_input", bad, rec.Code, rec.Body.String())
		}
	}
}

func TestV1CallViewAddsRecipientAnsweredAtAndDuration(t *testing.T) {
	f := newFixture(t)
	seedSearchRows(t, f)

	m := decodeMap(t, get(t, f.mux, "/api/v1/calls/alice-done", f.aliceCk))
	if m["recipient"] != "Dr. Lopez" {
		t.Fatalf("recipient = %v", m["recipient"])
	}
	if m["answered_at"] != "2026-11-23T10:00:30.000Z" {
		t.Fatalf("answered_at = %v", m["answered_at"])
	}
	// Answered at :30, ended at 10:02:00, so 90 seconds of connected time.
	if m["duration_seconds"] != float64(90) {
		t.Fatalf("duration_seconds = %v, want 90", m["duration_seconds"])
	}

	unanswered := decodeMap(t, get(t, f.mux, "/api/v1/calls/alice-call", f.aliceCk))
	if unanswered["answered_at"] != nil || unanswered["duration_seconds"] != nil || unanswered["recipient"] != nil {
		t.Fatalf("unanswered queued call must have null answered_at, duration and (no brief) recipient: %v", unanswered)
	}
}

func TestV1CallStatsOwnerScopedAndShaped(t *testing.T) {
	f := newFixture(t)
	seedSearchRows(t, f)

	rec := get(t, f.mux, "/api/v1/call-stats", f.aliceCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats = %d %s", rec.Code, rec.Body.String())
	}
	m := decodeMap(t, rec)
	// Alice has alice-call, alice-call-2 (queued) and alice-done. Bob's call is
	// never counted.
	if m["total_calls"] != float64(3) || m["days"] != nil || m["since"] != nil {
		t.Fatalf("all-time stats = %v", m)
	}
	if m["connected_calls"] != float64(1) {
		t.Fatalf("connected_calls = %v, want 1", m["connected_calls"])
	}
	outcomes := m["task_outcome"].(map[string]any)
	if outcomes["success"] != float64(1) || outcomes["pending"] != float64(2) || outcomes["failed"] != float64(0) {
		t.Fatalf("task_outcome = %v", outcomes)
	}
	cost := m["cost"].(map[string]any)
	confirmed := cost["confirmed"].([]any)
	if len(confirmed) != 1 || confirmed[0].(map[string]any)["amount"] != "0.0106" {
		t.Fatalf("confirmed = %v", confirmed)
	}
	if cost["unavailable_calls"] != float64(2) {
		t.Fatalf("unavailable_calls = %v, want 2", cost["unavailable_calls"])
	}

	bob := decodeMap(t, get(t, f.mux, "/api/v1/call-stats", f.bobCk))
	if bob["total_calls"] != float64(1) {
		t.Fatalf("bob total_calls = %v, want 1 (alice's calls excluded)", bob["total_calls"])
	}
}

func TestV1CallStatsRejectsBadDays(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{
		"/api/v1/call-stats?days=0",
		"/api/v1/call-stats?days=-3",
		"/api/v1/call-stats?days=3651",
		"/api/v1/call-stats?days=abc",
		"/api/v1/call-stats?days=",
		"/api/v1/call-stats?days=+5",
		"/api/v1/call-stats?days=%2B5",
		"/api/v1/call-stats?days=5.0",
		"/api/v1/call-stats?days=%205",
	} {
		rec := get(t, f.mux, path, f.aliceCk)
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != "invalid_input" {
			t.Fatalf("%s = %d %s, want invalid_input", path, rec.Code, rec.Body.String())
		}
	}
	if rec := get(t, f.mux, "/api/v1/call-stats?days=30", f.aliceCk); rec.Code != http.StatusOK {
		t.Fatalf("days=30 = %d %s", rec.Code, rec.Body.String())
	}
}

func TestV1CallStatsRequiresSession(t *testing.T) {
	f := newFixture(t)
	rec := get(t, f.mux, "/api/v1/call-stats", nil)
	if rec.Code != http.StatusUnauthorized || errCode(t, rec) != "unauthenticated" {
		t.Fatalf("no session = %d %s", rec.Code, rec.Body.String())
	}
}
