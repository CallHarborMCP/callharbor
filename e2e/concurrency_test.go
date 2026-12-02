//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestConcurrencyIsolation is design scenario 4: three calls from two users
// run at once, each driven by its own goroutine, and no call may see another's
// audio, transcript or recording. Setup and every assertion run on the test
// goroutine; the goroutines only drive media and return errors.
//
// Calls placed here count against the per-user concurrency limit (default 3)
// and the hourly limit (default 30). User A uses 2 and user B uses 1 in this
// phase, and the other main tests use their own users.
func TestConcurrencyIsolation(t *testing.T) {
	requirePhase(t, phaseMain)
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ensureAdmin(t, cfg)
	admin := loginAdmin(t, cfg)
	signer, err := LoadSigner(cfg.WebhookKeyFile)
	if err != nil {
		t.Fatalf("webhook signer: %v", err)
	}

	userA, telA := telephonyUser(t, cfg, admin, "conc-a")
	aReal := setupAIProfile(t, userA, cfg, "realtime_ws", simEndpoint("realtime_ws"))
	aLive := setupAIProfile(t, userA, cfg, "live_ws", simEndpoint("live_ws"))
	userB, telB := telephonyUser(t, cfg, admin, "conc-b")
	bReal := setupAIProfile(t, userB, cfg, "realtime_ws", simEndpoint("realtime_ws"))

	sessA := errorsMCP(t, cfg, userA)
	sessB := errorsMCP(t, cfg, userB)

	calls := []*concurrentCall{
		{name: "A-realtime", protocol: "realtime_ws", tag: 0x41, objective: "conc-objective-A1", transcript: "Table for two, A1"},
		{name: "A-live", protocol: "live_ws", tag: 0x42, objective: "conc-objective-A2", transcript: "Table for two, A2"},
		{name: "B-realtime", protocol: "realtime_ws", tag: 0x43, objective: "conc-objective-B1", transcript: "Table for two, B1"},
	}
	// Each call places on the test goroutine with its own profile and objective.
	// make_call failures are fatal here, before any goroutine starts.
	setDefaultAIProfile(t, userA, aReal)
	calls[0].callID = makeConcurrentCall(t, sessA, telA, calls[0].objective)
	setDefaultAIProfile(t, userA, aLive)
	calls[1].callID = makeConcurrentCall(t, sessA, telA, calls[1].objective)
	setDefaultAIProfile(t, userB, bReal)
	calls[2].callID = makeConcurrentCall(t, sessB, telB, calls[2].objective)

	tel := NewTelnyxControl(cfg)
	errs := driveAll(context.Background(), cfg, signer, tel, calls)
	for i, c := range calls {
		if errs[i] != nil {
			t.Errorf("%s: %v", c.name, errs[i])
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	assertConcurrentCalls(t, cfg, sessA, sessB, userA, userB, calls)
}

// makeConcurrentCall places one call with a unique objective and returns its
// id. It mirrors makeCallTo but takes the objective, which tags the brief.
func makeConcurrentCall(t *testing.T, sess *mcp.ClientSession, profileID, objective string) string {
	t.Helper()
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "make_call",
		Arguments: map[string]any{
			"profile_id":       profileID,
			"to":               calleeNumber,
			"language":         "en-US",
			"objective":        objective,
			"context":          "Concurrency isolation check for " + objective + ".",
			"instructions":     "Confirm the reservation briefly.",
			"constraints":      []string{"Do not share payment details"},
			"success_criteria": []string{"A table for two is booked"},
			"record":           true,
			"idempotency_key":  "conc-" + objective,
		},
	})
	if err != nil {
		t.Fatalf("make_call %s: %v", objective, err)
	}
	if res.IsError {
		t.Fatalf("make_call %s returned an error result: %s", objective, toolText(res))
	}
	var out struct {
		CallID string `json:"call_id"`
	}
	mustJSON(t, toolJSON(t, res), &out)
	if out.CallID == "" {
		t.Fatalf("make_call %s returned no call_id", objective)
	}
	return out.CallID
}

// driveAll runs one goroutine per call and returns each call's error, in the
// same order as calls. It waits for all of them before it returns.
func driveAll(ctx context.Context, cfg Config, signer *Signer, tel *TelnyxControl, calls []*concurrentCall) []error {
	errs := make([]error, len(calls))
	var wg sync.WaitGroup
	for i, c := range calls {
		wg.Add(1)
		go func(i int, c *concurrentCall) {
			defer wg.Done()
			errs[i] = drive(ctx, cfg, signer, tel, c)
		}(i, c)
	}
	wg.Wait()
	return errs
}

// assertConcurrentCalls checks each call on the test goroutine. Every call must
// be terminal with its own transcript and recording. Its outbound agent bytes
// must appear only on its own Telnyx stream. User B must get not_found for each
// of user A's calls through MCP and REST.
func assertConcurrentCalls(t *testing.T, cfg Config, sessA, sessB *mcp.ClientSession, userA, userB *Session, calls []*concurrentCall) {
	t.Helper()
	for _, c := range calls {
		owner := sessA
		ownerUser := userA
		if c.name == "B-realtime" {
			owner, ownerUser = sessB, userB
		}
		waitTerminalCall(t, owner, c.callID)
		turns := transcriptByID(t, owner, c.callID)
		if !transcriptHas(turns, c.transcript) {
			t.Errorf("%s: transcript lacks its own words %q; turns=%d", c.name, c.transcript, len(turns))
		}
		assertRecordingFor(t, cfg, ownerUser, c.callID)
	}
	assertNoCrossStream(t, calls)
	assertNoCrossUser(t, cfg, sessB, userB, calls)
}

// assertNoCrossStream checks each call's agent bytes arrived on its own Telnyx
// stream and on no other. The stream bytes are ground truth: they are what
// Telnyx would have played to that call's caller.
func assertNoCrossStream(t *testing.T, calls []*concurrentCall) {
	t.Helper()
	for _, c := range calls {
		got := streamAudioFor(c.received)
		if !bytes.Contains(got, c.sent) {
			t.Errorf("%s: own agent bytes (%d) missing from own stream (%d bytes)", c.name, len(c.sent), len(got))
		}
		for _, other := range calls {
			if other == c {
				continue
			}
			if bytes.Contains(got, other.sent) {
				t.Errorf("%s: stream carries %s's agent bytes (cross-talk)", c.name, other.name)
			}
		}
	}
}

// waitTerminalCall polls get_call until the call is ended or failed.
func waitTerminalCall(t *testing.T, sess *mcp.ClientSession, callID string) {
	t.Helper()
	pollUntil(t, "call "+callID+" to be terminal", callTimeout, func() bool {
		s := getCallByID(t, sess, callID).TechnicalStatus
		return s == "ended" || s == "failed"
	})
}

// transcriptHas reports whether any turn carries the text.
func transcriptHas(turns []transcriptTurn, text string) bool {
	for _, tu := range turns {
		if tu.Text == text {
			return true
		}
	}
	return false
}

// assertRecordingFor checks the owner's recording metadata is complete.
func assertRecordingFor(t *testing.T, cfg Config, user *Session, callID string) {
	t.Helper()
	status, body := user.Call(http.MethodGet, "/api/v1/calls/"+callID+"/recording", nil)
	expectStatus(t, "recording metadata "+callID, status, http.StatusOK, body)
	assertRecordingMeta(t, body)
	_ = recordingAudio(t, cfg, user, callID)
}

// assertNoCrossUser checks that user B cannot see any of user A's calls. Each
// read must return not_found through MCP and REST, for transcript, recording
// and the call itself.
func assertNoCrossUser(t *testing.T, cfg Config, sessB *mcp.ClientSession, userB *Session, calls []*concurrentCall) {
	t.Helper()
	for _, c := range calls {
		if c.name == "B-realtime" {
			continue
		}
		res, err := sessB.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "get_call", Arguments: map[string]any{"call_id": c.callID}})
		if err != nil {
			t.Errorf("%s: MCP get_call by B: %v", c.name, err)
			continue
		}
		if !res.IsError || !containsNotFound(toolText(res)) {
			t.Errorf("%s: MCP get_call by B = %s, want not_found", c.name, truncate(toolText(res)))
		}
		for _, p := range []string{"", "/transcript", "/recording"} {
			status, body := userB.Call(http.MethodGet, "/api/v1/calls/"+c.callID+p, nil)
			if status != http.StatusNotFound {
				t.Errorf("%s: REST B GET /calls/{id}%s = %d %s, want 404", c.name, p, status, truncate(body))
			}
		}
	}
}

// containsNotFound reports whether an MCP error text carries the not_found code.
func containsNotFound(s string) bool {
	return bytes.Contains([]byte(s), []byte("not_found"))
}
