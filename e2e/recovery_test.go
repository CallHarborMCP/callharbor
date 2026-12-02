//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// heldCallReason is the reason the startup recovery path writes for a call
// that was live when the process died: callworker.ReasonRestartReconciled.
const heldCallReason = "restart_reconciled"

// TestRecoveryPrepare runs in phase main, after TestJourney wrote the handoff.
// It places one realtime call through MCP, drives it to active with media and
// the voice connection open, and leaves it held. The handoff gains the held
// call id and control id, which phase recovery checks after the restart.
func TestRecoveryPrepare(t *testing.T) {
	requirePhase(t, phaseMain)
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	h, err := ReadHandoff(cfg.StateDir)
	if err != nil {
		t.Fatalf("handoff: %v", err)
	}
	user := loginUser(t, cfg, h.UserName)
	clientID := registerClient(t, cfg, cfg.BaseURL+callbackPath)
	token := oauthGrant(t, cfg, user, clientID, cfg.BaseURL+callbackPath)
	mcp := mcpSession(t, cfg, token)

	signer, err := LoadSigner(cfg.WebhookKeyFile)
	if err != nil {
		t.Fatalf("webhook signer: %v", err)
	}
	// The realtime profile from TestJourney is the owner's default only if it
	// was made default last. Set it explicitly so the held call uses realtime.
	setDefaultAIProfile(t, user, h.RealtimeAI)

	run := newJourneyRun(t, cfg, "realtime_ws", signer)
	run.callID = makeCall(t, mcp, h.TelephonyID, "held-realtime")
	run.dialAndAnswer()
	run.pacedCallerAudio(25, loudPayload())
	conn := run.waitOurConn("held voice connection", func(c VoiceConn) bool { return c.Open })
	run.awaitCallerAudioAtSim(conn.Index)

	waitStatus(t, mcp, run.callID, "active")

	h.HeldCallID = run.callID
	h.HeldControlID = run.controlID
	h.ClientID = clientID
	if err := WriteHandoff(cfg.StateDir, h); err != nil {
		t.Fatalf("write handoff: %v", err)
	}
}

// TestRecoveryAfterKill runs in phase recovery, after callharbor was killed
// and restarted. The held call must end with the restart reason. The sim must
// have seen the hangup for its control id, and the phase-main journey data
// must still be readable through MCP and REST.
func TestRecoveryAfterKill(t *testing.T) {
	requirePhase(t, phaseRecovery)
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	h, err := ReadHandoff(cfg.StateDir)
	if err != nil {
		t.Fatalf("handoff: %v", err)
	}
	if h.HeldCallID == "" || h.HeldControlID == "" {
		t.Fatal("handoff has no held call; TestRecoveryPrepare did not run in phase main")
	}
	// callharbor was restarted by the orchestrator. Wait, bounded, until it
	// answers /readyz through the proxy before any request that depends on it.
	waitReady(t, cfg)
	user := loginUser(t, cfg, h.UserName)
	// A fresh OAuth grant for the same client proves the grant still works.
	token := oauthGrant(t, cfg, user, h.ClientID, cfg.BaseURL+callbackPath)
	mcp := mcpSession(t, cfg, token)

	// Startup recovery moves the held call to ending and sends the REST hangup
	// once. The provider's call.hangup then completes it. Telnyx sends that
	// webhook when it tears the leg down, so the sut sends the same signed
	// event here. Without it the call would wait for the reconcile sweep.
	signer, err := LoadSigner(cfg.WebhookKeyFile)
	if err != nil {
		t.Fatalf("webhook signer: %v", err)
	}
	hc := cfg.httpClient()
	pollUntil(t, "held call to reach ending after restart", callTimeout, func() bool {
		return getCallByID(t, mcp, h.HeldCallID).TechnicalStatus == "ending"
	})
	if err := signer.Webhook(context.Background(), hc, cfg.BaseURL, h.HeldCallID,
		"call.hangup", "evt-hup-"+h.HeldCallID, h.HeldControlID); err != nil {
		t.Fatalf("call.hangup after restart: %v", err)
	}

	pollUntil(t, "held call ended after restart", callTimeout, func() bool {
		return getCallByID(t, mcp, h.HeldCallID).TechnicalStatus == "ended"
	})
	v := getCallByID(t, mcp, h.HeldCallID)
	if v.Details.OutcomeReasonCode != heldCallReason {
		t.Fatalf("held call reason = %q, want %q", v.Details.OutcomeReasonCode, heldCallReason)
	}

	// The sim must have seen a hangup for the held control id, after restart.
	tel := NewTelnyxControl(cfg)
	st, err := tel.State(context.Background())
	if err != nil {
		t.Fatalf("telnyx state: %v", err)
	}
	if !hasHangupFor(st, h.HeldControlID) {
		t.Fatalf("telnyx sim recorded no hangup for control id %s", h.HeldControlID)
	}
	assertTelnyxClean(t, st)

	// The phase-main journey calls, their transcripts and recordings still
	// work after the restart.
	for protocol, callID := range h.CallIDs {
		if got := getCallByID(t, mcp, callID).TechnicalStatus; got != "ended" {
			t.Fatalf("journey call %s (%s) status = %q after restart", callID, protocol, got)
		}
		if turns := transcriptByID(t, mcp, callID); !hasTwoParties(turns) {
			t.Fatalf("journey call %s (%s) transcript lacks two parties after restart", callID, protocol)
		}
		status, body := user.Call(http.MethodGet, "/api/v1/calls/"+callID+"/recording", nil)
		expectStatus(t, "recording after restart "+protocol, status, http.StatusOK, body)
		assertRecordingMeta(t, body)
	}
}

// waitReady polls GET /readyz through the proxy until it returns 200. It is a
// bounded poll, not a sleep, and it never fails inside the poll.
func waitReady(t *testing.T, cfg Config) {
	t.Helper()
	hc := cfg.httpClient()
	pollUntil(t, "callharbor /readyz through the proxy", callTimeout, func() bool {
		resp, err := hc.Get(cfg.BaseURL + "/readyz")
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode == http.StatusOK
	})
}

// waitStatus polls get_call until technical_status equals want. On timeout it
// reports the last status it read, so a stuck call is diagnosable.
func waitStatus(t *testing.T, sess *mcp.ClientSession, callID, want string) {
	t.Helper()
	deadline := time.Now().Add(callTimeout)
	last := ""
	for {
		last = getCallByID(t, sess, callID).TechnicalStatus
		if last == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("call %s status = %q after %s, want %q", callID, last, callTimeout, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// getCallByID reads a call through MCP get_call for any call id.
func getCallByID(t *testing.T, sess *mcp.ClientSession, callID string) callView {
	t.Helper()
	var v callView
	mustJSON(t, callTool(t, sess, "get_call", map[string]any{"call_id": callID}), &v)
	return v
}

// transcriptByID reads every transcript page for any call id through MCP.
func transcriptByID(t *testing.T, sess *mcp.ClientSession, callID string) []transcriptTurn {
	t.Helper()
	var out []transcriptTurn
	cursor := ""
	for i := 0; i < 50; i++ {
		args := map[string]any{"call_id": callID}
		if cursor != "" {
			args["cursor"] = cursor
		}
		var p transcriptPage
		mustJSON(t, callTool(t, sess, "get_transcript", args), &p)
		out = append(out, p.Turns...)
		if p.NextCursor == "" {
			return out
		}
		cursor = p.NextCursor
	}
	t.Fatal("transcript did not end within 50 pages")
	return nil
}

// hasHangupFor reports whether the Telnyx sim recorded a hangup for the id.
func hasHangupFor(st TelnyxState, controlID string) bool {
	for _, hu := range st.Hangups {
		if hu.CallControlID == controlID {
			return true
		}
	}
	return false
}
