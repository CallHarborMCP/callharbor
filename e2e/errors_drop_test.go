//go:build e2e

package e2e

import (
	"context"
	"testing"
)

// providerDropTo is the callee for the drop scenarios. It is distinct from the
// Journey and other error callees, so no scripted state is shared.
const providerDropTo = "+14155550144"

// dropCallReason is the reason CallHarbor records when the AI provider socket
// drops mid-call without a close frame. A transport failure on the downlink is
// a run error, and endReason maps any non-clean run error to media_failed.
const dropCallReason = "media_failed"

// testProviderDrop takes one active call and drops its voice connection. The
// call must end with a visible reason, the Telnyx sim must record the REST
// hangup for that control id, and the call must reach ended. The carrier's
// signed call.hangup stands in for Telnyx's teardown webhook, as in recovery.
func testProviderDrop(t *testing.T, cfg Config, admin *Session, signer *Signer, protocol string) {
	t.Helper()
	user, telID := errorsUser(t, cfg, admin, "drop-"+simLabel(protocol), protocol)
	sess := errorsMCP(t, cfg, user)

	run := newJourneyRun(t, cfg, protocol, signer)
	run.callID = makeCallTo(t, sess, telID, providerDropTo, "drop-"+protocol, "Confirm the appointment", briefContext)
	run.dialAndAnswer()
	run.pacedCallerAudio(25, loudPayload())
	conn := run.waitOurConn("voice connection for "+protocol, func(c VoiceConn) bool { return c.Open })
	run.awaitCallerAudioAtSim(conn.Index)
	waitStatus(t, sess, run.callID, "active")

	if err := run.voice.Drop(context.Background(), conn.Index); err != nil {
		t.Fatalf("drop voice connection %d: %v", conn.Index, err)
	}
	pollUntil(t, "voice connection closed by the drop", callTimeout, func() bool {
		return !run.connState(conn.Index).Open
	})

	// The call leaves active. CallHarbor ends the leg with its reason and sends
	// the REST hangup, so the call is ending until the carrier's webhook lands.
	pollUntil(t, "call to leave active after the drop", callTimeout, func() bool {
		return getCallByID(t, sess, run.callID).TechnicalStatus != "active"
	})
	ending := getCallByID(t, sess, run.callID)
	if ending.Details.OutcomeReasonCode != dropCallReason {
		t.Fatalf("drop reason = %q, want %q", ending.Details.OutcomeReasonCode, dropCallReason)
	}

	tel := NewTelnyxControl(cfg)
	st, err := tel.State(context.Background())
	if err != nil {
		t.Fatalf("telnyx state: %v", err)
	}
	if !hasHangupFor(st, run.controlID) {
		t.Fatalf("telnyx sim recorded no REST hangup for control id %s", run.controlID)
	}
	assertTelnyxClean(t, st)

	// Telnyx tears the leg down and reports call.hangup. The sut sends the same
	// signed event, so the call reaches ended.
	if err := signer.Webhook(context.Background(), cfg.httpClient(), cfg.BaseURL, run.callID,
		"call.hangup", "evt-hup-"+run.callID, run.controlID); err != nil {
		t.Fatalf("call.hangup after drop: %v", err)
	}
	pollUntil(t, "dropped call to reach ended", callTimeout, func() bool {
		return getCallByID(t, sess, run.callID).TechnicalStatus == "ended"
	})
	t.Logf("call %s dropped: reason=%s", run.callID, dropCallReason)
}

// runProviderDrop registers the provider_drop subtests under TestErrors, one
// per AI protocol.
func runProviderDrop(t *testing.T, cfg Config, admin *Session, signer *Signer) {
	t.Helper()
	for _, protocol := range journeyModes {
		t.Run("provider_drop/"+protocol, func(t *testing.T) {
			testProviderDrop(t, cfg, admin, signer, protocol)
		})
	}
}
