package chatgptconn

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

const (
	httpAdminPassword = "correct horse battery"
	httpUserPassword  = "staple battery horse"
	httpClientIP      = "203.0.113.30"
)

// connHTTP serves the ChatGPT routes over a real service, the real identity
// session handling and the loopback simulator. alice is the signed-in owner.
type connHTTP struct {
	t     *testing.T
	f     *fixture
	mux   *http.ServeMux
	alice *http.Cookie
	csrf  string
}

func newConnHTTP(t *testing.T) *connHTTP {
	t.Helper()
	// newBareFixture has no seeded owner, so identity setup can create the
	// first administrator, and the owner is a real user with a real session.
	f := newBareFixture(t)
	ctx := f.ctx
	idSvc, err := identity.NewService(f.store, f.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := idSvc.Setup(ctx, "root", httpAdminPassword); err != nil {
		t.Fatal(err)
	}
	rootRes, err := idSvc.Login(ctx, "root", httpAdminPassword, httpClientIP)
	if err != nil {
		t.Fatal(err)
	}
	rootP, err := idSvc.Authenticate(ctx, rootRes.Token)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := idSvc.CreateUser(ctx, rootP, "alice", httpUserPassword, "user")
	if err != nil {
		t.Fatal(err)
	}
	f.owner = alice.ID
	aliceRes, err := idSvc.Login(ctx, "alice", httpUserPassword, httpClientIP)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(identity.NewHandler(idSvc), f.svc, slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	for pattern, fn := range h.V1Handlers() {
		mux.HandleFunc(pattern, fn)
	}
	return &connHTTP{
		t: t, f: f, mux: mux,
		alice: &http.Cookie{Name: identity.SessionCookieName, Value: aliceRes.Token},
		csrf:  aliceRes.CSRFToken,
	}
}

// raw sends one request. ct is the Content-Type; csrf is the CSRF header value.
func (c *connHTTP) raw(method, path, body, ct string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	c.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	req.RemoteAddr = httpClientIP + ":5555"
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set(identity.CSRFHeader, csrf)
	}
	rec := httptest.NewRecorder()
	c.mux.ServeHTTP(rec, req)
	return rec
}

// get is an authenticated read.
func (c *connHTTP) get(path string) *httptest.ResponseRecorder {
	return c.raw(http.MethodGet, path, "", "", c.alice, "")
}

// write is an authenticated, CSRF-protected JSON write.
func (c *connHTTP) write(method, path, body string) *httptest.ResponseRecorder {
	return c.raw(method, path, body, "application/json", c.alice, c.csrf)
}

// signInHTTP runs the paste-back sign-in entirely over HTTP and fails the test
// on any non-success step.
func (c *connHTTP) signInHTTP() {
	c.t.Helper()
	rec := c.write(http.MethodPost, RouteAuthorize, "{}")
	if rec.Code != http.StatusCreated {
		c.t.Fatalf("authorize = %d %s", rec.Code, rec.Body.String())
	}
	var a struct {
		AuthorizationURL string `json:"authorization_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		c.t.Fatal(err)
	}
	cb := c.f.browse(a.AuthorizationURL)
	rec = c.write(http.MethodPost, RouteCallback, mustJSON(c.t, map[string]string{"callback_url": cb}))
	if rec.Code != http.StatusOK {
		c.t.Fatalf("callback = %d %s", rec.Code, rec.Body.String())
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// errorCode returns the code of the v1 error envelope and checks that the
// envelope has a message.
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v: %s", err, rec.Body.String())
	}
	if env.Error.Message == "" {
		t.Fatalf("envelope has no message: %s", rec.Body.String())
	}
	return env.Error.Code
}

func TestConnectionRoutesRequireSession(t *testing.T) {
	c := newConnHTTP(t)
	rec := c.raw(http.MethodGet, RouteConnection, "", "", nil, "")
	if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthenticated" {
		t.Fatalf("status without session = %d %s", rec.Code, rec.Body.String())
	}
	rec = c.raw(http.MethodPost, RouteAuthorize, "{}", "application/json", nil, "")
	if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthenticated" {
		t.Fatalf("authorize without session = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectionWritesRequireCSRF(t *testing.T) {
	c := newConnHTTP(t)
	rec := c.raw(http.MethodPost, RouteAuthorize, "{}", "application/json", c.alice, "")
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != "forbidden" {
		t.Fatalf("authorize without csrf = %d %s", rec.Code, rec.Body.String())
	}
	rec = c.raw(http.MethodDelete, RouteConnection, "", "", c.alice, "")
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != "forbidden" {
		t.Fatalf("disconnect without csrf = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectionAuthorizeReturnsURL(t *testing.T) {
	c := newConnHTTP(t)
	rec := c.write(http.MethodPost, RouteAuthorize, "{}")
	if rec.Code != http.StatusCreated {
		t.Fatalf("authorize = %d %s", rec.Code, rec.Body.String())
	}
	var a struct {
		AuthorizationURL string `json:"authorization_url"`
		RedirectURI      string `json:"redirect_uri"`
		ExpiresAt        string `json:"expires_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a.AuthorizationURL, "http") || a.RedirectURI == "" || a.ExpiresAt == "" {
		t.Fatalf("authorize body incomplete: %s", rec.Body.String())
	}
}

func TestConnectionAuthorizeRefusesBodyAndMedia(t *testing.T) {
	c := newConnHTTP(t)
	rec := c.write(http.MethodPost, RouteAuthorize, `{"unexpected":1}`)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Fatalf("unknown field = %d %s", rec.Code, rec.Body.String())
	}
	rec = c.raw(http.MethodPost, RouteAuthorize, "{}", "text/plain", c.alice, c.csrf)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Fatalf("text/plain = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectionPasteBackLifecycleOverHTTP(t *testing.T) {
	c := newConnHTTP(t)
	c.signInHTTP()

	rec := c.get(RouteConnection)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"status": true, "email": true, "connected_at": true, "access_expires_at": true, "plan_usage_enabled": true}
	if len(raw) != len(want) {
		t.Fatalf("status keys = %v, want exactly %v", keys(raw), keys(want))
	}
	for k := range raw {
		if !want[k] {
			t.Fatalf("status leaks field %q: %s", k, rec.Body.String())
		}
	}
	if raw["status"] != "connected" || raw["plan_usage_enabled"] != true {
		t.Fatalf("status body = %s, want connected with plan usage", rec.Body.String())
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestConnectionCallbackRejectsBadBodies(t *testing.T) {
	cases := map[string]string{
		"empty url":     `{"callback_url":""}`,
		"unknown field": `{"callback_url":"http://127.0.0.1:1455/auth/callback?code=x","extra":1}`,
		"oversized url": `{"callback_url":"` + strings.Repeat("a", maxCallbackBytes+1) + `"}`,
		"not json":      `{"callback_url":`,
		"missing field": `{}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			c := newConnHTTP(t)
			rec := c.write(http.MethodPost, RouteCallback, body)
			if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
				t.Fatalf("%s = %d %s, want 400 invalid_input", name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestConnectionCallbackReplayIsRefusedWithoutEcho(t *testing.T) {
	c := newConnHTTP(t)
	rec := c.write(http.MethodPost, RouteAuthorize, "{}")
	var a struct {
		AuthorizationURL string `json:"authorization_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	cb := c.f.browse(a.AuthorizationURL)
	body := mustJSON(t, map[string]string{"callback_url": cb})
	if rec := c.write(http.MethodPost, RouteCallback, body); rec.Code != http.StatusOK {
		t.Fatalf("first callback = %d %s", rec.Code, rec.Body.String())
	}
	rec = c.write(http.MethodPost, RouteCallback, body)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Fatalf("replay = %d %s, want 400 invalid_input", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "code=") {
		t.Fatalf("replay echoed the pasted link: %s", rec.Body.String())
	}
}

func TestConnectionModelsNotConnectedIsConflict(t *testing.T) {
	c := newConnHTTP(t)
	rec := c.get(RouteModels)
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" {
		t.Fatalf("models before sign-in = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectionModelsAfterSignIn(t *testing.T) {
	c := newConnHTTP(t)
	c.signInHTTP()
	rec := c.get(RouteModels)
	if rec.Code != http.StatusOK {
		t.Fatalf("models = %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Models          []map[string]any `json:"models"`
		FetchedAt       string           `json:"fetched_at"`
		VoiceCapability string           `json:"voice_capability"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Models) == 0 || got.FetchedAt == "" || got.VoiceCapability != "unverified" {
		t.Fatalf("models body = %s", rec.Body.String())
	}
}

func TestConnectionModelsProviderDownIsUnavailable(t *testing.T) {
	c := newConnHTTP(t)
	c.signInHTTP()
	c.f.setFault(chatgptsim.FaultModels5xx)
	rec := c.get(RouteModels)
	if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "unavailable" {
		t.Fatalf("models with provider 5xx = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectionCallbackProviderDownIsUnavailable(t *testing.T) {
	c := newConnHTTP(t)
	rec := c.write(http.MethodPost, RouteAuthorize, "{}")
	var a struct {
		AuthorizationURL string `json:"authorization_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	cb := c.f.browse(a.AuthorizationURL)
	c.f.setFault(chatgptsim.FaultToken5xx)
	rec = c.write(http.MethodPost, RouteCallback, mustJSON(t, map[string]string{"callback_url": cb}))
	if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "unavailable" {
		t.Fatalf("callback with token 5xx = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectionAccessDeniedIsInvalidCallback(t *testing.T) {
	c := newConnHTTP(t)
	rec := c.write(http.MethodPost, RouteAuthorize, "{}")
	var a struct {
		AuthorizationURL string `json:"authorization_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	c.f.setFault(chatgptsim.FaultAccessDenied)
	denied := c.f.browse(a.AuthorizationURL)
	c.f.setFault(chatgptsim.FaultNone)
	rec = c.write(http.MethodPost, RouteCallback, mustJSON(t, map[string]string{"callback_url": denied}))
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Fatalf("denied = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectionWrongAccountIsConflict(t *testing.T) {
	c := newConnHTTP(t)
	c.signInHTTP()
	c.f.sim.SetSubject("sim-user-2", "other@example.test")
	rec := c.write(http.MethodPost, RouteAuthorize, "{}")
	var a struct {
		AuthorizationURL string `json:"authorization_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	cb := c.f.browse(a.AuthorizationURL)
	rec = c.write(http.MethodPost, RouteCallback, mustJSON(t, map[string]string{"callback_url": cb}))
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" {
		t.Fatalf("wrong account = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectionDisconnectReturnsRevocation(t *testing.T) {
	c := newConnHTTP(t)
	c.signInHTTP()
	rec := c.write(http.MethodDelete, RouteConnection, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("disconnect = %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Connection struct {
			Status string `json:"status"`
		} `json:"connection"`
		RemoteRevocation string `json:"remote_revocation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Connection.Status != "disconnected" || got.RemoteRevocation != string(RevocationConfirmed) {
		t.Fatalf("disconnect body = %s", rec.Body.String())
	}
}

func TestConnectionPendingLimitIsRateLimited(t *testing.T) {
	c := newConnHTTP(t)
	for i := 0; i < maxPendingAttempts; i++ {
		if rec := c.write(http.MethodPost, RouteAuthorize, "{}"); rec.Code != http.StatusCreated {
			t.Fatalf("authorize %d = %d %s", i, rec.Code, rec.Body.String())
		}
	}
	rec := c.write(http.MethodPost, RouteAuthorize, "{}")
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "rate_limited" {
		t.Fatalf("over limit = %d %s", rec.Code, rec.Body.String())
	}
}

// exchangeInvalidClient makes the token exchange fail with invalid_client, the
// provider's answer when this installation's client is misconfigured. The
// simulator has no such fault and must not be edited, so it is injected here.
type exchangeInvalidClient struct {
	Provider
}

func (exchangeInvalidClient) Exchange(_ context.Context, _ chatgpt.Attempt, _, _ string) (chatgpt.Tokens, chatgpt.Identity, error) {
	return chatgpt.Tokens{}, chatgpt.Identity{}, chatgpt.ErrInvalidClient
}

// callbackMessage runs one paste-back callback over HTTP and returns the status,
// the envelope code and the fixed message.
func callbackMessage(t *testing.T, c *connHTTP) (int, string, string) {
	t.Helper()
	rec := c.write(http.MethodPost, RouteAuthorize, "{}")
	var a struct {
		AuthorizationURL string `json:"authorization_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	cb := c.f.browse(a.AuthorizationURL)
	rec = c.write(http.MethodPost, RouteCallback, mustJSON(t, map[string]string{"callback_url": cb}))
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("callback body %q: %v", rec.Body.String(), err)
	}
	return rec.Code, env.Error.Code, env.Error.Message
}

// A sign-in with no master key says the server's key setup is at fault, and does
// not say ChatGPT could not be reached.
func TestCallbackWithoutMasterKeyNamesServerNotProvider(t *testing.T) {
	c := newConnHTTP(t)
	c.f.svc.sec = secrets.NewUnkeyedService(c.f.store, c.f.now, func() string { return "x" })

	status, code, msg := callbackMessage(t, c)
	if status != http.StatusServiceUnavailable || code != "unavailable" {
		t.Fatalf("callback without master key = %d %s, want 503 unavailable", status, code)
	}
	if msg != msgStorage {
		t.Fatalf("message = %q, want %q", msg, msgStorage)
	}
	if strings.Contains(msg, "ChatGPT could not be reached") {
		t.Fatalf("local storage fault must not blame ChatGPT: %q", msg)
	}
}

// invalid_client on sign-in is a fixed server-configuration message, still 503
// unavailable, and does not claim a provider outage.
func TestCallbackInvalidClientNamesMisconfiguration(t *testing.T) {
	c := newConnHTTP(t)
	c.f.svc.provider = exchangeInvalidClient{Provider: c.f.svc.provider}

	status, code, msg := callbackMessage(t, c)
	if status != http.StatusServiceUnavailable || code != "unavailable" {
		t.Fatalf("callback with invalid_client = %d %s, want 503 unavailable", status, code)
	}
	if msg != msgMisconfigured {
		t.Fatalf("message = %q, want %q", msg, msgMisconfigured)
	}
	if strings.Contains(msg, "could not be reached") {
		t.Fatalf("misconfiguration must not read as an outage: %q", msg)
	}
}
