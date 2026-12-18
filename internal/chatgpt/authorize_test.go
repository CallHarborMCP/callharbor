package chatgpt_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
)

const testHost = "urn:uuid:11111111-2222-4333-8444-555555555555"

// newClient starts a fresh simulator and a client pointed at it. The client's
// issuer and API base both come from the simulator, over real loopback HTTP.
func newClient(t *testing.T) (*chatgpt.Client, *chatgptsim.Sim) {
	t.Helper()
	sim, err := chatgptsim.New()
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	base := sim.Start()
	t.Cleanup(sim.Close)
	c, err := chatgpt.New(chatgpt.Config{
		Issuer:     base,
		APIBaseURL: base + "/v1",
		HTTPClient: &http.Client{Timeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return c, sim
}

// A discovery document whose issuer differs from the configured one is refused
// as unavailable, before any sign-in is attempted.
func TestDiscoveryIssuerMismatchIsUnavailable(t *testing.T) {
	c, sim := newClient(t)
	sim.SetDiscoveryIssuer("https://evil.example.test")
	_, err := c.AuthURL(context.Background(), mustAttempt(t), chatgpt.AuthOptions{HostID: testHost})
	if !errors.Is(err, chatgpt.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

// Each required endpoint is checked separately. A document without it must not
// be used.
func TestDiscoveryMissingEndpointIsUnavailable(t *testing.T) {
	for _, field := range []string{"authorization_endpoint", "token_endpoint", "revocation_endpoint", "jwks_uri"} {
		t.Run(field, func(t *testing.T) {
			c, sim := newClient(t)
			sim.SetDiscoveryOmit(field)
			_, err := c.AuthURL(context.Background(), mustAttempt(t), chatgpt.AuthOptions{HostID: testHost})
			if !errors.Is(err, chatgpt.ErrUnavailable) {
				t.Fatalf("missing %s: err = %v, want ErrUnavailable", field, err)
			}
		})
	}
}

// mustAttempt returns a registration attempt for URL-only checks.
func mustAttempt(t *testing.T) chatgpt.Attempt {
	t.Helper()
	a, err := chatgpt.NewAttempt(chatgpt.DynamicClientID)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestFirstRegistrationAuthURLCarriesAgentHintOnly(t *testing.T) {
	c, _ := newClient(t)
	a, err := chatgpt.NewAttempt(chatgpt.DynamicClientID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.AuthURL(context.Background(), a, chatgpt.AuthOptions{HostID: testHost, IDTokenHint: "x", LoginHint: "y"})
	if err != nil {
		t.Fatalf("auth url: %v", err)
	}
	q := mustQuery(t, raw)
	if q.Get("client_id") != chatgpt.DynamicClientID || q.Get("agent_name_hint") != "CallHarbor" {
		t.Fatalf("registration params: client_id=%q agent_name_hint=%q", q.Get("client_id"), q.Get("agent_name_hint"))
	}
	if q.Has("id_token_hint") || q.Has("login_hint") {
		t.Fatalf("registration must not carry reauth hints")
	}
	if q.Get("resource") != chatgpt.Resource || q.Get("ext_agent_host_id") != testHost {
		t.Fatalf("resource or host id missing")
	}
	if q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" {
		t.Fatalf("PKCE or response type missing")
	}
	if q.Get("redirect_uri") != "http://127.0.0.1:1455/auth/callback" {
		t.Fatalf("redirect_uri = %q", q.Get("redirect_uri"))
	}
}

func TestReauthAuthURLCarriesHintsWithoutAgentName(t *testing.T) {
	c, _ := newClient(t)
	a, err := chatgpt.NewAttempt("oaiapp_issued")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.AuthURL(context.Background(), a, chatgpt.AuthOptions{HostID: testHost, IDTokenHint: "id.tok", LoginHint: "me@example.test"})
	if err != nil {
		t.Fatalf("auth url: %v", err)
	}
	q := mustQuery(t, raw)
	if q.Has("agent_name_hint") {
		t.Fatalf("reauth must not carry agent_name_hint")
	}
	if q.Get("id_token_hint") != "id.tok" || q.Get("login_hint") != "me@example.test" {
		t.Fatalf("reauth hints missing: %v", q)
	}
	if q.Get("client_id") != "oaiapp_issued" {
		t.Fatalf("client_id = %q", q.Get("client_id"))
	}
}

func TestNewHostIDIsUUIDv4URN(t *testing.T) {
	id, err := chatgpt.NewHostID()
	if err != nil {
		t.Fatal(err)
	}
	if len(id) != len("urn:uuid:")+36 || !strings.HasPrefix(id, "urn:uuid:") {
		t.Fatalf("host id shape: %q", id)
	}
	if id[len("urn:uuid:")+14] != '4' {
		t.Fatalf("not version 4: %q", id)
	}
}

func TestParseCallbackURLAcceptsExpectedShapeAndOtherPort(t *testing.T) {
	const redirect = "http://127.0.0.1:1455/auth/callback"
	cb, err := chatgpt.ParseCallbackURL("http://127.0.0.1:9999/auth/callback?code=abc&state=st&client_id=oaiapp_x&scope=openid", redirect)
	if err != nil {
		t.Fatalf("other port should be accepted: %v", err)
	}
	if cb.Code != "abc" || cb.State != "st" || cb.ClientID != "oaiapp_x" {
		t.Fatalf("callback = %+v", cb)
	}
}

func TestParseCallbackURLRejectsWrongShapes(t *testing.T) {
	const redirect = "http://127.0.0.1:1455/auth/callback"
	long := "http://127.0.0.1:1455/auth/callback?code=" + strings.Repeat("a", 5000)
	cases := map[string]string{
		"localhost host":   "http://localhost:1455/auth/callback?code=a&state=b",
		"wrong path":       "http://127.0.0.1:1455/callback?code=a&state=b",
		"fragment only":    "http://127.0.0.1:1455/auth/callback#code=a&state=b",
		"fragment present": "http://127.0.0.1:1455/auth/callback?code=a&state=b#frag",
		"https scheme":     "https://127.0.0.1:1455/auth/callback?code=a&state=b",
		"oversized":        long,
		"missing code":     "http://127.0.0.1:1455/auth/callback?state=b",
		"missing state":    "http://127.0.0.1:1455/auth/callback?code=a",
		"empty":            "",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := chatgpt.ParseCallbackURL(raw, redirect); err == nil {
				t.Fatalf("accepted %s", name)
			}
		})
	}
}

func TestParseCallbackURLReportsAccessDenied(t *testing.T) {
	const redirect = "http://127.0.0.1:1455/auth/callback"
	cb, err := chatgpt.ParseCallbackURL("http://127.0.0.1:1455/auth/callback?error=access_denied&state=st", redirect)
	if err == nil {
		t.Fatal("access_denied must be an error")
	}
	if cb.Error != "access_denied" || cb.State != "st" {
		t.Fatalf("callback = %+v", cb)
	}
}

// TestMissingClientIDRedirectLacksIssuedID checks the fault the contract needs
// the caller to refuse: a first registration whose callback carries no
// client_id. The client parses it, and the caller decides.
func TestMissingClientIDRedirectLacksIssuedID(t *testing.T) {
	c, sim := newClient(t)
	if err := sim.SetFault(chatgptsim.FaultMissingClientID); err != nil {
		t.Fatal(err)
	}
	a, err := chatgpt.NewAttempt(chatgpt.DynamicClientID)
	if err != nil {
		t.Fatal(err)
	}
	cb, err := chatgpt.ParseCallbackURL(signIn(t, c, a), "http://127.0.0.1:1455/auth/callback")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	if cb.ClientID != "" || cb.Code == "" {
		t.Fatalf("callback = %+v, want code without client_id", cb)
	}
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}
