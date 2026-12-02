//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

// mcpURL is the MCP resource identifier the client must send.
func (c Config) mcpURL() string { return c.BaseURL + mcpPath }

// registerClient performs dynamic client registration for a public PKCE client.
func registerClient(t *testing.T, cfg Config, redirect string) string {
	t.Helper()
	s := newSession(t, cfg)
	status, body := s.do(http.MethodPost, "/oauth/register", "", map[string]any{
		"client_name":                "e2e",
		"redirect_uris":              []string{redirect},
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	})
	expectStatus(t, "register", status, http.StatusCreated, body)
	return objectID(t, body, "client_id")
}

// oauthGrant runs the PKCE authorization for user: authorize, consent view,
// approval, then token exchange. It returns the access token.
func oauthGrant(t *testing.T, cfg Config, user *Session, clientID, redirect string) string {
	t.Helper()
	verifier := oauth2.GenerateVerifier()
	conf := &oauth2.Config{
		ClientID:    clientID,
		RedirectURL: redirect,
		Scopes:      []string{"mcp:read", "mcp:call"},
		Endpoint: oauth2.Endpoint{
			AuthURL:   cfg.BaseURL + "/oauth/authorize",
			TokenURL:  cfg.BaseURL + "/oauth/token",
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
	reqID := authorizeRequestID(t, cfg, conf, verifier)
	consentView(t, user, reqID)
	back := decideConsent(t, user, reqID)
	return exchangeCode(t, cfg, conf, verifier, back).AccessToken
}

// authorizeRequestID sends the browser to /oauth/authorize and returns the
// consent request id from the redirect to /oauth/consent.
func authorizeRequestID(t *testing.T, cfg Config, conf *oauth2.Config, verifier string) string {
	t.Helper()
	target := conf.AuthCodeURL(oauthState,
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("resource", cfg.mcpURL()))
	s := newSession(t, cfg)
	status, hdr, body := s.raw(http.MethodGet, target)
	expectStatus(t, "authorize", status, http.StatusFound, body)
	loc, err := url.Parse(hdr.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Path != "/oauth/consent" {
		t.Fatalf("authorize redirected to %s, want /oauth/consent", loc.String())
	}
	id := loc.Query().Get("request")
	if id == "" {
		t.Fatal("consent redirect carries no request id")
	}
	return id
}

// consentView reads the consent screen data as the signed-in user.
func consentView(t *testing.T, user *Session, reqID string) {
	t.Helper()
	status, body := user.Call(http.MethodGet, "/api/oauth/requests/"+reqID, nil)
	expectStatus(t, "consent view", status, http.StatusOK, body)
}

// decideConsent approves the request and returns the redirect the client follows.
func decideConsent(t *testing.T, user *Session, reqID string) *url.URL {
	t.Helper()
	status, body := user.Call(http.MethodPost, "/api/oauth/requests/"+reqID+"/decision",
		map[string]bool{"approve": true})
	expectStatus(t, "decision", status, http.StatusOK, body)
	raw := objectID(t, body, "redirect_url")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// exchangeCode checks the redirect's state, iss and code, then redeems the code
// with the PKCE verifier and resource.
func exchangeCode(t *testing.T, cfg Config, conf *oauth2.Config, verifier string, back *url.URL) *oauth2.Token {
	t.Helper()
	if got := back.Scheme + "://" + back.Host + back.Path; got != conf.RedirectURL {
		t.Fatalf("redirect target = %s, want %s", got, conf.RedirectURL)
	}
	q := back.Query()
	if q.Get("state") != oauthState {
		t.Fatalf("state = %q", q.Get("state"))
	}
	if q.Get("iss") != cfg.BaseURL {
		t.Fatalf("iss = %q, want %q", q.Get("iss"), cfg.BaseURL)
	}
	code := q.Get("code")
	if code == "" {
		t.Fatal("redirect carries no code")
	}
	hc := cfg.httpClient()
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, hc)
	tok, err := conf.Exchange(ctx, code,
		oauth2.VerifierOption(verifier),
		oauth2.SetAuthURLParam("resource", cfg.mcpURL()))
	if err != nil {
		t.Fatalf("token exchange: %v", err)
	}
	return tok
}

// bearerRoundTripper adds the bearer token to every MCP request.
type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (b bearerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

// mcpSession connects the go-sdk Streamable HTTP client to /mcp with token.
func mcpSession(t *testing.T, cfg Config, token string) *mcp.ClientSession {
	t.Helper()
	hc := cfg.httpClient()
	hc.Transport = bearerRoundTripper{token: token, base: hc.Transport}
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil)
	sess, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   cfg.mcpURL(),
		HTTPClient: hc,
		MaxRetries: 0,
	}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}
