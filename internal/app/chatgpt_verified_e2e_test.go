package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
	"github.com/CallHarborMCP/callharbor/internal/observability"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

// startChatGPTVerifiedApp boots the real app. The ChatGPT issuer is the
// simulator, and the ChatGPT API base is the loopback live fake's host, so a
// chatgpt profile's endpoint can name the fake. The live adapter is the
// production dialer, so the bearer crosses the wire to the fake.
func startChatGPTVerifiedApp(t *testing.T, sim *chatgptsim.Sim, simBase string, ai *fakeAI) *callTestEnv {
	t.Helper()
	t.Setenv(secrets.EnvKey, validKeyB64())
	cfg := testConfig(t)
	logger := observability.NewLogger(io.Discard, slog.LevelError)
	ln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	opts := runOptions{
		EndpointPolicy: realtime.EndpointPolicy{AllowPrivate: true},
		ChatGPT: chatgptOptions{
			Issuer:      simBase,
			APIBaseURL:  ai.httpBase() + "/v1",
			RedirectURI: "http://127.0.0.1:1455/auth/callback",
		},
	}
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, logger, ln, opts) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("run = %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("run did not return after cancel")
		}
	})
	base := "http://" + ln.Addr().String()
	waitForStatus(t, http.DefaultClient, base+"/readyz", http.StatusOK)
	return &callTestEnv{t: t, base: base, client: http.DefaultClient}
}

// httpBase is the fake's http:// origin. The ChatGPT endpoint rule takes the
// host and scheme from the API base, so the profile endpoint is built from it.
func (f *fakeAI) httpBase() string { return f.srv.URL }

// TestChatGPTLiveProfileVerifiesOverProductionDialer is the end-to-end check
// that a chatgpt live_ws profile validates as verified. The production live
// dialer sends the sign-in's access token as the Authorization bearer. The fake
// accepts only a token the simulator reports as valid, so a verified result
// means the owner's real sign-in token was used.
//
// It then covers two more cases: after the token expires and a refresh runs, the
// fake receives the new token, and after disconnect validation reports
// chatgpt_not_connected with no dial.
func TestChatGPTLiveProfileVerifiesOverProductionDialer(t *testing.T) {
	sim, err := chatgptsim.New()
	if err != nil {
		t.Fatal(err)
	}
	simBase := sim.Start()
	t.Cleanup(sim.Close)
	// Short tokens: every token is inside the refresh skew from the start, so the
	// refresh after expiry happens through the normal validate path.
	sim.SetAccessTTL(time.Minute)

	ai := newFakeAI(t, realtime.ProtocolLive)
	ai.acceptBearer = sim.ValidAccessToken

	env := startChatGPTVerifiedApp(t, sim, simBase, ai)
	admin := setupAdmin(t, env.client, env.base)
	// A user-owned profile on loopback is endpoint_blocked under the default
	// administrators policy (TestAIValidatePrivatePolicyByOwner). The fake is
	// loopback, so the installation is set to all_users, as the call tests do.
	setEndpointPolicy(t, env, admin.headers(true), "all_users")
	alice := createUser(t, admin, "alice")
	chatGPTSignIn(t, alice)

	id := createChatGPTProfile(t, alice, "Codex Live", ai.endpoint())

	// 1. The first validate verifies with the sim-issued token.
	first := validateResult(t, alice, id)
	if first.Status != "verified" {
		t.Fatalf("first validate = %s/%s, want verified", first.Status, first.Reason)
	}
	firstTok := onlyBearer(t, ai)
	if !sim.ValidAccessToken(firstTok) {
		t.Fatalf("bearer at upgrade is not a sim-issued valid token")
	}

	// 2. Expire the token. The next validate must refresh, and the fake must
	// receive the new token, not the expired one.
	sim.ExpireAccessTokens()
	second := validateResult(t, alice, id)
	if second.Status != "verified" {
		t.Fatalf("post-refresh validate = %s/%s, want verified", second.Status, second.Reason)
	}
	seen := ai.bearersSeen()
	if len(seen) < 2 {
		t.Fatalf("bearers seen = %d, want at least 2", len(seen))
	}
	newTok := seen[len(seen)-1]
	if newTok == firstTok {
		t.Fatalf("bearer after refresh is the expired token")
	}
	if !sim.ValidAccessToken(newTok) {
		t.Fatalf("bearer after refresh is not a valid sim-issued token")
	}

	// 3. Disconnect. Validation must then report chatgpt_not_connected, and the
	// fake must see no new dial.
	beforeDisconnect := len(ai.bearersSeen())
	status, body := disconnectOverREST(t, alice)
	if status != http.StatusOK {
		t.Fatalf("disconnect = %d %s", status, body)
	}
	gone := validateResult(t, alice, id)
	if gone.Status != "failed" || gone.Reason != "chatgpt_not_connected" {
		t.Fatalf("validate after disconnect = %s/%s, want failed/chatgpt_not_connected", gone.Status, gone.Reason)
	}
	if got := len(ai.bearersSeen()); got != beforeDisconnect {
		t.Fatalf("upgrades after disconnect = %d, want %d (no dial)", got, beforeDisconnect)
	}
}

// validateResult is the connectivity fields the validate route returns.
type validateResultView struct {
	Status string `json:"connectivity_status"`
	Reason string `json:"connectivity_reason"`
}

// validateResult runs the validate route and decodes the connectivity result.
func validateResult(t *testing.T, s *session, id string) validateResultView {
	t.Helper()
	code, body := validateStatus(t, s, id)
	if code != http.StatusOK {
		t.Fatalf("validate = %d %s", code, body)
	}
	var v validateResultView
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// onlyBearer returns the first bearer presented at upgrade, failing if none.
func onlyBearer(t *testing.T, ai *fakeAI) string {
	t.Helper()
	seen := ai.bearersSeen()
	if len(seen) == 0 {
		t.Fatal("no upgrade reached the fake")
	}
	return seen[0]
}

// disconnectOverREST calls DELETE on the connection route with the session's
// CSRF header.
func disconnectOverREST(t *testing.T, s *session) (int, []byte) {
	t.Helper()
	status, _, body := send(t, s.client, http.MethodDelete, s.base+"/api/v1/chatgpt-connection", nil, s.headers(true))
	return status, body
}
