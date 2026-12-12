package app

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/observability"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// SIMULATED model decision: these tests script the voice model's voicemail
// report and its response.done. They do not show that the callee was a
// voicemail, and the recorded outcome is still the model's own verified
// assessment. What they check is the hangup CallHarbor makes from that report.

// voicemailEnd sends the model's completed response.done for the response that
// carried the voicemail report. The report and its response share the id the
// outcome helper uses, so the engine can tie the two.
func (c *outcomeCall) voicemailEnd(status string) {
	c.t.Helper()
	c.ai.sendRaw(c.t, map[string]any{"type": "response.done", "event_id": "ev_rd_" + c.key,
		"response": map[string]any{"id": "resp_r_" + c.key, "status": status, "output": []any{}}})
}

// The model reports voicemail and its response completes. CallHarbor ends the
// call itself after the report is confirmed, with a single Telnyx hangup and the
// voicemail_reported reason. The outcome itself stays the usual voicemail
// assessment, verified against the transcript.
func TestVoicemailReportEndsCallWithOneHangup(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-end", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("The person you are calling is unavailable, please leave a message after the tone.")
	c.report(`{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["please leave a message after the tone"]}`)
	c.assertReportAck()
	c.voicemailEnd("completed")

	// CallHarbor ends the call. The provider session closes, the call moves to
	// ending, and exactly one hangup reaches Telnyx for the leg.
	waitAISessionClosed(t, c.ai)
	waitHangups(t, c.tel, 1)
	if reason := callReason(t, c.env, c.h, c.callID); reason != "voicemail_reported" {
		t.Fatalf("outcome_reason_code = %q, want voicemail_reported", reason)
	}
}

// quietFor observes a bounded real-time window and fails if CallHarbor sends a
// Telnyx hangup during it. The window is not an instant check, so a hangup
// that arrives within the window is caught.
func quietFor(t *testing.T, c *outcomeCall, window time.Duration) {
	t.Helper()
	deadline := time.Now().Add(window)
	for time.Now().Before(deadline) {
		if n := len(c.tel.hangupsSeen()); n != 0 {
			t.Fatalf("CallHarbor hung up while the call should continue: %d hangups", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(c.tel.hangupsSeen()); n != 0 {
		t.Fatalf("CallHarbor hung up after the quiet window: %d hangups", n)
	}
}

// voicemailQuietWindow is longer than the production voicemail grace (2 s), so a
// hangup that a confirmed report would cause inside the window is observed.
const voicemailQuietWindow = 3 * time.Second

// SIMULATED: ambiguous speech with no report. A greeting-like "Hello?" alone is
// not voicemail, and the model has made no report, so CallHarbor must not end
// the call. The bounded window proves no hangup within the grace period.
func TestVoicemailAmbiguousSpeechWithoutReportDoesNotEnd(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-amb", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("Hello?")
	quietFor(t, c, voicemailQuietWindow)
	c.finish("ended")
}

// SIMULATED: leave-message. The model's message audio plays, then the model
// reports voicemail and its response completes. The message audio must reach
// the Telnyx media stream before CallHarbor's hangup, and the hangup carries
// voicemail_reported.
func TestVoicemailLeaveMessageThenHangup(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-msg", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("The person you are calling is unavailable, please leave a message after the tone.")
	c.ai.sendAgentAudio(t, "AAAAAAAAAAA=")
	assertStreamMediaPayload(t, c.media, "AAAAAAAAAAA=")
	c.report(`{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["please leave a message after the tone"]}`)
	c.assertReportAck()
	c.voicemailEnd("completed")

	waitAISessionClosed(t, c.ai)
	waitHangups(t, c.tel, 1)
	if reason := callReason(t, c.env, c.h, c.callID); reason != "voicemail_reported" {
		t.Fatalf("outcome_reason_code = %q, want voicemail_reported", reason)
	}
}

// SIMULATED: human answer. The callee is a person, the model reports success
// with a quote that the transcript contains, and the response completes. The
// report is not a voicemail, so CallHarbor makes no hangup, and the outcome is
// success.
func TestVoicemailHumanAnswerIsNotEnded(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-hum", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("Your table for two is booked for 7pm.")
	c.report(`{"outcome":"success","reason":"confirmed","criteria":[{"index":1,"met":true,"evidence_quote":"table for two is booked"}],"constraints":[]}`)
	c.assertReportAck()
	c.voicemailEnd("completed")
	quietFor(t, c, voicemailQuietWindow)
	m := c.finish("ended")
	assertOutcome(t, m, "success", "ended")
}

// SIMULATED: live_ws delegation. The pinned session.delegation.created shape
// arrives on a live call. It is never read as a voicemail report, so the call
// is not ended by CallHarbor and the outcome stays the live self-report
// limitation.
func TestVoicemailLiveDelegationDoesNotEnd(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolLive, "vm-del", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.ai.sendRaw(c.t, map[string]any{"type": "session.delegation.created", "event_id": "evt_delegation_001",
		"offset_ms": 3600, "delegation": map[string]any{"id": "del_abc123", "type": "delegation", "target": "client"}})
	quietFor(t, c, voicemailQuietWindow)
	m := c.finish("ended")
	assertOutcome(t, m, "unknown", "ended", "assessment_unsupported")
}

// live_ws has no voicemail end (VoicemailEndCall is unavailable). A voicemail
// greeting on a Live call must not end the call early, and the outcome stays
// the unsupported self-report result, with no hangup from CallHarbor.
func TestVoicemailGreetingOnLiveDoesNotEndEarly(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolLive, "vm-live", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("The person you are calling is unavailable, please leave a message after the tone.")
	quietFor(t, c, voicemailQuietWindow)
	m := c.finish("ended")
	assertOutcome(t, m, "unknown", "ended", "assessment_unsupported")
}

// The model reports voicemail but its response is cancelled. CallHarbor does
// not end the call from that report. The call then ends on the usual path.
func TestVoicemailReportWithCancelledResponseDoesNotEndEarly(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-can", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("Please leave a message after the tone.")
	c.report(`{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["leave a message after the tone"]}`)
	c.assertReportAck()
	c.voicemailEnd("cancelled")

	// No early hangup: the Telnyx hangup count stays at zero until the caller
	// side ends the call, which the finish helper then sends.
	if n := len(c.tel.hangupsSeen()); n != 0 {
		t.Fatalf("hangups before finish = %d, want 0 after a cancelled response", n)
	}
	c.finish("ended")
}

// The model reports voicemail, but the callee was a person who answers during
// the greeting, so the model corrects its report. The correction cancels the
// pending hangup, and the call continues to the usual end.
func TestVoicemailCorrectionKeepsCallOpen(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-cor", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("Hello?")
	c.report(`{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["Hello?"]}`)
	c.assertReportAck()
	c.voicemailEnd("completed")
	// The model, now hearing a person, corrects its report before the hangup.
	c.ai.sendRaw(c.t, map[string]any{"type": "response.function_call_arguments.done", "event_id": "ev_fc2_" + c.key,
		"response_id": "resp_r2_" + c.key, "item_id": "fc2_" + c.key, "output_index": 0,
		"call_id": "call2_" + c.key, "name": "report_task_outcome",
		"arguments": `{"outcome":"failed","reason":"callee_unable","criteria":[],"constraints":[]}`})
	c.ai.sendRaw(c.t, map[string]any{"type": "response.done", "event_id": "ev_rd2_" + c.key,
		"response": map[string]any{"id": "resp_r2_" + c.key, "status": "completed", "output": []any{}}})

	// The correction is not a voicemail end: no hangup reaches Telnyx.
	if n := len(c.tel.hangupsSeen()); n != 0 {
		t.Fatalf("hangups after a correction = %d, want 0", n)
	}
	c.finish("ended")
}
