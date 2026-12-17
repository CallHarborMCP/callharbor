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

// The model reports voicemail and its response completes. CallHarbor ends the
// call itself after the report is confirmed, with a single Telnyx hangup and the
// voicemail_reported reason. The outcome itself stays the usual voicemail
// assessment, verified against the transcript.
func TestVoicemailReportEndsCallWithOneHangup(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-end", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("The person you are calling is unavailable, please leave a message after the tone.")
	c.reportCall(`{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["please leave a message after the tone"]}`)
	c.assertReportAck()
	c.responseDone("completed")

	// CallHarbor ends the call. The provider session closes, the call moves to
	// ending, and exactly one hangup reaches Telnyx for the leg.
	waitAISessionClosed(t, c.ai)
	waitHangups(t, c.tel, 1)
	pollReason(t, c, "voicemail_reported")
	// Settle: over a bounded window, no second hangup may follow the first.
	deadline := time.Now().Add(voicemailQuietWindow)
	for time.Now().Before(deadline) {
		if n := len(c.tel.hangupsSeen()); n != 1 {
			t.Fatalf("hangups while settling = %d, want exactly 1", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(c.tel.hangupsSeen()); n != 1 {
		t.Fatalf("hangups after settling = %d, want exactly 1", n)
	}
}

// pollReason waits for the call's outcome_reason_code to reach want, then fails.
// It polls rather than reading once, because the reason is written after the
// hangup is sent.
func pollReason(t *testing.T, c *outcomeCall, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	got := ""
	for time.Now().Before(deadline) {
		got = callReason(t, c.env, c.h, c.callID)
		if got == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("outcome_reason_code = %q, want %q", got, want)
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
// hangup that a confirmed report would cause inside the window is observed. The
// grace is not shortened in these tests: the window is what makes them strict.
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
	// The 8-byte message chunk is under 20 ms and goes out padded to 20 ms.
	c.ai.sendAgentAudio(t, "AAAAAAAAAAA=")
	assertStreamMediaPayload(t, c.media, paddedAgentPayload(t, "AAAAAAAAAAA="))
	c.reportCall(`{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["please leave a message after the tone"]}`)
	c.assertReportAck()
	c.responseDone("completed")

	// The message audio has reached Telnyx. For about a second after it, no
	// hangup may arrive: the grace has not passed.
	quietFor(t, c, time.Second)
	waitAISessionClosed(t, c.ai)
	waitHangups(t, c.tel, 1)
	pollReason(t, c, "voicemail_reported")
}

// SIMULATED: human answer. The callee is a person, the model reports success
// with a quote that the transcript contains, and the response completes. The
// report is not a voicemail, so CallHarbor makes no hangup, and the outcome is
// success.
func TestVoicemailHumanAnswerIsNotEnded(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-hum", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("Your table for two is booked for 7pm.")
	c.reportCall(`{"outcome":"success","reason":"confirmed","criteria":[{"index":1,"met":true,"evidence_quote":"table for two is booked"}],"constraints":[]}`)
	c.assertReportAck()
	c.responseDone("completed")
	quietFor(t, c, voicemailQuietWindow)
	// The quiet window is measured above. The wait comes after it, so it does
	// not shorten that window; it makes the stored report deterministic before
	// finish tears the call down.
	waitAssessmentReported(t, c.env.dataDir, c.callID, 1)
	m := c.finish("ended")
	assertOutcome(t, m, "success", "ended")
}

// SIMULATED: live_ws delegation (#212). The pinned session.delegation.created
// shape arrives on a live call, twice with the same id. The engine declines it
// once with a session.commentary.append correlated by delegation_id, and does
// not ask the model to respond or change the session. The call continues, and
// the outcome stays the live self-report limitation: a delegation is never read
// as a voicemail report or as a result.
func TestLiveDelegationDeclinedOnceAndCallContinues(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolLive, "vm-del", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	delegation := map[string]any{"type": "session.delegation.created", "event_id": "evt_delegation_001",
		"offset_ms": 3600, "delegation": map[string]any{"id": "del_abc123", "type": "delegation", "target": "client"}}
	c.ai.sendRaw(c.t, delegation)
	c.ai.sendRaw(c.t, delegation)
	quietFor(t, c, voicemailQuietWindow)

	commentaries := c.ai.commentariesSeen()
	if len(commentaries) != 1 {
		t.Fatalf("commentaries = %d, want exactly one decline for the duplicate delegation", len(commentaries))
	}
	if commentaries[0]["delegation_id"] != "del_abc123" {
		t.Fatalf("decline delegation_id = %v, want del_abc123", commentaries[0]["delegation_id"])
	}
	if s, _ := commentaries[0]["content"].(string); s == "" {
		t.Fatal("decline has no content")
	}
	if n := c.ai.plainResponseCount(); n != 0 {
		t.Fatalf("plain response.create sent %d times, want none", n)
	}
	if n := len(c.ai.outOfBandRequests()); n != 0 {
		t.Fatalf("out-of-band response.create sent %d times, want none", n)
	}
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
	c.reportCall(`{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["leave a message after the tone"]}`)
	c.assertReportAck()
	c.responseDone("cancelled")

	// No early hangup: the window is longer than the grace, so a wrongly armed
	// hangup would have been sent inside it.
	quietFor(t, c, voicemailQuietWindow)
	c.finish("ended")
}

// The model reports voicemail, but the callee was a person who answers during
// the greeting, so the model corrects its report. The correction cancels the
// pending hangup, and the call continues to the usual end.
func TestVoicemailCorrectionKeepsCallOpen(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-cor", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("Hello?")
	c.reportCall(`{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["Hello?"]}`)
	c.assertReportAck()
	c.responseDone("completed")
	// The model, now hearing a person, corrects its report before the hangup.
	c.ai.sendRaw(c.t, map[string]any{"type": "response.function_call_arguments.done", "event_id": "ev_fc2_" + c.key,
		"response_id": "resp_r2_" + c.key, "item_id": "fc2_" + c.key, "output_index": 0,
		"call_id": "call2_" + c.key, "name": "report_task_outcome",
		"arguments": `{"outcome":"failed","reason":"callee_unable","criteria":[],"constraints":[]}`})
	c.ai.sendRaw(c.t, map[string]any{"type": "response.done", "event_id": "ev_rd2_" + c.key,
		"response": map[string]any{"id": "resp_r2_" + c.key, "status": "completed", "output": []any{}}})

	// The correction is not a voicemail end: no hangup reaches Telnyx, even
	// after the grace would have passed.
	quietFor(t, c, voicemailQuietWindow)
	// Both completed reports (the original and the correction) must be stored
	// before finish, so neither response.done is unread at teardown.
	waitAssessmentReported(t, c.env.dataDir, c.callID, 2)
	c.finish("ended")
}

// SIMULATED: M4. The callee speaks loudly while a voicemail end is pending, right
// after the model's completed report. The app exposes no signal for when the end
// becomes confirmed, so this test does not wait for confirmation. The speech may
// land while the end is only armed or already confirmed. Either way, caller
// speech that is not audible over agent audio cancels it, so CallHarbor sends no
// hangup inside the window. The engine test
// TestEngineCallerSpeechCancelsConfirmedVoicemail covers the confirmed-only
// ordering deterministically. The speech is real inbound media, so the local
// detector sees a Start edge.
func TestVoicemailCallerSpeechDuringPendingEndCancelsHangup(t *testing.T) {
	c := startOutcomeCall(t, realtime.ProtocolRealtime, "vm-m4", observability.NewLogger(io.Discard, slog.LevelError),
		[]string{"A table for two is booked"}, nil)
	c.calleeSpeaks("Please leave a message after the tone.")
	c.reportCall(`{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["leave a message after the tone"]}`)
	c.assertReportAck()
	c.responseDone("completed")
	// The person answers during the pending end, with loud inbound audio.
	loud := recLoudPCMU(t)
	for i := 0; i < 10; i++ {
		sendMedia(t, c.media, loud)
		time.Sleep(20 * time.Millisecond)
	}
	quietFor(t, c, voicemailQuietWindow)
	waitAssessmentReported(t, c.env.dataDir, c.callID, 1)
	c.finish("ended")
}
