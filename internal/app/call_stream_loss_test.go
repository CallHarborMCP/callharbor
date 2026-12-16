package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
)

// streamLossGrace is the grace the stream-loss tests run with. The production
// value is three seconds; tests shorten it so the grace check runs promptly.
const streamLossGrace = 150 * time.Millisecond

// streamLossCapSeconds keeps the duration cap from firing during these tests.
const streamLossCapSeconds = 60

// startStreamLossApp starts the app with the stream-loss grace shortened, and
// returns it with a live call whose media stream is open and whose AI session
// is live. The caller owns the returned stream.
func startStreamLossApp(t *testing.T, ctl string, protocol realtime.Protocol, key string) (*callTestEnv, *fakeTelnyx, *fakeAI, string, http.Header, *telnyxfake.Stream) {
	t.Helper()
	tel := newFakeTelnyx(t, ctl)
	ai := newFakeAI(t, protocol)
	env := startCallAppFull(t, tel, nil, nil, quietLogger(), 0, 0, realtime.EndpointPolicy{AllowPrivate: true}, streamLossGrace)
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, protocol, ai.endpoint())
	callID := createCallWithCap(t, env, h, tpID, key, streamLossCapSeconds)
	tel.waitDials(t, 1)
	env.signedWebhook(callID, "call.initiated", key+"-ini", ctl)
	env.signedWebhook(callID, "call.answered", key+"-ans", ctl)
	mediaConn, err := env.signedMediaDial(env.dialedStreamURL())
	if err != nil {
		t.Fatalf("media dial: %v", err)
	}
	sendStart(t, mediaConn, ctl)
	sendMedia(t, mediaConn, "AAAAAAAAAAA=")
	// Caller audio is forwarded only after the session is attached, so the
	// audio event proves the session is live before the stream fails.
	if got := waitEvents(t, ai, 2); got[1] != aiEventAudio {
		t.Fatalf("second provider event = %q, want caller audio", got[1])
	}
	return env, tel, ai, callID, h, mediaConn
}

// streamingEvent sends one signed streaming.stopped or streaming.failed webhook.
// reason is the failure_reason, and may be empty.
func (e *callTestEnv) streamingEvent(callID, eventType, eventID, controlID, reason string) {
	e.t.Helper()
	clientState := base64.StdEncoding.EncodeToString([]byte(callID))
	payload := map[string]any{"call_control_id": controlID, "client_state": clientState}
	if reason != "" {
		payload["failure_reason"] = reason
	}
	body, err := json.Marshal(map[string]any{"data": map[string]any{
		"record_type": "event", "id": eventID, "event_type": eventType,
		"occurred_at": "2026-11-25T10:00:00Z", "payload": payload,
	}})
	if err != nil {
		e.t.Fatal(err)
	}
	h := telnyx.Sign(e.privKey, time.Now(), body)
	h.Set("Content-Type", "application/json")
	status, _, resp := send(e.t, e.client, http.MethodPost, e.base+"/telnyx/calls/"+callID+"/webhook", body, h)
	if status != http.StatusOK {
		e.t.Fatalf("webhook %s = %d %s", eventType, status, resp)
	}
}

// waitCallStatus waits until the call reaches want. It fails after five seconds.
func waitCallStatus(t *testing.T, env *callTestEnv, h http.Header, callID, want string) {
	t.Helper()
	waitTechnicalStatus(t, env, h, callID, want)
}

// assertNoFurtherHangup confirms that no hangup is sent during d beyond the
// ones already seen. It runs after the grace has passed, so a second end
// triggered by the stream loss would show up here.
func assertNoFurtherHangup(t *testing.T, tel *fakeTelnyx, d time.Duration) {
	t.Helper()
	before := len(tel.hangupsSeen())
	time.Sleep(d)
	if got := tel.hangupsSeen(); len(got) != before {
		t.Fatalf("hangups = %v, want %d (no further hangup)", got, before)
	}
}

// TestStreamDropEndsLiveCallAfterGrace covers abrupt disconnect (#201). The
// stream drops with no Telnyx event. The leg is still live, so after the grace
// CallHarbor ends it with one hangup and media_failed.
func TestStreamDropEndsLiveCallAfterGrace(t *testing.T) {
	const ctl = "v3:ctl-sdrop"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "sdrop-1")
	// The stream drops with no Telnyx event, as on a network loss. The leg is
	// still live, so the grace check must end it.
	_ = mediaConn.Close()

	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	if got := tel.hangupsSeen(); len(got) != 1 || got[0] != ctl+"|"+legHangupCommandID(callID) {
		t.Fatalf("hangups = %v, want one for %s", got, ctl)
	}
	if reason := callReason(t, env, h, callID); reason != "media_failed" {
		t.Fatalf("outcome_reason_code = %q, want media_failed", reason)
	}
}

// TestStopThenHangupKeepsRemoteOutcome covers normal stop/hangup ordering
// (#201). A stop frame arrives and Telnyx's call.hangup follows inside the
// grace. The call ends with the hangup's own outcome and nothing sends a
// second hangup.
func TestStopThenHangupKeepsRemoteOutcome(t *testing.T) {
	const ctl = "v3:ctl-stop"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "stop-1")
	defer func() { _ = mediaConn.Close() }()
	stop, err := json.Marshal(map[string]any{"event": "stop", "sequence_number": "3", "stream_id": "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := mediaConn.Send(context.Background(), stop); err != nil {
		t.Fatalf("send stop: %v", err)
	}
	env.signedWebhook(callID, "call.hangup", "stop-hup", ctl)

	waitCallStatus(t, env, h, callID, "ended")
	// The grace has to pass before the check is ruled out. A remote hangup
	// already ended the leg, so the grace check must send nothing.
	assertNoFurtherHangup(t, tel, 3*streamLossGrace)
	if reason := callReason(t, env, h, callID); reason == "media_failed" {
		t.Fatalf("outcome_reason_code = %q, a remote hangup must keep its own outcome", reason)
	}
}

// TestDuplicateStreamEventsHangUpOnce covers duplicate events (#201). A
// streaming.failed arrives twice, redelivered, and the stream also drops. The
// call is hung up exactly once.
func TestDuplicateStreamEventsHangUpOnce(t *testing.T) {
	const ctl = "v3:ctl-dup"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "dup-1")
	defer func() { _ = mediaConn.Close() }()
	env.streamingEvent(callID, "streaming.failed", "dup-f", ctl, "connection_failed")
	env.streamingEvent(callID, "streaming.failed", "dup-f", ctl, "connection_failed")

	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	assertNoFurtherHangup(t, tel, 3*streamLossGrace)
	if got := tel.hangupsSeen(); len(got) != 1 {
		t.Fatalf("hangups = %v, want exactly one", got)
	}
}

// TestStreamFailedWithoutDropEndsAfterGrace covers streaming.failed on a leg
// whose stream the webhook path reports (#201). The webhook alone starts the
// grace check, and the call ends once the grace has passed.
func TestStreamFailedWithoutDropEndsAfterGrace(t *testing.T) {
	const ctl = "v3:ctl-fail"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "fail-1")
	defer func() { _ = mediaConn.Close() }()
	env.streamingEvent(callID, "streaming.failed", "fail-f", ctl, "disconnected_no_reconnect")

	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	if reason := callReason(t, env, h, callID); reason != "media_failed" {
		t.Fatalf("outcome_reason_code = %q, want media_failed", reason)
	}
}

// TestStreamLossHangupFailureStaysEnding covers hangup failure (#201). The
// local hangup is refused. The call stays in ending with one recorded attempt,
// and the attempt is not repeated by a later event.
func TestStreamLossHangupFailureStaysEnding(t *testing.T) {
	const ctl = "v3:ctl-hfail"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "hfail-1")
	defer func() { _ = mediaConn.Close() }()
	tel.setHangupFailure(true)
	_ = mediaConn.Close()

	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	assertNoFurtherHangup(t, tel, 3*streamLossGrace)
	if got := tel.hangupsSeen(); len(got) != 1 {
		t.Fatalf("hangups = %v, want one attempt", got)
	}
	if reason := callReason(t, env, h, callID); reason != "media_failed" {
		t.Fatalf("outcome_reason_code = %q, want media_failed", reason)
	}
}

// TestPreStartFailureWithoutLegEndsCallWithoutHangup covers a pre-start failure
// (#201). Telnyx accepts the dial but its response carries no control id, so
// no leg is recorded. The stream's start frame therefore cannot bind, and the
// refusal ends the live call. Nothing is hung up: no leg was
// ever recorded for this call. A call that never connected ends as failed, not
// ended, the same as a hangup before answer.
func TestPreStartFailureWithoutLegEndsCallWithoutHangup(t *testing.T) {
	const ctl = "v3:ctl-pre"
	tel := newFakeTelnyx(t, ctl)
	tel.setBadDialBody(true)
	ai := newFakeAI(t, realtime.ProtocolLive)
	env := startCallAppFull(t, tel, nil, nil, quietLogger(), 0, 0, realtime.EndpointPolicy{AllowPrivate: true}, streamLossGrace)
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolLive, ai.endpoint())
	callID := createCallWithCap(t, env, h, tpID, "pre-1", streamLossCapSeconds)
	tel.waitDials(t, 1)
	mediaConn, err := env.signedMediaDial(env.dialedStreamURL())
	if err != nil {
		t.Fatalf("media dial: %v", err)
	}
	defer func() { _ = mediaConn.Close() }()
	sendStart(t, mediaConn, ctl)

	waitTechnicalStatus(t, env, h, callID, "failed")
	// The dial response cannot confirm a leg, so the existing dial_unconfirmed
	// outcome is kept rather than replaced by media_failed. The stream still
	// ends the call and sends no hangup.
	if reason := callReason(t, env, h, callID); reason != "dial_unconfirmed" {
		t.Fatalf("outcome_reason_code = %q, want dial_unconfirmed", reason)
	}
	assertNoFurtherHangup(t, tel, 3*streamLossGrace)
	if got := tel.hangupsSeen(); len(got) != 0 {
		t.Fatalf("hangups = %v, want none: no leg was ever recorded", got)
	}
}
