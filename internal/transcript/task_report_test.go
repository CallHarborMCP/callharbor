package transcript

import (
	"context"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/outcome"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// assessmentEvents returns the stored assessment.reported events in order.
func assessmentEvents(h *harness) []storage.CallEvent {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	var out []storage.CallEvent
	for _, e := range h.store.events {
		if e.Kind == storage.AssessmentReportedKind {
			out = append(out, e)
		}
	}
	return out
}

// responseDone is the main response's response.done with the given status.
func responseDone(respID, status string) realtime.Event {
	return realtime.Event{Kind: realtime.EventResponseDone, RawType: "response.done", ResponseID: respID, ResponseStatus: status}
}

// A valid report is stored as its canonical validated payload, correlated to
// the function call id and attributed to the realtime protocol, once its own
// response completes.
func TestTaskReportRecordsCanonicalValidatedPayload(t *testing.T) {
	h := newHarness(t, realtime.RealtimeCapabilities)
	args := `{"outcome":"failed","reason":"callee_refused","criteria":[],"constraints":[]}`
	h.rec.Observe(realtime.Event{Kind: realtime.EventTaskReport, FunctionCallID: "call_1", ResponseID: "resp_1", Arguments: args})
	h.rec.Observe(responseDone("resp_1", "completed"))
	h.close(t)

	evs := assessmentEvents(h)
	if len(evs) != 1 {
		t.Fatalf("assessment events = %d, want 1 (kinds %v)", len(evs), h.store.eventKinds())
	}
	e := evs[0]
	if e.Provider != "realtime_ws" || e.CorrelationID != "call_1" || e.CallID != "call_1" || e.OwnerUserID != "alice" {
		t.Fatalf("event attribution = %+v", e)
	}
	if e.PayloadJSON != `{"outcome":"failed","reason":"callee_refused","criteria":[],"constraints":[],"evidence_quotes":[]}` {
		t.Fatalf("payload = %s, want the canonical validated report", e.PayloadJSON)
	}
}

// An invalid report stores only the invalid marker. Its raw arguments, which
// may carry quotes or transcript text, never reach any stored event.
func TestTaskReportInvalidStoresMarkerNeverRawArguments(t *testing.T) {
	const marker = "RAW-ARGUMENT-MARKER"
	h := newHarness(t, realtime.RealtimeCapabilities)
	// Unknown field makes it invalid; the marker must not survive into storage.
	bad := `{"outcome":"success","reason":"confirmed","criteria":[],"constraints":[],"quote":"` + marker + `"}`
	h.rec.Observe(realtime.Event{Kind: realtime.EventTaskReport, FunctionCallID: "call_2", ResponseID: "resp_2", Arguments: bad})
	h.rec.Observe(realtime.Event{Kind: realtime.EventTaskReport, FunctionCallID: "call_3", ResponseID: "resp_3", ReportInvalid: true})
	h.rec.Observe(responseDone("resp_2", "completed"))
	h.rec.Observe(responseDone("resp_3", "completed"))
	h.close(t)

	evs := assessmentEvents(h)
	if len(evs) != 2 {
		t.Fatalf("assessment events = %d, want 2", len(evs))
	}
	for _, e := range evs {
		if e.PayloadJSON != outcome.InvalidPayload {
			t.Fatalf("payload = %s, want the invalid marker", e.PayloadJSON)
		}
	}
	for _, e := range h.store.events {
		if strings.Contains(e.PayloadJSON, marker) || strings.Contains(e.ReasonCode, marker) || strings.Contains(e.CorrelationID, marker) {
			t.Fatalf("raw report content stored in %s: %+v", e.Kind, e)
		}
	}
}

// A report is stored only after its own response completes. Every other
// outcome discards it: a cancelled, incomplete or failed response, a report
// whose response never reports done, a report with no response id, and a
// response.done for a different response. None of these yields an assessment.
func TestTaskReportGatedOnItsOwnCompletedResponse(t *testing.T) {
	cases := []struct {
		name  string
		evs   []realtime.Event
		count int
	}{
		{"completed", []realtime.Event{report("resp_a", "call_a"), responseDone("resp_a", "completed")}, 1},
		{"cancelled", []realtime.Event{report("resp_a", "call_a"), responseDone("resp_a", "cancelled")}, 0},
		{"incomplete", []realtime.Event{report("resp_a", "call_a"), responseDone("resp_a", "incomplete")}, 0},
		{"failed", []realtime.Event{report("resp_a", "call_a"), responseDone("resp_a", "failed")}, 0},
		{"missing response.done", []realtime.Event{report("resp_a", "call_a")}, 0},
		{"other response completed", []realtime.Event{report("resp_a", "call_a"), responseDone("resp_b", "completed")}, 0},
		{"no response id", []realtime.Event{report("", "call_a"), responseDone("", "completed")}, 0},
		{"completed before the report", []realtime.Event{responseDone("resp_a", "completed"), report("resp_a", "call_a")}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, realtime.RealtimeCapabilities)
			for _, ev := range tc.evs {
				h.rec.Observe(ev)
			}
			h.close(t)
			if n := len(assessmentEvents(h)); n != tc.count {
				t.Fatalf("assessment events = %d, want %d (kinds %v)", n, tc.count, h.store.eventKinds())
			}
		})
	}
}

// Reports of one response are stored in arrival order when it completes, and a
// later response's report is held until its own response completes.
func TestTaskReportsConfirmedPerResponseInArrivalOrder(t *testing.T) {
	h := newHarness(t, realtime.RealtimeCapabilities)
	h.rec.Observe(report("resp_a", "call_1"))
	h.rec.Observe(report("resp_b", "call_2"))
	h.rec.Observe(report("resp_a", "call_3"))
	h.rec.Observe(responseDone("resp_a", "completed"))
	if err := h.rec.flush(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if n := len(assessmentEvents(h)); n != 2 {
		t.Fatalf("after resp_a completed: %d assessments, want resp_a's two", n)
	}
	h.rec.Observe(responseDone("resp_b", "cancelled"))
	h.close(t)

	evs := assessmentEvents(h)
	if len(evs) != 2 || evs[0].CorrelationID != "call_1" || evs[1].CorrelationID != "call_3" {
		t.Fatalf("assessments = %+v, want call_1 then call_3 only", evs)
	}
}

// Held reports are bounded: past MaxPendingReports the excess is dropped and
// the call is flagged events_dropped, never silently cut.
func TestTaskReportPendingBoundDropsExcess(t *testing.T) {
	h := newHarness(t, realtime.RealtimeCapabilities)
	for i := 0; i <= MaxPendingReports; i++ {
		h.rec.Observe(report("resp_flood", "call_flood"))
	}
	h.rec.Observe(responseDone("resp_flood", "completed"))
	h.close(t)

	if n := len(assessmentEvents(h)); n != MaxPendingReports {
		t.Fatalf("assessments = %d, want the %d held reports", n, MaxPendingReports)
	}
	if flags, _ := h.store.summary(t); !hasFlag(flags, FlagEventsDropped) {
		t.Fatalf("flags %v lack events_dropped", flags)
	}
}

// report is a task report of the given response and call id, with a valid
// canonical report body.
func report(respID, callID string) realtime.Event {
	return realtime.Event{Kind: realtime.EventTaskReport, FunctionCallID: callID, ResponseID: respID,
		Arguments: `{"outcome":"failed","reason":"callee_refused","criteria":[],"constraints":[]}`}
}
