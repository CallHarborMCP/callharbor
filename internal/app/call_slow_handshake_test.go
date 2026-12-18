package app

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// slowHandshakeHold is how long the fake AI holds its setup reply. It is well
// above the 5 s bar for issue #232, and below the default 10 s handshake timeout,
// so the call fails only if the media path stalls, not if the handshake times
// out.
const slowHandshakeHold = 6 * time.Second

// TestSlowAIHandshakeKeepsMediaResponsive holds the AI setup reply for about 6 s
// while the caller's media keeps streaming. The media socket must keep answering
// pings the whole time, and caller audio sent during the hold must reach the AI
// after it, in order before later audio. Agent audio must then reach the stream.
// The test runs for both protocols.
func TestSlowAIHandshakeKeepsMediaResponsive(t *testing.T) {
	for _, protocol := range aiFlowProtocols {
		t.Run(string(protocol), func(t *testing.T) {
			tel := newFakeTelnyx(t, "v3:ctl-slow")
			ai := newFakeAI(t, protocol)
			ai.setSetupReplyDelay(slowHandshakeHold)
			env := startCallApp(t, tel, nil)
			h := env.admin.headers(true)

			tpID := createTelephonyFixture(t, env, h)
			createAIFixture(t, env, h, protocol, ai.endpoint())

			status, _, body := sendJSON(t, env.client, http.MethodPost, env.base+"/api/v1/calls", map[string]any{
				"profile_id": tpID, "to": "+14155550111", "objective": "Confirm the appointment",
			}, withIdempotency(h, "slow-handshake-1"))
			if status != http.StatusAccepted {
				t.Fatalf("create call = %d %s", status, body)
			}
			callID, _ := decodeObject(t, body)["call_id"].(string)
			if callID == "" {
				t.Fatalf("no call_id: %s", body)
			}
			tel.waitDials(t, 1)
			env.signedWebhook(callID, "call.initiated", "evt-slow-init", "v3:ctl-slow")
			env.signedWebhook(callID, "call.answered", "evt-slow-ans", "v3:ctl-slow")

			mediaConn, err := env.signedMediaDial(env.dialedStreamURL())
			if err != nil {
				t.Fatalf("media dial: %v", err)
			}
			defer func() { _ = mediaConn.Close() }()
			sendStart(t, mediaConn, "v3:ctl-slow")

			// Stream caller audio every 20 ms and ping the media socket while the
			// handshake is held. Each ping must complete promptly: a frame loop
			// blocked on setup would delay the pong past the bound.
			const (
				frameEvery = 20 * time.Millisecond
				pingBound  = time.Second
				payload    = "AAAAAAAAAAA="
			)
			start := time.Now()
			ticker := time.NewTicker(frameEvery)
			defer ticker.Stop()
			for time.Since(start) < slowHandshakeHold {
				<-ticker.C
				sendMedia(t, mediaConn, payload)
				pingCtx, cancel := context.WithTimeout(context.Background(), pingBound)
				err := mediaConn.Ping(pingCtx)
				cancel()
				if err != nil {
					t.Fatalf("media socket unresponsive at %v during the AI handshake: %v", time.Since(start), err)
				}
			}

			// Setup is released by now. The provider must see instructions first,
			// then the caller audio sent during the hold.
			got := waitEvents(t, ai, 2)
			if !strings.HasPrefix(got[0], aiEventInstructions+":") {
				t.Fatalf("first provider event = %q, want instructions", got[0])
			}
			if got[1] != aiEventAudio {
				t.Fatalf("second provider event = %q, want caller audio after setup", got[1])
			}

			// Agent audio reaches the stream once setup has completed.
			const agentChunk = "QUFBQUFBQUFBQQ=="
			ai.sendAgentAudio(t, agentChunk)
			assertStreamMediaPayload(t, mediaConn, paddedAgentPayload(t, agentChunk))
		})
	}
}
