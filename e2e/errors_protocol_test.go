//go:build e2e

package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// protocolCase is one incompatible profile: a protocol configured against an
// endpoint that does not speak it. simBase names the simulator serving the
// endpoint, and simPath is the only route that simulator may see.
type protocolCase struct {
	name     string
	protocol string
	endpoint string
	simBase  string
	simPath  string
}

// incompatibleCases cover the three mismatches the design requires.
var incompatibleCases = []protocolCase{
	{name: "live_on_realtime", protocol: "live_ws", endpoint: "wss://realtime-sim/v1/realtime", simBase: "realtime", simPath: "/v1/realtime"},
	{name: "realtime_on_live", protocol: "realtime_ws", endpoint: "wss://live-sim/v1/live/sessions", simBase: "live", simPath: "/v1/live/sessions"},
	{name: "text_only", protocol: "realtime_ws", endpoint: "wss://realtime-sim/v1/text-only", simBase: "realtime", simPath: "/v1/text-only"},
}

// setupReasons are the codes setup can give when the configured protocol does
// not fit the endpoint: an unsupported protocol maps to capability_mismatch,
// and any dial failure maps to ai_dial_failed (callstream/endpoint.go).
var setupReasons = map[string]bool{"capability_mismatch": true, "ai_dial_failed": true}

// testIncompatibleProtocol creates a profile whose protocol does not match its
// endpoint and makes it the default. Validation must not report verified. The
// product does not refuse the call before dialing, so the call is placed, and
// media setup must fail visibly. The call goes to ending with the setup reason,
// and the REST hangup is sent. The carrier's signed call.hangup then ends it.
// The sims must show only the endpoint's own route, and never the other
// simulator. Nothing falls back to another protocol.
func testIncompatibleProtocol(t *testing.T, cfg Config, admin *Session, signer *Signer, c protocolCase) {
	t.Helper()
	resetVoiceSims(t, cfg)
	user, telID := telephonyUser(t, cfg, admin, "proto-"+c.name)
	sess := errorsMCP(t, cfg, user)

	aiID := createAIProfile(t, user, cfg, c.name, c.protocol, c.endpoint)
	status, reason := validateAIProfile(t, user, aiID)
	if status == "verified" {
		t.Fatalf("validation of %s reported verified; an incompatible profile must not verify", c.name)
	}
	t.Logf("%s validation: status=%s reason=%s", c.name, status, reason)
	setDefaultAIProfile(t, user, aiID)

	// Setup runs when the media stream starts, so the call is answered and the
	// stream is opened exactly as in the Journey.
	run := newJourneyRun(t, cfg, c.protocol, signer)
	run.callID = makeCallTo(t, sess, telID, calleeNumber, "proto-"+c.name, "Confirm the appointment", briefContext)
	run.dialAndAnswer()

	// A setup failure after the control id is bound ends the leg locally. The
	// call reaches ending with the reason, not failed: failed is only written
	// before a control id exists.
	v := waitCallState(t, sess, run.callID, "ending")
	if !setupReasons[v.Details.OutcomeReasonCode] {
		t.Fatalf("%s reason = %q, want capability_mismatch or ai_dial_failed", c.name, v.Details.OutcomeReasonCode)
	}
	t.Logf("%s call %s ending: reason=%s", c.name, run.callID, v.Details.OutcomeReasonCode)

	assertOnlyConfiguredRoute(t, cfg, c)

	ctx := context.Background()
	st, err := NewTelnyxControl(cfg).State(ctx)
	if err != nil {
		t.Fatalf("telnyx state: %v", err)
	}
	if !hasHangupFor(st, run.controlID) {
		t.Fatalf("telnyx sim recorded no REST hangup for control id %s", run.controlID)
	}
	assertTelnyxClean(t, st)

	// The carrier's teardown webhook stands in for Telnyx, as in recovery.
	if err := signer.Webhook(ctx, cfg.httpClient(), cfg.BaseURL, run.callID,
		"call.hangup", "evt-hup-"+run.callID, run.controlID); err != nil {
		t.Fatalf("call.hangup after setup failure: %v", err)
	}
	v = waitCallState(t, sess, run.callID, "ended")
	t.Logf("%s call %s ended: reason=%s", c.name, run.callID, v.Details.OutcomeReasonCode)
}

// waitCallState polls until the call has the wanted technical status. On
// timeout it fails with the last status and reason read, so the message says
// what the call actually did.
func waitCallState(t *testing.T, sess *mcp.ClientSession, callID, want string) callView {
	t.Helper()
	deadline := time.Now().Add(callTimeout)
	for {
		v := getCallByID(t, sess, callID)
		if v.TechnicalStatus == want {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("call %s after %s: technical_status=%q task_outcome=%q reason=%q, want %q",
				callID, callTimeout, v.TechnicalStatus, v.TaskOutcome, v.Details.OutcomeReasonCode, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// assertOnlyConfiguredRoute checks that the endpoint's simulator saw attempts
// only on the endpoint's route, and that the other simulator saw none. It logs
// the recorded protocol and event types for the report.
func assertOnlyConfiguredRoute(t *testing.T, cfg Config, c protocolCase) {
	t.Helper()
	sims := []struct{ name, base string }{{"realtime", cfg.RealtimeURL}, {"live", cfg.LiveURL}}
	for _, sim := range sims {
		obs, err := NewVoiceControl(cfg.httpClient(), sim.base, cfg.VoiceControlKey).Observations(context.Background())
		if err != nil {
			t.Fatalf("voice observations on %s sim: %v", sim.name, err)
		}
		if sim.name != c.simBase {
			if len(obs) != 0 {
				t.Fatalf("%s sim saw %d requests for %s; the other protocol's simulator must see none", sim.name, len(obs), c.name)
			}
			continue
		}
		if len(obs) == 0 {
			t.Fatalf("%s sim recorded no request for %s", sim.name, c.name)
		}
		for _, o := range obs {
			if o.Path != c.simPath {
				t.Fatalf("%s sim saw path %s for %s, want only %s", sim.name, o.Path, c.name, c.simPath)
			}
			t.Logf("%s sim: path=%s recorded_protocol=%s", sim.name, o.Path, o.Protocol)
		}
	}
}

// resetVoiceSims clears both simulators' connection records, so each case sees
// only its own attempts. A reset does not change any script.
func resetVoiceSims(t *testing.T, cfg Config) {
	t.Helper()
	for _, base := range []string{cfg.RealtimeURL, cfg.LiveURL} {
		if err := resetVoiceSim(cfg.httpClient(), base, cfg.VoiceControlKey); err != nil {
			t.Fatalf("reset voice sim %s: %v", base, err)
		}
	}
}
