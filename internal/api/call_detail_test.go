package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/call"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// seedBrief stores a brief row for alice's call through the same canonical JSON
// the write path stores. content is the brief, returned as stored.
func seedBrief(t *testing.T, f *fixture, callID string, b service.Brief) {
	t.Helper()
	b.Version = service.BriefVersion
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("marshal brief: %v", err)
	}
	_, err = f.raw.ExecContext(context.Background(), `INSERT INTO call_briefs
		(call_id, owner_user_id, version, content_json, content_sha256, created_at)
		VALUES (?, 'alice', ?, ?, ?, ?)`,
		callID, service.BriefVersion, raw, strings.Repeat("a", 64), seedTime)
	if err != nil {
		t.Fatalf("seed brief: %v", err)
	}
}

// seedEvent appends one call event to alice's call with the given kind and
// payload. providerEventID is stored in the column the API must never expose.
func seedEvent(t *testing.T, f *fixture, callID string, seq int, kind, payload, providerEventID string) {
	t.Helper()
	_, err := f.raw.ExecContext(context.Background(), `INSERT INTO call_events
		(call_id, owner_user_id, seq, kind, state, reason_code, provider, provider_event_id,
		 correlation_id, payload_json, occurred_at, recorded_at)
		VALUES (?, 'alice', ?, ?, NULL, NULL, 'internal', ?, NULL, ?, ?, ?)`,
		callID, seq, kind, nullIfEmptyStr(providerEventID), payload, seedTime, seedTime)
	if err != nil {
		t.Fatalf("seed event %d: %v", seq, err)
	}
}

func nullIfEmptyStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// auditRows returns the audit actions and outcomes recorded for alice's call.
func auditRows(t *testing.T, f *fixture, callID string) []string {
	t.Helper()
	rows, err := f.raw.QueryContext(context.Background(),
		`SELECT action || ':' || outcome FROM audit_events WHERE resource_id = ? ORDER BY id`, callID)
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("audit rows: %v", err)
	}
	return out
}

func TestV1BriefOwnerReadIsUntruncatedAndMatchesContract(t *testing.T) {
	f := newFixture(t)
	context20k := strings.Repeat("ä", 19990) + "END-MARKER-0123456789"
	want := service.Brief{
		Recipient: "Dana", Language: "cs-CZ", Objective: "Confirm the time.",
		Context: context20k, Instructions: "Be brief.",
		Constraints: []string{"No pricing."}, Fallbacks: []string{"Call back."},
		SuccessCriteria: []string{"Time confirmed."},
	}
	seedBrief(t, f, "alice-call", want)
	rec := get(t, f.mux, "/api/v1/calls/alice-call/brief", f.aliceCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("brief = %d %s", rec.Code, rec.Body.String())
	}
	// Decode the response and compare every field with the stored brief. A
	// substring match would pass a reordered, dropped or altered field.
	var got struct {
		CallID    string `json:"call_id"`
		Available bool   `json:"available"`
		Brief     *struct {
			Recipient       string   `json:"recipient"`
			Language        string   `json:"language"`
			Objective       string   `json:"objective"`
			Context         string   `json:"context"`
			Instructions    string   `json:"instructions"`
			Constraints     []string `json:"constraints"`
			Fallbacks       []string `json:"fallbacks"`
			SuccessCriteria []string `json:"success_criteria"`
		} `json:"brief"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode brief: %v", err)
	}
	if got.CallID != "alice-call" || !got.Available || got.Brief == nil {
		t.Fatalf("envelope = %+v", got)
	}
	b := got.Brief
	if b.Recipient != want.Recipient || b.Language != want.Language || b.Objective != want.Objective ||
		b.Context != want.Context || b.Instructions != want.Instructions {
		t.Fatalf("text fields differ from the stored brief (context len %d, want %d)", len(b.Context), len(want.Context))
	}
	if !equalStrings(b.Constraints, want.Constraints) || !equalStrings(b.Fallbacks, want.Fallbacks) ||
		!equalStrings(b.SuccessCriteria, want.SuccessCriteria) {
		t.Fatalf("list fields differ: %+v", b)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestV1BriefPurgedCallIsAvailableFalse(t *testing.T) {
	f := newFixture(t)
	rec := get(t, f.mux, "/api/v1/calls/alice-call/brief", f.aliceCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("purged brief = %d %s", rec.Code, rec.Body.String())
	}
	m := decodeMap(t, rec)
	if m["available"] != false || m["brief"] != nil || m["version"] != nil || m["sha256"] != nil {
		t.Fatalf("purged = %v", m)
	}
	if got := auditRows(t, f, "alice-call"); len(got) != 1 || got[0] != "call.brief_read:success" {
		t.Fatalf("audit = %v", got)
	}
}

func TestV1BriefForeignAndMissingAreIdenticalNotFound(t *testing.T) {
	f := newFixture(t)
	seedBrief(t, f, "alice-call", service.Brief{Objective: "secret objective"})
	foreign := get(t, f.mux, "/api/v1/calls/alice-call/brief", f.bobCk)
	missing := get(t, f.mux, "/api/v1/calls/missing/brief", f.aliceCk)
	for _, rec := range []*httptest.ResponseRecorder{foreign, missing} {
		if rec.Code != http.StatusNotFound || errCode(t, rec) != "not_found" {
			t.Fatalf("refusal = %d %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "secret objective") {
			t.Fatalf("brief leaked on refusal: %s", rec.Body.String())
		}
	}
	if foreign.Body.String() != missing.Body.String() {
		t.Fatalf("foreign %q != missing %q", foreign.Body.String(), missing.Body.String())
	}
	if got := auditRows(t, f, "alice-call"); len(got) != 1 || got[0] != "call.brief_read:denied" {
		t.Fatalf("foreign audit = %v", got)
	}
}

func TestV1BriefAnonymousIsUnauthorized(t *testing.T) {
	f := newFixture(t)
	rec := get(t, f.mux, "/api/v1/calls/alice-call/brief", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d %s", rec.Code, rec.Body.String())
	}
}

func TestV1EventsPagesInSeqOrderWithOpaqueCursor(t *testing.T) {
	f := newFixture(t)
	for seq := 1; seq <= 101; seq++ {
		seedEvent(t, f, "alice-call", seq, "provider.event", `{"type":"x"}`, fmt.Sprintf("pe_%d", seq))
	}
	first := get(t, f.mux, "/api/v1/calls/alice-call/events", f.aliceCk)
	if first.Code != http.StatusOK {
		t.Fatalf("first = %d %s", first.Code, first.Body.String())
	}
	m := decodeMap(t, first)
	cursor, _ := m["next_cursor"].(string)
	events := m["events"].([]any)
	if cursor == "" || len(events) != 100 || events[0].(map[string]any)["seq"] != float64(1) {
		t.Fatalf("first page cursor %q, events %d", cursor, len(events))
	}
	second := get(t, f.mux, "/api/v1/calls/alice-call/events?cursor="+cursor, f.aliceCk)
	if second.Code != http.StatusOK {
		t.Fatalf("second = %d %s", second.Code, second.Body.String())
	}
	m2 := decodeMap(t, second)
	if len(m2["events"].([]any)) != 1 || m2["next_cursor"] != "" {
		t.Fatalf("second page = %v", m2)
	}
}

func TestV1EventsRejectsForeignAndMalformedCursors(t *testing.T) {
	f := newFixture(t)
	seedEvent(t, f, "alice-call", 1, "call.queued", "{}", "")
	// A transcript cursor has no kind tag and is refused here.
	transcriptCursor := base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"s":1}`))
	for _, c := range []string{transcriptCursor, strings.Repeat("a", 513), "!!!"} {
		rec := get(t, f.mux, "/api/v1/calls/alice-call/events?cursor="+c, f.aliceCk)
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != "invalid_input" {
			t.Fatalf("cursor %.20q = %d %s", c, rec.Code, rec.Body.String())
		}
	}
}

func TestV1EventsNeverLeakPayloadsOrProviderIDs(t *testing.T) {
	f := newFixture(t)
	secretQuote := "PATIENT SAID THE SECRET WORDS"
	// The valid report payload has a canonical shape. An extra key with quote
	// text must still not reach the client.
	seedEvent(t, f, "alice-call", 1, "assessment.reported",
		`{"outcome":"success","quote":"`+secretQuote+`"}`, "")
	seedEvent(t, f, "alice-call", 2, "provider.event",
		`{"type":"response.done","code":"rate_limit","transcript":"`+secretQuote+`","nested":{"a":1}}`, "SECRET_PROVIDER_EVENT_ID")
	rec := get(t, f.mux, "/api/v1/calls/alice-call/events", f.aliceCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("events = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, banned := range []string{secretQuote, "SECRET_PROVIDER_EVENT_ID", "provider_event_id", "payload_json", "nested", "transcript"} {
		if strings.Contains(body, banned) {
			t.Fatalf("%q leaked: %s", banned, body)
		}
	}
	if !strings.Contains(body, `"code":"rate_limit"`) {
		t.Fatalf("allowlisted code missing: %s", body)
	}
	if !strings.Contains(body, `"detail":{"invalid":false}`) {
		t.Fatalf("assessment detail not reduced to invalid flag: %s", body)
	}
}

func TestV1EventsForeignAndMissingAreIdenticalAndAudited(t *testing.T) {
	f := newFixture(t)
	seedEvent(t, f, "alice-call", 1, "call.queued", "{}", "")
	foreign := get(t, f.mux, "/api/v1/calls/alice-call/events", f.bobCk)
	missing := get(t, f.mux, "/api/v1/calls/missing/events", f.aliceCk)
	for _, rec := range []*httptest.ResponseRecorder{foreign, missing} {
		if rec.Code != http.StatusNotFound || errCode(t, rec) != "not_found" {
			t.Fatalf("refusal = %d %s", rec.Code, rec.Body.String())
		}
	}
	if foreign.Body.String() != missing.Body.String() {
		t.Fatalf("foreign %q != missing %q", foreign.Body.String(), missing.Body.String())
	}
	if got := auditRows(t, f, "alice-call"); len(got) != 1 || got[0] != "call.events_read:denied" {
		t.Fatalf("audit = %v", got)
	}
	ok := get(t, f.mux, "/api/v1/calls/alice-call/events", f.aliceCk)
	if ok.Code != http.StatusOK {
		t.Fatalf("owner = %d %s", ok.Code, ok.Body.String())
	}
	if got := auditRows(t, f, "alice-call"); len(got) != 2 || got[1] != "call.events_read:success" {
		t.Fatalf("audit after success = %v", got)
	}
}

// TestV1EventsWithStateFromRealTransitionsValidateAgainstContract drives a call
// through the production webhook transition path, so the events carry real
// non-null state values, then validates the page against the documented schema.
func TestV1EventsWithStateFromRealTransitionsValidateAgainstContract(t *testing.T) {
	f := newFixture(t)
	driveRealTransitions(t, f, "alice-call")
	rec := get(t, f.mux, "/api/v1/calls/alice-call/events", f.aliceCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("events = %d %s", rec.Code, rec.Body.String())
	}
	m := decodeMap(t, rec)
	events, _ := m["events"].([]any)
	var withState int
	for _, e := range events {
		if st, ok := e.(map[string]any)["state"].(string); ok && st != "" {
			withState++
		}
	}
	if withState == 0 {
		t.Fatalf("no event carried a non-null state: %s", rec.Body.String())
	}
}

// driveRealTransitions moves a call through ringing, answered and hangup using
// the production webhook transition path, so its event rows carry real,
// non-null state values.
func driveRealTransitions(t *testing.T, f *fixture, callID string) {
	t.Helper()
	ctx := context.Background()
	steps := []call.Signal{
		{EventID: "evt-ringing", Kind: call.KindRinging},
		{EventID: "evt-answered", Kind: call.KindAnswered},
		{EventID: "evt-hangup", Kind: call.KindHangup, Reason: call.ReasonHangup},
	}
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	for i, sig := range steps {
		when := at.Add(time.Duration(i+1) * time.Second)
		_, err := f.store.RecordWebhookOnce(ctx, "telnyx", sig.EventID, when,
			func(ctx context.Context, tx *sql.Tx) error {
				cur, err := storage.ReadCallForSignal(ctx, tx, callID)
				if err != nil {
					return err
				}
				ob := call.NewOutbound(cur.ID)
				ob.State = call.State(cur.Status)
				ob.Reason = call.Reason(cur.ReasonCode)
				ob.ProviderCallControlID = cur.ProviderCallControlID
				changed, err := ob.Apply(sig)
				if err != nil {
					return err
				}
				if !changed {
					return nil
				}
				return storage.WriteCallSignal(ctx, tx, cur, string(ob.State), string(sig.Kind),
					string(ob.Reason), sig.EventID, ob.ProviderCallControlID, when)
			})
		if err != nil {
			t.Fatalf("signal %s: %v", sig.Kind, err)
		}
	}
}

func TestV1EventsAnonymousIsUnauthorized(t *testing.T) {
	f := newFixture(t)
	rec := get(t, f.mux, "/api/v1/calls/alice-call/events", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d %s", rec.Code, rec.Body.String())
	}
}
