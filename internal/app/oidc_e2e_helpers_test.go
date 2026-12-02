package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/observability"
	"github.com/CallHarborMCP/callharbor/internal/oidcsim"
)

// The OIDC end-to-end tests run the real app over HTTP against the independent
// simulator in internal/oidcsim. Each configured provider has its own simulator
// listener, so discovery, JWKS, the token endpoint and signatures are real.
// Nothing in these tests calls CallHarbor's relying-party code directly.

const (
	oidcClientSecret = "e2e-client-secret-0123456789abcdefghijklmnop"
	oidcCallbackFmt  = "/api/oidc/%s/callback"
)

// simInstance is one simulator listener and its issuer origin.
type simInstance struct {
	sim *oidcsim.Server
	url string
	srv *httptest.Server
}

// oidcEnv is one running app with OIDC configured against its simulators.
type oidcEnv struct {
	t      *testing.T
	base   string
	client *http.Client
	admin  *session
	// providerID is the id of the first configured provider.
	providerID string
	// sims is one simulator per provider id.
	sims map[string]*simInstance
	// sim is the simulator of the first provider; faults apply to it.
	sim *oidcsim.Server
	// simURL is the issuer of the first provider.
	simURL string
	// simHTTP reaches the simulators; it follows no redirects.
	simHTTP *http.Client
	// dataDir is the instance data directory, used to read the audit log.
	dataDir string
	// simSrv is the first provider's listener. Closing it simulates an outage.
	simSrv *httptest.Server
}

// providerSpec describes one provider entry written to the configuration file.
type providerSpec struct {
	id          string
	allowSignup bool
}

// startOIDC runs the real app with OIDC configured. The app listens first, so
// its public URL is known when each simulator registers the app's callback.
func startOIDC(t *testing.T, providers ...providerSpec) *oidcEnv {
	t.Helper()
	return startOIDCEnv(t, true, providers...)
}

// startOIDCEnv is startOIDC with first-time setup optional. Without setup the
// app has no accounts, which is the state the setup guard must refuse.
func startOIDCEnv(t *testing.T, runSetup bool, providers ...providerSpec) *oidcEnv {
	t.Helper()
	if len(providers) == 0 {
		providers = []providerSpec{{id: "sim"}}
	}
	ln := listen(t)
	base := "http://" + ln.Addr().String()

	sims := map[string]*simInstance{}
	issuers := make([]string, len(providers))
	for i, p := range providers {
		inst := startSimulator(t, base, p.id)
		sims[p.id] = inst
		issuers[i] = inst.url
	}
	cfgPath := writeOIDCConfig(t, providers, issuers)

	cfg := testConfig(t)
	dataDir := t.TempDir()
	copyTemplateInto(t, dataDir)
	cfg.DataDir = dataDir
	cfg.PublicURL = base
	cfg.OIDCConfigFile = cfgPath

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, cfg, observability.NewLogger(io.Discard, slog.LevelError), ln)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run() = %v, want nil", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("Run() did not return after cancellation")
		}
	})
	waitForStatus(t, newE2EClient(), base+"/readyz", http.StatusOK)

	c := newE2EClient()
	var admin *session
	if runSetup {
		admin = setupAdmin(t, c, base)
	}
	first := sims[providers[0].id]
	return &oidcEnv{
		t: t, base: base, client: c, admin: admin,
		providerID: providers[0].id,
		sims:       sims,
		sim:        first.sim,
		simURL:     first.url,
		simHTTP:    newE2EClient(),
		dataDir:    dataDir,
		simSrv:     first.srv,
	}
}

// startSimulator runs one simulator on its own loopback listener. Its issuer is
// that origin, and it accepts exactly the app callback for provider id.
func startSimulator(t *testing.T, appBase, providerID string) *simInstance {
	t.Helper()
	ln := listen(t)
	issuer := "http://" + ln.Addr().String()
	sim, err := oidcsim.New(oidcsim.Config{
		Issuer:       issuer,
		ClientID:     "callharbor",
		ClientSecret: oidcClientSecret,
		RedirectURIs: []string{appBase + callbackPath(providerID)},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: sim.Handler()}}
	srv.Start()
	t.Cleanup(srv.Close)
	return &simInstance{sim: sim, url: issuer, srv: srv}
}

// writeOIDCConfig writes a provider file for the instance. Entry i uses
// issuers[i]. The redirect URI is derived by the app from its public URL.
func writeOIDCConfig(t *testing.T, providers []providerSpec, issuers []string) string {
	t.Helper()
	dir := t.TempDir()
	secretPath := filepath.Join(dir, "secret")
	if err := os.WriteFile(secretPath, []byte(oidcClientSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var entries []string
	for i, p := range providers {
		entries = append(entries, fmt.Sprintf(
			`{"id":%q,"display_name":%q,"issuer":%q,"client_id":"callharbor","client_secret_file":%q,"allow_signup":%t}`,
			p.id, "Sim "+p.id, issuers[i], secretPath, p.allowSignup))
	}
	path := filepath.Join(dir, "oidc.json")
	body := `{"providers":[` + strings.Join(entries, ",") + `]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// callbackPath is the registered redirect for one provider id.
func callbackPath(id string) string { return fmt.Sprintf(oidcCallbackFmt, id) }

// fault sets the primary simulator's fault and fails the test on an unknown name.
func (e *oidcEnv) fault(f oidcsim.Fault) {
	e.t.Helper()
	if err := e.sim.SetFault(f); err != nil {
		e.t.Fatal(err)
	}
}

// startLogin calls GET /api/oidc/{id}/login and returns the provider URL and
// the binding cookie. returnTo is passed through as the query value.
func (e *oidcEnv) startLogin(id, returnTo string) (string, *http.Cookie) {
	e.t.Helper()
	target := e.base + "/api/oidc/" + url.PathEscape(id) + "/login"
	if returnTo != "" {
		target += "?return_to=" + url.QueryEscape(returnTo)
	}
	status, hdr, body := send(e.t, e.client, http.MethodGet, target, nil, nil)
	if status != http.StatusFound {
		e.t.Fatalf("login start = %d %s", status, body)
	}
	return hdr.Get("Location"), bindingCookie(e.t, hdr)
}

// bindingCookie extracts the OIDC binding cookie from a response.
func bindingCookie(t *testing.T, hdr http.Header) *http.Cookie {
	t.Helper()
	resp := &http.Response{Header: hdr}
	for _, c := range resp.Cookies() {
		if c.Name == identity.OIDCBindingCookieName {
			return c
		}
	}
	return nil
}

// providerApprove submits the simulator sign-in form for authURL, as a browser
// would, and returns the simulator's redirect to the app callback. The form is
// posted to the origin of authURL, so the simulator that issued the flow sees it.
func (e *oidcEnv) providerApprove(authURL, subject, email, name string) *url.URL {
	e.t.Helper()
	return e.providerDecide(authURL, subject, email, name, "approve")
}

// providerDeny submits the form with Deny. The simulator returns access_denied.
func (e *oidcEnv) providerDeny(authURL string) *url.URL {
	e.t.Helper()
	return e.providerDecide(authURL, "ignored", "", "", "deny")
}

func (e *oidcEnv) providerDecide(authURL, subject, email, name, decision string) *url.URL {
	e.t.Helper()
	au, err := url.Parse(authURL)
	if err != nil {
		e.t.Fatal(err)
	}
	q := au.Query()
	form := url.Values{
		"client_id":             {q.Get("client_id")},
		"redirect_uri":          {q.Get("redirect_uri")},
		"state":                 {q.Get("state")},
		"nonce":                 {q.Get("nonce")},
		"code_challenge":        {q.Get("code_challenge")},
		"code_challenge_method": {q.Get("code_challenge_method")},
		"response_type":         {q.Get("response_type")},
		"scope":                 {q.Get("scope")},
		"subject":               {subject},
		"email":                 {email},
		"name":                  {name},
		"decision":              {decision},
	}
	target := au.Scheme + "://" + au.Host + "/authorize"
	status, hdr, body := send(e.t, e.simHTTP, http.MethodPost, target,
		[]byte(form.Encode()), http.Header{"Content-Type": {"application/x-www-form-urlencoded"}})
	if status != http.StatusFound {
		e.t.Fatalf("provider form = %d %s", status, body)
	}
	loc, err := url.Parse(hdr.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	return loc
}

// callback calls the app callback with the provider's redirect query and the
// binding cookie. It returns the status and the response headers.
func (e *oidcEnv) callback(providerID string, query url.Values, binding *http.Cookie, extra http.Header) (int, http.Header) {
	e.t.Helper()
	h := http.Header{}
	for k, v := range extra {
		h[k] = v
	}
	if binding != nil {
		h.Set("Cookie", identity.OIDCBindingCookieName+"="+binding.Value)
	}
	target := e.base + "/api/oidc/" + url.PathEscape(providerID) + "/callback"
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	status, hdr, _ := send(e.t, e.client, http.MethodGet, target, nil, h)
	return status, hdr
}

// completeLogin runs the full sign-in against the primary provider: start,
// approval, callback. It returns the callback status, headers and session cookie.
func (e *oidcEnv) completeLogin(subject, email string) (int, http.Header, *http.Cookie) {
	e.t.Helper()
	authURL, binding := e.startLogin(e.providerID, "/")
	loc := e.providerApprove(authURL, subject, email, "Sim User")
	status, hdr := e.callback(e.providerID, loc.Query(), binding, nil)
	return status, hdr, sessionCookieFrom(e.t, hdr)
}

// sessionCookieFrom returns the session cookie set by a response, or nil.
func sessionCookieFrom(t *testing.T, hdr http.Header) *http.Cookie {
	t.Helper()
	resp := &http.Response{Header: hdr}
	for _, c := range resp.Cookies() {
		if c.Name == identity.SessionCookieName {
			return c
		}
	}
	return nil
}

// sessionFromCookie wraps a session cookie as a browser-equivalent session.
// The CSRF token is read from GET /api/session, as the web app does.
func (e *oidcEnv) sessionFromCookie(c *http.Cookie) *session {
	e.t.Helper()
	if c == nil {
		e.t.Fatal("no session cookie")
	}
	s := &session{base: e.base, client: e.client, token: c.Value}
	status, _, body := send(e.t, e.client, http.MethodGet, e.base+"/api/session", nil, s.headers(false))
	if status != http.StatusOK {
		e.t.Fatalf("GET /api/session = %d %s", status, body)
	}
	s.csrf = decodeObject(e.t, body)["csrf_token"].(string)
	return s
}

// oidcError returns the oidc_error query value of a redirect, or "".
func oidcError(t *testing.T, hdr http.Header) string {
	t.Helper()
	loc, err := url.Parse(hdr.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc.Query().Get("oidc_error")
}

// assertRedirectTo requires a 303 to wantPath (the query is ignored) and returns the query.
func assertRedirectTo(t *testing.T, status int, hdr http.Header, wantPath string) url.Values {
	t.Helper()
	if status != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 to %s", status, wantPath)
	}
	loc, err := url.Parse(hdr.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Path != wantPath {
		t.Fatalf("redirect path = %q, want %q (full %s)", loc.Path, wantPath, loc)
	}
	return loc.Query()
}
