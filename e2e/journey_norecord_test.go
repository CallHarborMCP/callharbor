//go:build e2e

package e2e

import (
	"net/http"
	"os"
	"testing"
)

// TestJourneyNoRecord is the matrix gap for record:false. The journey user has
// opted in to recording, so the only thing that can stop a recording here is
// the per-call request. The call places with record:false, runs a short
// realtime flow, and must end with no recording.
//
// The API contract (.agents/API_CONTRACT.md, make_call) says record is a
// request that never enables recording on its own, and that omission or false
// means no recording. The recording endpoint refuses a call with no recording
// as not_found (service.CodeNotFound, reason no_recording), which the HTTP
// layer answers with 404. The assertions pin that status and the MCP
// recording_available flag.
func TestJourneyNoRecord(t *testing.T) {
	requirePhase(t, phaseMain)
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ensureAdmin(t, cfg)
	admin := loginAdmin(t, cfg)
	createUser(t, admin, "norecord-user")
	user := loginUser(t, cfg, "norecord-user")
	optInRecording(t, user)
	registerRunUser(user)

	signer, err := LoadSigner(cfg.WebhookKeyFile)
	if err != nil {
		t.Fatalf("webhook signer: %v", err)
	}
	telephonyID := setupTelephony(t, user, readPublicFile(t, "telnyx-webhook.pub"))
	aiID := setupAIProfile(t, user, cfg, "realtime_ws", simEndpoint("realtime_ws"))
	setDefaultAIProfile(t, user, aiID)

	clientID := registerClient(t, cfg, cfg.BaseURL+callbackPath)
	token := oauthGrant(t, cfg, user, clientID, cfg.BaseURL+callbackPath)
	mcp := mcpSession(t, cfg, token)

	run := newJourneyRun(t, cfg, "realtime_ws", signer)
	run.callID = makeCallRecord(t, mcp, telephonyID, calleeNumber, "norecord-realtime",
		"Confirm the appointment", "No-recording check.", false)
	run.dialAndAnswer()
	run.pacedCallerAudio(25, loudPayload())
	conn := run.waitOurConn("voice connection for the no-record call", func(c VoiceConn) bool { return c.Open })
	run.awaitCallerAudioAtSim(conn.Index)
	run.closeMedia()
	run.hangup()
	v := run.waitEnded(mcp)
	if v.RecordingAvailable {
		t.Fatalf("get_call recording_available = true for a record:false call")
	}

	// The recording endpoint refuses a call that has no recording. The status
	// is the one the handler returns for no_recording: 404 not_found.
	status, body := user.Call(http.MethodGet, "/api/v1/calls/"+run.callID+"/recording", nil)
	expectStatus(t, "recording of a record:false call", status, http.StatusNotFound, body)
	status, body = user.Call(http.MethodGet, "/api/v1/calls/"+run.callID+"/recording/audio", nil)
	expectStatus(t, "recording audio of a record:false call", status, http.StatusNotFound, body)
}
