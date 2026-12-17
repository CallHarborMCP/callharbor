//go:build e2e

package e2e

import (
	"os"
	"testing"
)

// TestJourneyOutcomeRefused is the structured-outcome failure case, ported from
// internal/app TestOutcomeRefusalIsFailed. The callee refuses, the model reports
// a failed outcome with an unmet criterion, and the call must record exactly
// task_outcome "failed" with reason callee_refused. Realtime only: live has no
// assessment and records unknown, which the Journey already pins.
func TestJourneyOutcomeRefused(t *testing.T) {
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
	user, telID := telephonyUser(t, cfg, admin, "outcome-refused")
	aiID := setupAIProfile(t, user, cfg, "realtime_ws", simEndpoint("realtime_ws"))
	setDefaultAIProfile(t, user, aiID)

	clientID := registerClient(t, cfg, cfg.BaseURL+callbackPath)
	token := oauthGrant(t, cfg, user, clientID, cfg.BaseURL+callbackPath)
	mcp := mcpSession(t, cfg, token)

	run := newJourneyRun(t, cfg, "realtime_ws", signer)
	run.callID = makeCallTo(t, mcp, telID, calleeNumber, "outcome-refused-1",
		"Confirm the appointment", "Refusal outcome check.")
	run.dialAndAnswer()
	run.pacedCallerAudio(25, loudPayload())
	conn := run.waitOurConn("voice connection for the refusal call", func(c VoiceConn) bool { return c.Open })
	run.awaitCallerAudioAtSim(conn.Index)

	// The callee refuses. The model reports the outcome through the same
	// function call the success path uses, with an unmet criterion.
	const refusal = "Sorry, we are fully booked and cannot take a table for two."
	run.pushCallerTranscriptItem(conn, "item_caller_refuse", refusal)
	run.reportOutcome(user, conn, `{"outcome":"failed","reason":"callee_refused","criteria":[{"index":1,"met":false,"evidence_quote":"cannot take a table for two"}],"constraints":[]}`)

	run.closeMedia()
	run.hangup()
	v := run.waitEnded(mcp)
	if v.TaskOutcome != "failed" {
		t.Fatalf("task_outcome = %q, want failed", v.TaskOutcome)
	}
	if v.TechnicalStatus != "ended" {
		t.Fatalf("technical_status = %q, want ended", v.TechnicalStatus)
	}
	// The reason is pinned in the task assessment, as the app test does; the
	// outcome reason code field is not the carrier for a failed claim.
	if v.Details.TaskAssessment == nil || !contains(v.Details.TaskAssessment.ReasonCodes, "callee_refused") {
		t.Fatalf("task assessment lacks callee_refused: %+v", v.Details.TaskAssessment)
	}
}
