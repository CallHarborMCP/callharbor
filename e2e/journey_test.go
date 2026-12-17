//go:build e2e

package e2e

import (
	"context"
	"os"
	"testing"
	"time"
)

// journeyModes are the two AI protocols scenario 1 runs. The strings are the
// API protocol names; the voice simulator labels its connections separately.
var journeyModes = []string{"realtime_ws", "live_ws"}

// simLabel maps an API protocol name onto the voice simulator's connection label.
func simLabel(protocol string) string {
	if protocol == "live_ws" {
		return "live"
	}
	return "realtime"
}

// voiceBase is the control base URL of the simulator that serves a protocol.
func voiceBase(cfg Config, protocol string) string {
	if protocol == "live_ws" {
		return cfg.LiveURL
	}
	return cfg.RealtimeURL
}

// simEndpoint is the AI profile endpoint for a protocol: the WebSocket URL the
// app dials on the internal network, which the probe validated for each mode.
func simEndpoint(protocol string) string {
	if protocol == "live_ws" {
		return "wss://live-sim/v1/live/sessions"
	}
	return "wss://realtime-sim/v1/realtime"
}

// TestJourney is design scenario 1, run once per AI protocol. Each subtest is
// self-contained: it sets up its own users, profiles and call. Phase selection
// and the post-restart checks live in the recovery tests.
func TestJourney(t *testing.T) {
	requirePhase(t, phaseMain)
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	// Setup is once per run: the first admin can only be created once, and
	// the profiles and the call belong to the one plain user below.
	ensureAdmin(t, cfg)
	admin := loginAdmin(t, cfg)
	createUser(t, admin, journeyUser)
	user := loginUser(t, cfg, journeyUser)
	optInRecording(t, user)
	registerRunUser(user)

	webhookSigner, err := LoadSigner(cfg.WebhookKeyFile)
	if err != nil {
		t.Fatalf("webhook signer: %v", err)
	}
	webhookPub := readPublicFile(t, "telnyx-webhook.pub")
	telephonyID := setupTelephony(t, user, webhookPub)

	// The handoff carries ids only. Phase recovery reads the journey calls and
	// profiles from it after callharbor restarts.
	h := Handoff{UserName: journeyUser, TelephonyID: telephonyID, CallIDs: map[string]string{}}
	for _, protocol := range journeyModes {
		t.Run(protocol, func(t *testing.T) {
			aiID, callID := runJourney(t, cfg, user, protocol, telephonyID, webhookSigner)
			if protocol == "realtime_ws" {
				h.RealtimeAI = aiID
			} else {
				h.LiveAI = aiID
			}
			h.CallIDs[protocol] = callID
		})
	}
	if err := WriteHandoff(cfg.StateDir, h); err != nil {
		t.Fatalf("write handoff: %v", err)
	}
}

// journeyUser is the plain user who owns the profiles and every call.
const journeyUser = "journey-user"

// runJourney performs scenario 1 for one protocol: AI profile, OAuth grant,
// make_call, then the signed call flow and every post-call check.
func runJourney(t *testing.T, cfg Config, user *Session, protocol, telephonyID string, signer *Signer) (aiID, callID string) {
	t.Helper()
	return runJourneyBounded(t, cfg, user, protocol, telephonyID, signer, 2000)
}

// runJourneyBounded is runJourney with an explicit barge-in sanity bound in
// ms. TestPerf passes 0, which disables the bound: performance is reported, not
// asserted. The main journey always passes 2000.
func runJourneyBounded(t *testing.T, cfg Config, user *Session, protocol, telephonyID string, signer *Signer, bargeBoundMS int64) (aiID, callID string) {
	t.Helper()
	aiID = setupAIProfile(t, user, cfg, protocol, simEndpoint(protocol))
	setDefaultAIProfile(t, user, aiID)

	clientID := registerClient(t, cfg, cfg.BaseURL+callbackPath)
	token := oauthGrant(t, cfg, user, clientID, cfg.BaseURL+callbackPath)
	mcp := mcpSession(t, cfg, token)

	// Baseline first: the AI profile validation has already run, so the
	// connection indexes this call creates all sit above the baseline.
	run := newJourneyRun(t, cfg, protocol, signer)
	run.bargeBoundMS = bargeBoundMS
	run.callID = makeCall(t, mcp, telephonyID, "journey-"+protocol)

	run.dialAndAnswer()
	// The app opens the provider session once caller audio starts flowing, so
	// the caller audio is sent first and the connection is awaited after it.
	// The caller speaks audibly, so the remote channel carries energy.
	run.pacedCallerAudio(25, loudPayload())
	conn := run.waitOurConn("voice connection for "+protocol, func(c VoiceConn) bool { return c.Open })
	assertVoiceConnProtocol(t, conn, protocol)
	assertInstructionsCarryBrief(t, instructionsOf(conn))
	assertNoTranscriptionSeen(t, conn)

	conn = run.awaitCallerAudioAtSim(conn.Index)
	if conn.AudioBytes <= 0 {
		t.Fatalf("voice sim counted no caller audio bytes: %d", conn.AudioBytes)
	}

	// The caller's quiet gap comes before the agent speaks. It runs longer than
	// the VAD hangover, so the local detector emits SpeechEnd and the next loud
	// burst is a new onset. This matches the recording reference's order.
	run.callerGap()

	// Agent speaks: 30 chunks (600 ms of playout) are queued. Only the first 10
	// are awaited on the stream, so the barge can cut the rest while audible.
	// The prefix must be byte-identical on the Telnyx stream.
	agent := run.agentSpeaks(conn, 0, 30)
	run.awaitAgentBytes(agent[:10*agentChunkBytes])
	// Chunks 10..29 are the queued tail the barge can cut; each is a 160-byte
	// payload that must not reappear after clear.
	for i := 10; i < 30; i++ {
		run.cutChunks = append(run.cutChunks, agent[i*agentChunkBytes:(i+1)*agentChunkBytes])
	}
	run.agentTranscript(conn, "Your appointment is confirmed.")
	run.agentTurnDone(conn, "Your appointment is confirmed.")

	// The barge lands about 300 ms into that playout. The cut is observed on
	// the Telnyx stream and, for realtime, at the sim.
	run.bargeAfterPlayout(conn.Index)
	run.barge(conn.Index)
	// The provider replies again after the caller's end edge. That reply must
	// play byte-exact after the cut (coherent continuation).
	run.continuation(conn)

	// The callee confirms the booking. Realtime answers the out-of-band
	// transcription request as the provider would. Live sends its input
	// transcript deltas. The outcome check quotes these exact words.
	const calleeWords = "Your table for two is booked for 7pm."
	if protocol == "realtime_ws" {
		run.pushCallerTranscriptItem(conn, "item_caller_1", calleeWords)
		run.reportOutcome(user, conn, `{"outcome":"success","reason":"confirmed","criteria":[{"index":1,"met":true,"evidence_quote":"table for two is booked"}],"constraints":[{"index":1,"respected":true}]}`)
	} else {
		run.liveCallerTranscript(conn, calleeWords)
	}

	// Closing the media stream ends the media run, which writes the transcript
	// finalized summary. The signed hangup then moves the call to ended. Only
	// after both does the outcome evaluate without the 2-minute grace.
	run.closeMedia()
	run.hangup()
	ended := run.waitEnded(mcp)
	run.assertOutcome(ended)

	turns := run.waitTurns(mcp)
	assertTwoPartyTurns(t, turns)
	run.assertCutTurnPlayed(turns, "Your appointment is confirmed.")
	// The cut signalling counts are checked again at the end of the call, after the
	// continuation, so a late duplicate thinking.append or truncate is caught.
	run.assertCutSignalCounts(conn.Index)
	// The media window runs from the first caller frame to the hangup.
	assertTimingWithinMedia(t, turns, time.Since(run.mediaStart).Milliseconds())

	// Caller direction: the PCMU the sut sent must reach the provider intact.
	assertCallerDuplex(t, run.sentFrames, callerAppendFrames(t, run.connState(conn.Index)))

	// Recording: metadata first, then the WAV bytes over REST.
	assertRecordingMeta(t, waitRecordingFinalized(t, user, run.callID))
	wav := recordingAudio(t, cfg, user, run.callID)
	w := assertWAV(t, wav, 8000)
	assertEnergyBothChannels(t, w)

	// Telnyx must have seen only expected requests, and the voice connection
	// must be closed. Live shows its close handshake.
	st, err := run.tel.State(context.Background())
	if err != nil {
		t.Fatalf("telnyx state: %v", err)
	}
	assertTelnyxClean(t, st)
	pollUntil(t, "voice connection closed", callTimeout, func() bool {
		return !run.connState(conn.Index).Open
	})
	if protocol == "live_ws" {
		if len(messagesOf(run.connState(conn.Index), "session.close")) == 0 {
			t.Fatal("live connection closed without a session.close")
		}
	}
	dialFor(t, run.tel, run.callID) // dial still recorded after the call

	// No transcription may be seen at any point, including after the call. The
	// out-of-band requests come after the handshake check, so this runs last.
	assertNoTranscriptionSeen(t, run.connState(conn.Index))
	t.Logf("call %s ended %s with outcome %s", run.callID, ended.TechnicalStatus, ended.TaskOutcome)
	return aiID, run.callID
}

// readPublicFile reads a public file from the secrets volume. Only the
// certificate and the webhook public key are public; they are not secrets.
func readPublicFile(t *testing.T, name string) string {
	t.Helper()
	v, err := readKey("/run/secrets/" + name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return v
}
