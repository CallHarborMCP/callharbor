//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// heldCallReason is the reason the startup recovery path writes for a call
// that was live when the process died: callworker.ReasonRestartReconciled.
const heldCallReason = "restart_reconciled"

// TestRecoveryPrepare runs as the detached prepare sut, after TestJourney in
// the main phase wrote the handoff. The prepare sut runs with E2E_PHASE=main,
// so the phase guard is the main phase. It places one realtime call through
// MCP, drives it to active with media and the voice connection open, and
// leaves it held. The handoff gains the held call id and control id. It then
// keeps the signed media stream read until the server drops it after the
// orchestrator's SIGKILL, and records stream_dropped_at in the handoff.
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

	// The orchestrator polls for this line, then SIGKILLs callharbor while this
	// process still holds the media stream open.
	fmt.Println(prepareReadyLine)
	dropped, dropErr := run.holdStreamUntilDropped()

	h.StreamDroppedAt = dropped.UTC().Format(time.RFC3339Nano)
	h.StreamDroppedKind = streamDropKind(dropErr)
	if err := WriteHandoff(cfg.StateDir, h); err != nil {
		t.Fatalf("write handoff after drop: %v", err)
	}
	fmt.Println(streamDroppedLine, h.StreamDroppedAt, h.StreamDroppedKind)
}

// streamDropKind names how the held stream ended, from the read error. A
// websocket close frame and a bare end of stream are the two ways a peer that
// goes away ends the stream. Any other error is "other", which recovery fails
// on, because it may be a protocol fault rather than a dropped connection.
func streamDropKind(err error) string {
	if err == nil {
		return ""
	}
	if websocket.CloseStatus(err) != -1 {
		return "close"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "eof"
	}
	return "other"
}

// prepareReadyLine and streamDroppedLine are the stdout sentinels the
// orchestrator reads from the detached prepare container's logs.
const (
	prepareReadyLine  = "E2E_PREPARE_READY"
	streamDroppedLine = "E2E_STREAM_DROPPED"
)

// holdStreamUntilDropped keeps the held call's media stream read until the
// server drops it. It returns the instant the read failed and that read error.
// A stream that is still open at the deadline fails the test, so the prepare
// phase exits nonzero.
func (r *journeyRun) holdStreamUntilDropped() (time.Time, error) {
	t := r.t
	t.Helper()
	if r.frames == nil {
		r.frames = startStreamReader(r.readCtx, r.stream)
	}
	deadline := time.Now().Add(callTimeout)
	for {
		_, timedOut, fail := nextFrame("held media stream", r.frames, deadline)
		if fail != nil {
			return time.Now(), fail
		}
		if timedOut {
			t.Fatalf("held media stream still open after %s; the server did not drop it", callTimeout)
		}
	}
}

// TestRecoveryAfterKill runs in phase recovery, after callharbor was killed
// while the prepare sut held the media stream, and then restarted. The handoff
// must show stream_dropped_at, which the prepare phase wrote once the server
// dropped the stream. The held call must end with the restart reason. The
// voice connection for the held call must be closed, and the Telnyx sim must
// have seen the hangup for its control id. The phase-main journey data must
// still be readable through MCP and REST.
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
	// The prepare phase records this only after the server dropped the held
	// media stream following SIGKILL. Without it the kill was not observed.
	if h.StreamDroppedAt == "" {
		t.Fatal("handoff has no stream_dropped_at; the held media stream was not seen to drop after the kill")
	}
	// The drop must follow the kill. Both instants are on the host clock: the
	// orchestrator stamps the kill, and the prepare sut stamps the drop.
	dropped, err := time.Parse(time.RFC3339Nano, h.StreamDroppedAt)
	if err != nil {
		t.Fatalf("handoff stream_dropped_at %q: %v", h.StreamDroppedAt, err)
	}
	killAt, err := ReadKillAt(cfg.StateDir)
	if err != nil {
		t.Fatalf("kill time: %v", err)
	}
	if killAt.After(dropped) {
		t.Fatalf("stream dropped at %s, before the kill at %s", dropped.Format(time.RFC3339Nano), killAt.Format(time.RFC3339Nano))
	}
	// A close frame or a bare EOF is a dropped connection. Anything else is
	// a read error the test cannot call a clean drop.
	if h.StreamDroppedKind != "close" && h.StreamDroppedKind != "eof" {
		t.Fatalf("held stream ended with %q, want a websocket close or EOF", h.StreamDroppedKind)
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

	// The voice connection for the held call was open at the kill, so it must
	// be closed now. The shared cleanup assertions cover every simulator and
	// every dial, including the held call's.
	t.Run("voice_connections_closed", func(t *testing.T) { assertVoiceConnectionsClosed(t, cfg) })
	t.Run("dials_resolved", func(t *testing.T) { assertDialsResolved(t, cfg) })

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
