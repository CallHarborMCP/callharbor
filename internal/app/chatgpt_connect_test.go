package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
	"github.com/CallHarborMCP/callharbor/internal/observability"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

// recordingDialer records each live dial and opens no socket. It refuses the
// session, so the probe fails closed. The profile it records is the exact
// bearer and endpoint the app would send to a provider.
type recordingDialer struct {
	mu       sync.Mutex
	profiles []realtime.Profile
}

func (d *recordingDialer) dial(_ context.Context, p realtime.Profile) (realtime.Session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.profiles = append(d.profiles, p)
	return nil, realtime.ErrProviderRejected
}

func (d *recordingDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.profiles)
}

func (d *recordingDialer) last(t *testing.T) realtime.Profile {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.profiles) == 0 {
		t.Fatal("no dial reached the live adapter")
	}
	return d.profiles[len(d.profiles)-1]
}

// startChatGPTApp boots the real app on plain HTTP with the given run options.
// The ChatGPT endpoints and any AI seams come from opts. The app is stopped in
// cleanup.
func startChatGPTApp(t *testing.T, opts runOptions) *callTestEnv {
	t.Helper()
	// Credentials are sealed with the master key. Without one the sign-in is
	// refused as unavailable, so the test sets the same test key the other app
	// tests use.
	t.Setenv(secrets.EnvKey, validKeyB64())
	cfg := testConfig(t)
	logger := observability.NewLogger(io.Discard, slog.LevelError)
	ln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, logger, ln, opts) }()
	// A private client, not http.DefaultClient: its shared transport would keep
	// connections across tests. Its idle connections are closed before the app
	// is cancelled, so shutdown never waits on a connection the client left open.
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{}}
	t.Cleanup(func() {
		client.CloseIdleConnections()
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
	waitForStatus(t, client, base+"/readyz", http.StatusOK)
	return &callTestEnv{t: t, base: base, client: client}
}

// chatGPTSignIn runs the paste-back sign-in over REST as the given session.
func chatGPTSignIn(t *testing.T, s *session) {
	t.Helper()
	status, _, body := sendJSON(t, s.client, http.MethodPost, s.base+"/api/v1/chatgpt-connection/authorize", map[string]any{}, s.headers(true))
	if status != http.StatusCreated {
		t.Fatalf("authorize = %d %s", status, body)
	}
	authURL, _ := decodeObject(t, body)["authorization_url"].(string)
	cb := browseAuthorize(t, authURL)
	status, _, body = sendJSON(t, s.client, http.MethodPost, s.base+"/api/v1/chatgpt-connection/callback",
		map[string]string{"callback_url": cb}, s.headers(true))
	if status != http.StatusOK {
		t.Fatalf("callback = %d %s", status, body)
	}
}

// browseAuthorize follows the provider authorize URL through the simulator and
// returns the callback URL the browser would be sent to. It stops at the
// redirect, so nothing contacts the redirect target.
func browseAuthorize(t *testing.T, authURL string) string {
	t.Helper()
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(authURL)
	if err != nil {
		t.Fatalf("authorize request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	loc, err := resp.Location()
	if err != nil {
		t.Fatalf("no redirect from authorize: %v", err)
	}
	return loc.String()
}

// createChatGPTProfile creates a chatgpt profile on the simulator's ws endpoint.
func createChatGPTProfile(t *testing.T, s *session, name, endpoint string) string {
	t.Helper()
	in := map[string]any{
		"name": name, "protocol": "live_ws", "endpoint_url": endpoint,
		"model": "gpt-voice", "voice": "alloy", "instructions": "Be brief.",
		"credential_source": "chatgpt", "model_source": "discovered",
	}
	status, _, body := sendJSON(t, s.client, http.MethodPost, s.base+"/api/v1/ai-profiles", in, s.headers(true))
	if status != http.StatusCreated {
		t.Fatalf("create chatgpt profile = %d %s", status, body)
	}
	id, _ := decodeObject(t, body)["id"].(string)
	if id == "" {
		t.Fatalf("no profile id: %s", body)
	}
	return id
}

// validateStatus runs the validate route and returns the status code and body.
func validateStatus(t *testing.T, s *session, id string) (int, []byte) {
	t.Helper()
	status, _, body := sendJSON(t, s.client, http.MethodPost, s.base+"/api/v1/ai-profiles/"+id+"/validate", nil, s.headers(true))
	return status, body
}

// TestChatGPTSignInValidateAndGrantRefusalOverREST runs the ChatGPT flow end to
// end through the real app: sign in over REST, create a chatgpt profile, and
// validate it. The live adapter must receive the sim-issued bearer and only
// that. A grant on the profile must be refused.
func TestChatGPTSignInValidateAndGrantRefusalOverREST(t *testing.T) {
	sim, err := chatgptsim.New()
	if err != nil {
		t.Fatal(err)
	}
	simBase := sim.Start()
	t.Cleanup(sim.Close)
	rec := &recordingDialer{}
	env := startChatGPTApp(t, runOptions{
		AIDialers: realtime.Dialers{realtime.ProtocolLive: rec.dial},
		ChatGPT: chatgptOptions{
			Issuer:      simBase,
			APIBaseURL:  simBase + "/v1",
			RedirectURI: "http://127.0.0.1:1455/auth/callback",
		},
	})

	admin := setupAdmin(t, env.client, env.base)
	alice := createUser(t, admin, "alice")

	chatGPTSignIn(t, alice)

	statusBody, err := getJSON(t, env.client, env.base+"/api/v1/chatgpt-connection", alice)
	if err != nil {
		t.Fatal(err)
	}
	if statusBody["status"] != "connected" {
		t.Fatalf("status = %v, want connected", statusBody["status"])
	}

	id := createChatGPTProfile(t, alice, "Codex Live", "ws"+simBase[len("http"):]+"/v1/live")

	code, body := validateStatus(t, alice, id)
	if code != http.StatusOK {
		t.Fatalf("validate = %d %s", code, body)
	}
	// The recording dialer refuses the session, so the probe must fail closed
	// as provider_rejected. A verified result would mean the dialer was not used.
	var res struct {
		Status string `json:"connectivity_status"`
		Reason string `json:"connectivity_reason"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "failed" || res.Reason != "provider_rejected" {
		t.Fatalf("validate result = %s/%s, want failed/provider_rejected: %s", res.Status, res.Reason, body)
	}
	if rec.count() != 1 {
		t.Fatalf("live dials = %d, want exactly one", rec.count())
	}
	got := rec.last(t)
	if !sim.ValidAccessToken(got.APIKey) {
		t.Fatalf("the live adapter bearer is not the sim-issued access token")
	}
	if got.Endpoint != "ws"+simBase[len("http"):]+"/v1/live" {
		t.Fatalf("live endpoint = %q, want the configured chatgpt host", got.Endpoint)
	}

	// A grant on a chatgpt profile is refused at the route. Grants are issued by
	// the profile's owner, so the owner-admin creates the profile and tries to
	// grant it to bob. The grant must be refused and nothing stored.
	adminID := createChatGPTProfile(t, admin, "Admin Codex", "ws"+simBase[len("http"):]+"/v1/live")
	createUser(t, admin, "bob")
	bobID := userIDOverAPI(t, admin, "bob")
	status, _, gb := sendJSON(t, admin.client, http.MethodPut,
		admin.base+"/api/v1/ai-profiles/"+adminID+"/grants/"+bobID, nil, admin.headers(true))
	if status != http.StatusBadRequest {
		t.Fatalf("grant on chatgpt profile = %d %s, want 400", status, gb)
	}
}

// getJSON reads a JSON object from an authenticated GET.
func getJSON(t *testing.T, c *http.Client, target string, s *session) (map[string]any, error) {
	t.Helper()
	status, _, body := send(t, c, http.MethodGet, target, nil, s.headers(false))
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d %s", target, status, body)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// userIDOverAPI returns a user's id from the admin users list.
func userIDOverAPI(t *testing.T, admin *session, username string) string {
	t.Helper()
	status, _, body := send(t, admin.client, http.MethodGet, admin.base+"/api/users", nil, admin.headers(false))
	if status != http.StatusOK {
		t.Fatalf("list users = %d %s", status, body)
	}
	var list struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"users"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	for _, u := range list.Users {
		if u.Username == username {
			return u.ID
		}
	}
	t.Fatalf("user %q not found", username)
	return ""
}
