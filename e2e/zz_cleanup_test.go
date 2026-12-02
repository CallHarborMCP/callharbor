//go:build e2e

package e2e

import (
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"testing"
)

// TestCleanup is design scenario 5. It runs as its own step after every other
// main test and before TestRecoveryPrepare, so it sees the whole main phase
// and no held call exists yet. It asserts:
//   - every call from every run user is terminal;
//   - every voice simulator connection is closed;
//   - the Telnyx simulator recorded no unexpected request;
//   - every dial has a matching REST hangup or a signed terminal webhook.
func TestCleanup(t *testing.T) {
	requirePhase(t, phaseMain)
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if len(runUsers) == 0 {
		t.Fatalf("cleanup saw no run users; the main phase must run before TestCleanup")
	}
	if n := len(allRunCalls(t)); n < 2 {
		t.Fatalf("cleanup saw %d run calls; the main tests must have placed calls first", n)
	}
	t.Run("calls_terminal", func(t *testing.T) { assertAllCallsTerminal(t) })
	t.Run("voice_connections_closed", func(t *testing.T) { assertVoiceConnectionsClosed(t, cfg) })
	t.Run("telnyx_clean", func(t *testing.T) { assertTelnyxUnexpectedEmpty(t, cfg) })
	t.Run("dials_resolved", func(t *testing.T) { assertDialsResolved(t, cfg) })
}

// assertAllCallsTerminal lists every call of every run user and waits, bounded,
// until each one is ended or failed.
func assertAllCallsTerminal(t *testing.T) {
	t.Helper()
	pollUntil(t, "all run calls to be terminal", callTimeout, func() bool {
		for _, c := range allRunCalls(t) {
			if c.Status != "ended" && c.Status != "failed" {
				return false
			}
		}
		return true
	})
	for _, c := range allRunCalls(t) {
		if c.Status != "ended" && c.Status != "failed" {
			t.Errorf("call %s status %q is not terminal", c.ID, c.Status)
		}
	}
}

// runCall is one call read from a run user's list.
type runCall struct {
	ID     string
	Status string
}

// allRunCalls reads every call of every run user through GET /api/v1/calls,
// following the cursor until it ends.
func allRunCalls(t *testing.T) []runCall {
	t.Helper()
	var out []runCall
	for _, u := range runUsers {
		cursor := ""
		for i := 0; i < 50; i++ {
			path := "/api/v1/calls?limit=100"
			if cursor != "" {
				path += "&cursor=" + cursor
			}
			status, body := u.Call(http.MethodGet, path, nil)
			expectStatus(t, "list calls", status, http.StatusOK, body)
			var page struct {
				Calls []struct {
					CallID          string `json:"call_id"`
					TechnicalStatus string `json:"technical_status"`
				} `json:"calls"`
				NextCursor string `json:"next_cursor"`
			}
			mustJSON(t, body, &page)
			for _, c := range page.Calls {
				out = append(out, runCall{ID: c.CallID, Status: c.TechnicalStatus})
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
	}
	return out
}

// assertVoiceConnectionsClosed checks every connection on both voice sims is
// closed. The sims accept no new connection in cleanup, so a retry is bounded.
func assertVoiceConnectionsClosed(t *testing.T, cfg Config) {
	t.Helper()
	for _, protocol := range journeyModes {
		v := NewVoiceControl(cfg.httpClient(), voiceBase(cfg, protocol), cfg.VoiceKey)
		pollUntil(t, protocol+" connections to close", callTimeout, func() bool {
			conns, err := v.Connections(context.Background())
			if err != nil {
				return false
			}
			for _, c := range conns {
				if c.Open {
					return false
				}
			}
			return true
		})
	}
}

// assertTelnyxUnexpectedEmpty fails when the Telnyx sim recorded any request it
// did not expect. It reads once; there is no poll, because the sim's record is
// complete by the time the calls are terminal.
func assertTelnyxUnexpectedEmpty(t *testing.T, cfg Config) {
	t.Helper()
	st, err := NewTelnyxControl(cfg).State(context.Background())
	if err != nil {
		t.Fatalf("telnyx state: %v", err)
	}
	assertTelnyxClean(t, st)
}

// assertDialsResolved checks each dial has a matching REST hangup or a signed
// terminal webhook. Signed terminals are observed through the call's terminal
// status, since the sut sent the webhook itself.
func assertDialsResolved(t *testing.T, cfg Config) {
	t.Helper()
	st, err := NewTelnyxControl(cfg).State(context.Background())
	if err != nil {
		t.Fatalf("telnyx state: %v", err)
	}
	terminal := map[string]bool{}
	for _, c := range allRunCalls(t) {
		terminal[c.ID] = c.Status == "ended" || c.Status == "failed"
	}
	for _, d := range st.Dials {
		if hasHangupFor(st, d.CallControlID) {
			continue
		}
		callID := clientStateCallID(d.Body)
		if callID == "" || !terminal[callID] {
			t.Errorf("dial %s has no REST hangup and no terminal call %q", d.CallControlID, callID)
		}
	}
}

// clientStateCallID decodes the call id a dial's client_state carries.
func clientStateCallID(body map[string]any) string {
	raw, _ := body["client_state"].(string)
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return ""
	}
	return string(b)
}
