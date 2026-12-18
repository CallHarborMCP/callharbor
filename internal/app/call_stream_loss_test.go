package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
	"github.com/coder/websocket"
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
	return startStreamLossAppGrace(t, ctl, protocol, key, streamLossGrace)
}

// startStreamLossAppGrace is startStreamLossApp with the stream-loss grace as a
// parameter, so a test can hold a grace check pending for longer.
func startStreamLossAppGrace(t *testing.T, ctl string, protocol realtime.Protocol, key string, grace time.Duration) (*callTestEnv, *fakeTelnyx, *fakeAI, string, http.Header, *telnyxfake.Stream) {
	t.Helper()
	tel := newFakeTelnyx(t, ctl)
	ai := newFakeAI(t, protocol)
	env := startCallAppFull(t, tel, nil, nil, quietLogger(), 0, 0, realtime.EndpointPolicy{AllowPrivate: true}, grace)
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

// sendErrorFrame sends a Telnyx stream error frame with the given code.
func sendErrorFrame(t *testing.T, s *telnyxfake.Stream, code int) {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"event": "error", "stream_id": "s1",
		"payload": map[string]any{"code": code, "title": "test_error"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), b); err != nil {
		t.Fatalf("send error frame %d: %v", code, err)
	}
}

// waitCallStatus waits until the call reaches want. It fails after five seconds.
func waitCallStatus(t *testing.T, env *callTestEnv, h http.Header, callID, want string) {
	t.Helper()
	waitTechnicalStatus(t, env, h, callID, want)
}

// assertHangupCountAfterGrace waits until the grace has elapsed, measured from
// trigger (the instant the stream loss was caused), with a margin of two more
// graces. Then it requires exactly want CallHarbor hangups. Measuring from the
// trigger means a grace check that runs late is still inside the window.
func assertHangupCountAfterGrace(t *testing.T, tel *fakeTelnyx, trigger time.Time, grace time.Duration, want int) {
	t.Helper()
	if d := time.Until(trigger.Add(3 * grace)); d > 0 {
		time.Sleep(d)
	}
	if got := tel.hangupsSeen(); len(got) != want {
		t.Fatalf("hangups = %v, want %d after the grace window", got, want)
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

// TestStreamFailedBeforeMediaEndsLiveCallOnce covers the pre-start failure
// case (#201). The dial records a control id, call.initiated and call.answered
// arrive, and no media WebSocket is ever opened. Telnyx then reports
// streaming.failed with connection_failed. The live leg is ended once with
// media_failed.
func TestStreamFailedBeforeMediaEndsLiveCallOnce(t *testing.T) {
	const ctl = "v3:ctl-prestream"
	tel := newFakeTelnyx(t, ctl)
	ai := newFakeAI(t, realtime.ProtocolLive)
	env := startCallAppFull(t, tel, nil, nil, quietLogger(), 0, 0, realtime.EndpointPolicy{AllowPrivate: true}, streamLossGrace)
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolLive, ai.endpoint())
	callID := createCallWithCap(t, env, h, tpID, "prestream-1", streamLossCapSeconds)
	tel.waitDials(t, 1)
	env.signedWebhook(callID, "call.initiated", "prestream-ini", ctl)
	env.signedWebhook(callID, "call.answered", "prestream-ans", ctl)
	waitCallStatus(t, env, h, callID, "active")

	trigger := time.Now()
	env.streamingEvent(callID, "streaming.failed", "prestream-f", ctl, "connection_failed")

	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	if got := tel.hangupsSeen(); len(got) != 1 || got[0] != ctl+"|"+legHangupCommandID(callID) {
		t.Fatalf("hangups = %v, want one for %s", got, ctl)
	}
	if reason := callReason(t, env, h, callID); reason != "media_failed" {
		t.Fatalf("outcome_reason_code = %q, want media_failed", reason)
	}
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 1)
}

// streamStopHold is how long the AI handshake is held in the stop-during-setup
// test. It is far longer than the stream's close should take, so a stream that
// waited for setup would still be open at the bound.
const streamStopHold = 3 * time.Second

// TestStopDuringAISetupEndsLiveCallAsMediaFailed covers a Telnyx stop that
// arrives while the AI handshake is still pending (#232). The stop cancels the
// setup ctx, so the stream closes at once, without waiting for the held
// handshake. The setup is then not recorded as an AI failure. The live leg
// is ended after the stream-loss grace, with one hangup and media_failed.
func TestStopDuringAISetupEndsLiveCallAsMediaFailed(t *testing.T) {
	const ctl = "v3:ctl-stopsetup"
	tel := newFakeTelnyx(t, ctl)
	ai := newFakeAI(t, realtime.ProtocolLive)
	ai.setSetupReplyDelay(streamStopHold)
	// Errors are captured, so the test can require that the failed setup is
	// never written as an AI failure attempt.
	var logs syncBuffer
	env := startCallAppFull(t, tel, nil, nil, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})), 0, 0, realtime.EndpointPolicy{AllowPrivate: true}, streamLossGrace)
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolLive, ai.endpoint())
	callID := createCallWithCap(t, env, h, tpID, "stopsetup-1", streamLossCapSeconds)
	tel.waitDials(t, 1)
	env.signedWebhook(callID, "call.initiated", "stopsetup-ini", ctl)
	env.signedWebhook(callID, "call.answered", "stopsetup-ans", ctl)
	mediaConn, err := env.signedMediaDial(env.dialedStreamURL())
	if err != nil {
		t.Fatalf("media dial: %v", err)
	}
	defer func() { _ = mediaConn.Close() }()

	// Start binds the stream and begins setup. The fake records the instructions
	// before it holds the setup reply, so the first provider event means the
	// handshake is in flight. The stop is sent only then. A stop sent earlier
	// would cancel setup before the bind, and the failure path would not run.
	sendStart(t, mediaConn, ctl)
	if got := waitEvents(t, ai, 1); !strings.HasPrefix(got[0], aiEventInstructions+":") {
		t.Fatalf("first provider event = %q, want the held handshake to start", got[0])
	}
	stop, err := json.Marshal(map[string]any{"event": "stop", "sequence_number": "2", "stream_id": "s1"})
	if err != nil {
		t.Fatal(err)
	}
	trigger := time.Now()
	if err := mediaConn.Send(context.Background(), stop); err != nil {
		t.Fatalf("send stop: %v", err)
	}

	// The stream must close while the handshake is still held. A stream that
	// waited for setup would stay open until the hold ended.
	ctx, cancel := context.WithTimeout(context.Background(), streamStopHold/2)
	defer cancel()
	_, rerr := mediaConn.Recv(ctx)
	if rerr == nil {
		t.Fatal("media stream stayed open while the AI handshake was held")
	}
	if ctx.Err() != nil {
		t.Fatalf("media stream did not close before the deadline: %v", rerr)
	}
	if websocket.CloseStatus(rerr) != websocket.StatusNormalClosure {
		t.Fatalf("media stream closed with %v, want a normal closure for stop", rerr)
	}
	if elapsed := time.Since(trigger); elapsed >= streamStopHold {
		t.Fatalf("stream closed after %v, not before the %v handshake hold", elapsed, streamStopHold)
	}

	// The stop is a stream loss on a live leg, so the grace ends the call once.
	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	if got := tel.hangupsSeen(); len(got) != 1 || got[0] != ctl+"|"+legHangupCommandID(callID) {
		t.Fatalf("hangups = %v, want one for %s", got, ctl)
	}
	if reason := callReason(t, env, h, callID); reason != "media_failed" {
		t.Fatalf("outcome_reason_code = %q, want media_failed (not an AI setup failure)", reason)
	}
	// A cancelled setup must not try to record ai_dial_failed. Such a write runs
	// on the cancelled ctx and fails, so its error would be logged here.
	if msg := logs.String(); strings.Contains(msg, "could not end call locally") {
		t.Fatalf("a cancelled setup attempted an AI failure write:\n%s", msg)
	}
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 1)
}

// TestFatalStreamErrorFrameEndsCallAfterGrace covers a fatal error frame (#201).
// Code 100002 closes the active stream. The stream-closed path then ends the
// still-live leg after the grace, with one hangup and media_failed.
func TestFatalStreamErrorFrameEndsCallAfterGrace(t *testing.T) {
	const ctl = "v3:ctl-fatal"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "fatal-1")
	defer func() { _ = mediaConn.Close() }()

	trigger := time.Now()
	sendErrorFrame(t, mediaConn, 100002)

	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	if got := tel.hangupsSeen(); len(got) != 1 || got[0] != ctl+"|"+legHangupCommandID(callID) {
		t.Fatalf("hangups = %v, want one for %s", got, ctl)
	}
	if reason := callReason(t, env, h, callID); reason != "media_failed" {
		t.Fatalf("outcome_reason_code = %q, want media_failed", reason)
	}
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 1)
}

// TestRateLimitErrorFrameKeepsCallLive covers a non-fatal error frame (#201).
// Code 100005 is a rate limit, so the stream continues. The call stays active,
// no hangup is sent through the grace window, and caller audio still reaches
// the provider afterwards.
func TestRateLimitErrorFrameKeepsCallLive(t *testing.T) {
	const ctl = "v3:ctl-rate"
	env, tel, ai, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "rate-1")
	defer func() { _ = mediaConn.Close() }()

	trigger := time.Now()
	sendErrorFrame(t, mediaConn, 100005)
	sendMedia(t, mediaConn, "AAAAAAAAAAA=")
	if got := waitEvents(t, ai, 3); got[2] != aiEventAudio {
		t.Fatalf("third provider event = %q, want caller audio after the error frame", got[2])
	}

	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 0)
	if status := waitStatusNow(t, env, h, callID); status != "active" {
		t.Fatalf("technical_status = %q after a non-fatal error frame, want active", status)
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
	trigger := time.Now()
	if err := mediaConn.Send(context.Background(), stop); err != nil {
		t.Fatalf("send stop: %v", err)
	}
	env.signedWebhook(callID, "call.hangup", "stop-hup", ctl)

	waitCallStatus(t, env, h, callID, "ended")
	// A remote hangup already ended the leg, so the grace check must send nothing.
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 0)
	if reason := callReason(t, env, h, callID); reason == "media_failed" {
		t.Fatalf("outcome_reason_code = %q, a remote hangup must keep its own outcome", reason)
	}
}

// TestDuplicateStreamEventsHangUpOnce covers duplicate events (#201). A
// streaming.failed arrives twice, redelivered, with the stream still open. The
// call is hung up exactly once.
func TestDuplicateStreamEventsHangUpOnce(t *testing.T) {
	const ctl = "v3:ctl-dup"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "dup-1")
	defer func() { _ = mediaConn.Close() }()

	trigger := time.Now()
	env.streamingEvent(callID, "streaming.failed", "dup-f", ctl, "connection_failed")
	env.streamingEvent(callID, "streaming.failed", "dup-f", ctl, "connection_failed")

	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 1)
}

// TestStreamFailedWithoutDropEndsAfterGrace covers streaming.failed on a leg
// whose stream the webhook path reports (#201). The webhook alone starts the
// grace check, and the call ends once the grace has passed.
func TestStreamFailedWithoutDropEndsAfterGrace(t *testing.T) {
	const ctl = "v3:ctl-fail"
	env, tel, ai, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "fail-1")
	defer func() { _ = mediaConn.Close() }()
	env.streamingEvent(callID, "streaming.failed", "fail-f", ctl, "disconnected_no_reconnect")

	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	if reason := callReason(t, env, h, callID); reason != "media_failed" {
		t.Fatalf("outcome_reason_code = %q, want media_failed", reason)
	}
	// The grace end cancels the media session, so the AI session closes with it.
	waitAISessionClosed(t, ai)
}

// TestStreamLossHangupFailureStaysEnding covers hangup failure (#201). The
// local hangup is refused. The call stays in ending with one recorded attempt,
// and the attempt is not repeated by a second streaming.failed.
func TestStreamLossHangupFailureStaysEnding(t *testing.T) {
	const ctl = "v3:ctl-hfail"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "hfail-1")
	defer func() { _ = mediaConn.Close() }()
	tel.setHangupFailure(true)

	trigger := time.Now()
	_ = mediaConn.Close()

	waitTechnicalStatus(t, env, h, callID, "ending")
	waitHangups(t, tel, 1)
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 1)
	if reason := callReason(t, env, h, callID); reason != "media_failed" {
		t.Fatalf("outcome_reason_code = %q, want media_failed", reason)
	}
}

// TestStreamOnFailedUnboundCallChangesNothing covers a stream that arrives for a
// call Telnyx's dial never confirmed (#201). The dial response carries no
// control id, so the call is already failed with dial_unconfirmed. The stream
// is refused, and it must neither change that outcome nor send a hangup. The
// call is not ended by the stream, since it was already terminal.
func TestStreamOnFailedUnboundCallChangesNothing(t *testing.T) {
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
	waitForCallReason(t, env, h, callID, "dial_unconfirmed")
	mediaConn, err := env.signedMediaDial(env.dialedStreamURL())
	if err != nil {
		t.Fatalf("media dial: %v", err)
	}
	defer func() { _ = mediaConn.Close() }()

	trigger := time.Now()
	// The start frame names the call in client_state, so the bind reaches the
	// terminal-call check rather than failing on the missing binding.
	sendStartNamingCall(t, mediaConn, ctl, callID)

	waitTechnicalStatus(t, env, h, callID, "failed")
	if reason := callReason(t, env, h, callID); reason != "dial_unconfirmed" {
		t.Fatalf("outcome_reason_code = %q, want dial_unconfirmed", reason)
	}
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 0)
}

// sendStartNamingCall sends a Telnyx start frame whose client_state names callID,
// as Telnyx echoes the dial's client_state on the stream.
func sendStartNamingCall(t *testing.T, s *telnyxfake.Stream, controlID, callID string) {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"event": "start", "sequence_number": "1", "stream_id": "s1",
		"start": map[string]any{
			"call_control_id": controlID,
			"client_state":    base64.StdEncoding.EncodeToString([]byte(callID)),
			"media_format":    map[string]any{"encoding": "PCMU", "sample_rate": 8000, "channels": 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), b); err != nil {
		t.Fatalf("send start: %v", err)
	}
}

// TestShutdownDuringGraceSendsOnlyShutdownHangup covers shutdown with a grace
// check pending (#201). A streaming.failed webhook registers the grace check,
// which is set to a long 30 s. The webhook returns 200 only after the check is
// registered, so shutdown starts with it pending. Shutdown must return well
// before the grace would fire. It sends exactly one hangup, the shutdown
// hangup for the live leg, and the grace check sends none.
func TestShutdownDuringGraceSendsOnlyShutdownHangup(t *testing.T) {
	const ctl = "v3:ctl-sgrace"
	const longGrace = 30 * time.Second
	env, tel, _, callID, _, mediaConn := startStreamLossAppGrace(t, ctl, realtime.ProtocolLive, "sgrace-1", longGrace)
	defer func() { _ = mediaConn.Close() }()
	env.streamingEvent(callID, "streaming.failed", "sgrace-f", ctl, "connection_failed")

	started := time.Now()
	env.stop()
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("shutdown took %s with a pending %s grace; it must not wait for the grace", elapsed, longGrace)
	}
	// run returns only after the grace goroutine has exited, so no late hangup
	// can follow this check.
	got := tel.hangupsSeen()
	if len(got) != 1 {
		t.Fatalf("hangups = %v, want exactly the shutdown hangup for the live leg", got)
	}
	if want := ctl + "|" + legHangupCommandID(callID); got[0] != want {
		t.Fatalf("hangup = %q, want %q", got[0], want)
	}
}

// TestLateHangupAfterStopKeepsRemoteOutcome covers a call.hangup that arrives
// after the grace (#201, S1). The stream stops, and the grace check runs while
// Telnyx still reports the leg up. Telnyx then reports the leg not alive, so the
// check skips the local end. The remote call.hangup that follows keeps its own
// outcome, and no hangup is sent by CallHarbor.
func TestLateHangupAfterStopKeepsRemoteOutcome(t *testing.T) {
	const ctl = "v3:ctl-late"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "late-1")
	defer func() { _ = mediaConn.Close() }()
	tel.setCallAlive(ctl, false)

	stop, err := json.Marshal(map[string]any{"event": "stop", "sequence_number": "3", "stream_id": "s1"})
	if err != nil {
		t.Fatal(err)
	}
	trigger := time.Now()
	if err := mediaConn.Send(context.Background(), stop); err != nil {
		t.Fatalf("send stop: %v", err)
	}
	// The grace has elapsed, and the status read has run, before the late event.
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 0)
	if len(tel.statusReadsSeen()) == 0 {
		t.Fatal("grace check did not read the leg status at Telnyx")
	}
	env.signedWebhook(callID, "call.hangup", "late-hup", ctl)

	waitCallStatus(t, env, h, callID, "ended")
	if got := tel.hangupsSeen(); len(got) != 0 {
		t.Fatalf("hangups = %v, want none from CallHarbor", got)
	}
	if reason := callReason(t, env, h, callID); reason == "media_failed" {
		t.Fatalf("outcome_reason_code = %q, a remote hangup must keep its own outcome", reason)
	}
}

// TestStreamStoppedForeignControlIDSchedulesNothing covers S6(a). A
// streaming.stopped carries a control id that is not the call's recorded leg.
// Webhook binding refuses it, nothing is scheduled, and the call stays active
// with no hangup, even after the grace has elapsed.
func TestStreamStoppedForeignControlIDSchedulesNothing(t *testing.T) {
	const ctl = "v3:ctl-foreign"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "foreign-1")
	defer func() { _ = mediaConn.Close() }()

	trigger := time.Now()
	env.streamingEvent(callID, "streaming.stopped", "foreign-s", "v3:someone-else", "")

	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 0)
	if status := waitStatusNow(t, env, h, callID); status != "active" {
		t.Fatalf("technical_status = %q after a foreign stream event, want active", status)
	}
}

// TestStreamStoppedOnTerminalCallSendsOneOrphanHangup covers S6(b). The dial
// response carries no control id, so the call is failed with dial_unconfirmed.
// The leg then reports call.initiated, which is an orphan: its one hangup is
// sent. A streaming.stopped on that terminal call is also an orphan event and
// sends no second hangup, and the grace check adds nothing.
func TestStreamStoppedOnTerminalCallSendsOneOrphanHangup(t *testing.T) {
	const ctl = "v3:ctl-term"
	tel := newFakeTelnyx(t, ctl)
	tel.setBadDialBody(true)
	ai := newFakeAI(t, realtime.ProtocolLive)
	env := startCallAppFull(t, tel, nil, nil, quietLogger(), 0, 0, realtime.EndpointPolicy{AllowPrivate: true}, streamLossGrace)
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolLive, ai.endpoint())
	callID := createCallWithCap(t, env, h, tpID, "term-1", streamLossCapSeconds)
	tel.waitDials(t, 1)
	waitForCallReason(t, env, h, callID, "dial_unconfirmed")

	env.signedWebhook(callID, "call.initiated", "term-ini", ctl)
	waitForHangups(t, tel, 1)
	waitQuiet(tel)

	trigger := time.Now()
	env.streamingEvent(callID, "streaming.stopped", "term-s", ctl, "")

	// Each non-hangup event for an orphan leg with no call.hangup seen sends one
	// orphan hangup. The streaming.stopped adds exactly one, so the total is two.
	// The grace check then adds nothing: the call is terminal, so nothing more
	// is hung up.
	waitHangups(t, tel, 2)
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 2)
	if reason := callReason(t, env, h, callID); reason != "dial_unconfirmed" {
		t.Fatalf("outcome_reason_code = %q, want dial_unconfirmed kept", reason)
	}
}

// TestStreamStoppedOnEndingCallSendsNoSecondHangup covers S6(c). A call is
// already ending with one hangup sent. A streaming.stopped arrives for it. The
// stream event starts the grace, and the grace must not send a second hangup.
func TestStreamStoppedOnEndingCallSendsNoSecondHangup(t *testing.T) {
	const ctl = "v3:ctl-ending"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "ending-1")
	defer func() { _ = mediaConn.Close() }()
	tel.setHangupFailure(true)
	endCallREST(t, env, h, callID)
	waitHangups(t, tel, 1)
	tel.setHangupFailure(false)

	trigger := time.Now()
	env.streamingEvent(callID, "streaming.stopped", "ending-s", ctl, "")

	waitTechnicalStatus(t, env, h, callID, "ending")
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 1)
}

// endCallREST ends a live call through the REST hangup route, so CallHarbor
// moves it to ending with its own reason and sends one hangup.
func endCallREST(t *testing.T, env *callTestEnv, h http.Header, callID string) {
	t.Helper()
	status, _, body := send(t, env.client, http.MethodPost, hangupURL(env, callID), nil, h)
	if status != http.StatusAccepted && status != http.StatusOK {
		t.Fatalf("REST hangup = %d %s", status, body)
	}
}

// TestGoneLegWithOpenStreamKeepsRemoteOutcome covers M1. A streaming.stopped
// arrives while the media WebSocket is still open. Telnyx reports the leg not
// alive, so the grace check skips the local end. The check cancels the open
// session, and that run must not record its own reason or send a hangup. The
// remote call.hangup that follows keeps its outcome, and the AI session closes.
func TestGoneLegWithOpenStreamKeepsRemoteOutcome(t *testing.T) {
	const ctl = "v3:ctl-gone"
	env, tel, ai, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "gone-1")
	defer func() { _ = mediaConn.Close() }()
	tel.setCallAlive(ctl, false)

	trigger := time.Now()
	env.streamingEvent(callID, "streaming.stopped", "gone-s", ctl, "")

	// The grace has elapsed, and the status read has run, while the WebSocket is
	// still open. Nothing is hung up and no reason is recorded.
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 0)
	if len(tel.statusReadsSeen()) == 0 {
		t.Fatal("grace check did not read the leg status at Telnyx")
	}
	waitAISessionClosed(t, ai)
	env.signedWebhook(callID, "call.hangup", "gone-hup", ctl)

	waitCallStatus(t, env, h, callID, "ended")
	if got := tel.hangupsSeen(); len(got) != 0 {
		t.Fatalf("hangups = %v, want none from CallHarbor", got)
	}
	reason := callReason(t, env, h, callID)
	if reason == "media_failed" || reason == "ai_session_closed" {
		t.Fatalf("outcome_reason_code = %q, a gone leg must keep the remote outcome", reason)
	}
}

// TestUnprocessableStatusReadEndsLiveLeg covers S-a. A status read that answers
// 422 does not prove the leg is gone, so the grace check does not skip the
// local end. The leg is hung up once and the call ends media_failed. A wrong
// skip here would leave a live, billed leg up.
func TestUnprocessableStatusReadEndsLiveLeg(t *testing.T) {
	const ctl = "v3:ctl-422"
	env, tel, _, callID, h, mediaConn := startStreamLossApp(t, ctl, realtime.ProtocolLive, "422-1")
	defer func() { _ = mediaConn.Close() }()
	tel.setStatusUnprocessable(ctl)

	trigger := time.Now()
	env.streamingEvent(callID, "streaming.stopped", "422-s", ctl, "")

	waitHangups(t, tel, 1)
	assertHangupCountAfterGrace(t, tel, trigger, streamLossGrace, 1)
	if len(tel.statusReadsSeen()) == 0 {
		t.Fatal("grace check did not read the leg status at Telnyx")
	}
	if reason := callReason(t, env, h, callID); reason != "media_failed" {
		t.Fatalf("outcome_reason_code = %q, want media_failed", reason)
	}
}
