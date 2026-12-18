package app

import (
	"net/http"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// TestChatGPTAccountCallFlowAndDisconnectFailure places real calls with a
// chatgpt live_ws profile over the signed webhooks and the media stream. The
// live adapter is the production dialer, so the owner's sign-in token crosses
// the wire to the fake provider, which accepts only a token the simulator
// issued.
//
// Before disconnect, the call shows bidirectional audio: session instructions
// come before caller audio, caller audio reaches the provider, and agent audio
// reaches the Telnyx stream. After disconnect the profile has no credential, so
// a new call is still queued but its setup fails with ai_dial_failed before any
// provider upgrade, with no bearer and no API key fallback.
func TestChatGPTAccountCallFlowAndDisconnectFailure(t *testing.T) {
	sim, err := chatgptsim.New()
	if err != nil {
		t.Fatal(err)
	}
	simBase := sim.Start()
	t.Cleanup(sim.Close)

	tel := newFakeTelnyx(t, "v3:ctl-cg", withUniqueControlIDs())
	ai := newFakeAI(t, realtime.ProtocolLive)
	ai.acceptBearer = sim.ValidAccessToken
	env := startChatGPTCallApp(t, simBase, tel, ai)

	// The owner places the call, so her telephony and ChatGPT profiles are the
	// ones selected. The telephony profile is created as her, not the admin.
	alice := createUser(t, env.admin, "alice")
	chatGPTSignIn(t, alice)
	createChatGPTProfile(t, alice, "Codex Live", ai.endpoint())
	aliceEnv := &callTestEnv{t: t, base: alice.base, client: alice.client, pubKey: env.pubKey}
	tpID := createTelephonyFixture(t, aliceEnv, alice.headers(true))

	// Call one, before disconnect: the sim-issued bearer is accepted, and audio
	// flows both ways.
	callID := queueChatGPTCall(t, alice, tpID, "cg-1")
	tel.waitDials(t, 1)
	ctl := tel.controlIDFor(t, callID)
	env.signedWebhook(callID, "call.initiated", "evt-cg-init-1", ctl)
	env.signedWebhook(callID, "call.answered", "evt-cg-ans-1", ctl)
	media, err := env.signedMediaDial(tel.streamURLFor(t, callID))
	if err != nil {
		t.Fatalf("media dial: %v", err)
	}
	defer func() { _ = media.Close() }()
	sendStart(t, media, ctl)
	sendMedia(t, media, "AAAAAAAAAAA=")

	got := waitEvents(t, ai, 2)
	if !strings.HasPrefix(got[0], aiEventInstructions+":") {
		t.Fatalf("first provider event = %q, want instructions", got[0])
	}
	if got[1] != aiEventAudio {
		t.Fatalf("second provider event = %q, want caller audio", got[1])
	}
	const agentChunk = "QUFBQUFBQUFBQQ=="
	ai.sendAgentAudio(t, agentChunk)
	assertStreamMediaPayload(t, media, paddedAgentPayload(t, agentChunk))
	if bearers := ai.bearersSeen(); len(bearers) != 1 || !sim.ValidAccessToken(bearers[0]) {
		t.Fatalf("upgrade bearers = %v, want one sim-issued token", bearers)
	}

	// Disconnect, then queue a new call. Creation does not resolve the AI
	// profile, so the call is queued. Its media setup is refused.
	status, body := disconnectOverREST(t, alice)
	if status != http.StatusOK {
		t.Fatalf("disconnect = %d %s", status, body)
	}
	before := len(ai.bearersSeen())
	failID := queueChatGPTCall(t, alice, tpID, "cg-2")
	tel.waitDials(t, 2)
	ctl2 := tel.controlIDFor(t, failID)
	env.signedWebhook(failID, "call.initiated", "evt-cg-init-2", ctl2)
	env.signedWebhook(failID, "call.answered", "evt-cg-ans-2", ctl2)
	media2, err := env.signedMediaDial(tel.streamURLFor(t, failID))
	if err != nil {
		t.Fatalf("media dial after disconnect: %v", err)
	}
	defer func() { _ = media2.Close() }()
	sendStart(t, media2, ctl2)

	// Setup fails with ai_dial_failed. The call ends locally with one hangup to
	// Telnyx, and the provider sees no upgrade with any bearer.
	waitForCallReason(t, env, alice.headers(false), failID, "ai_dial_failed")
	waitTechnicalStatus(t, env, alice.headers(false), failID, "ending")
	waitHangups(t, tel, 1)
	if got := tel.hangupsSeen(); got[0] != ctl2+"|"+legHangupCommandID(failID) {
		t.Fatalf("hangups = %v, want one for the failed call's leg %s", got, ctl2)
	}
	if n := len(ai.bearersSeen()) - before; n != 0 {
		t.Fatalf("provider saw %d upgrade(s) after disconnect, want none (no bearer, no api key fallback)", n)
	}
}

// startChatGPTCallApp boots the call app with the ChatGPT sign-in pointed at the
// simulator and the ChatGPT API base at the loopback live fake. The live adapter
// is the production dialer, so the owner's bearer is sent to the fake.
func startChatGPTCallApp(t *testing.T, simBase string, tel *fakeTelnyx, ai *fakeAI) *callTestEnv {
	t.Helper()
	return bootCallApp(t, tel, nil, quietLogger(), runOptions{
		TelnyxBaseURL:  tel.baseURL(),
		EndpointPolicy: realtime.EndpointPolicy{AllowPrivate: true},
		ChatGPT: chatgptOptions{
			Issuer:     simBase,
			APIBaseURL: ai.httpBase() + "/v1",
		},
	})
}

// queueChatGPTCall queues one call through REST as the session and returns its
// call id. The request is idempotent on key.
func queueChatGPTCall(t *testing.T, s *session, tpID, key string) string {
	t.Helper()
	status, _, body := sendJSON(t, s.client, http.MethodPost, s.base+"/api/v1/calls", map[string]any{
		"profile_id": tpID, "to": "+14155550111", "objective": "Confirm the appointment",
	}, withIdempotency(s.headers(true), key))
	if status != http.StatusAccepted {
		t.Fatalf("create call = %d %s", status, body)
	}
	id, _ := decodeObject(t, body)["call_id"].(string)
	if id == "" {
		t.Fatalf("no call_id: %s", body)
	}
	return id
}
