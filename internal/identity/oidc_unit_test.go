package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/oidclogin"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// fakeProviders is a provider set with no network. It exercises the coordinator
// and routes without discovery, so these tests cover CallHarbor's own logic.
type fakeProviders struct {
	list []oidclogin.Provider
	err  error
	// issRequired and issErr script the discovery answer for the callback iss rule.
	issRequired bool
	issErr      error
}

func (f *fakeProviders) List() []oidclogin.Provider { return f.list }

func (f *fakeProviders) Provider(id string) (oidclogin.Provider, bool) {
	for _, p := range f.list {
		if p.ID == id {
			return p, true
		}
	}
	return oidclogin.Provider{}, false
}

func (f *fakeProviders) AuthURL(_ context.Context, id string, a oidclogin.Attempt) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return "https://idp.example.test/authorize?state=" + a.State + "&provider=" + id, nil
}

func (f *fakeProviders) Exchange(_ context.Context, _ string, _ string, _ oidclogin.Attempt) (oidclogin.Identity, error) {
	return oidclogin.Identity{}, oidclogin.ErrProviderRejected
}

func (f *fakeProviders) IssRequired(_ context.Context, _ string) (bool, error) {
	return f.issRequired, f.issErr
}

func oneProvider() *fakeProviders {
	return &fakeProviders{list: []oidclogin.Provider{{ID: "sim", DisplayName: "Sim", Issuer: "https://idp.example.test", ClientID: "callharbor"}}}
}

// newOIDCFixture is newFixture after first-time setup. Provider sign-in is
// refused while setup is pending, so these tests must start with an admin.
func newOIDCFixture(t *testing.T) (*Service, *clock, *storage.Store) {
	t.Helper()
	svc, clk, store := newFixture(t)
	if _, err := svc.Setup(context.Background(), "root", pwAdmin); err != nil {
		t.Fatalf("setup: %v", err)
	}
	return svc, clk, store
}

func TestOIDCDisabledEntryPointsReportDisabled(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	ctx := context.Background()
	for name, o := range map[string]*OIDC{
		"nil providers": NewOIDC(svc, nil, nil),
		"empty list":    NewOIDC(svc, &fakeProviders{}, nil),
	} {
		if o.Enabled() {
			t.Errorf("%s: Enabled() = true", name)
		}
		if got := o.Providers(); got != nil {
			t.Errorf("%s: Providers() = %v, want nil", name, got)
		}
		if _, err := o.StartLogin(ctx, "sim", "/", "198.51.100.10"); !errors.Is(err, ErrOIDCDisabled) {
			t.Errorf("%s: StartLogin = %v, want ErrOIDCDisabled", name, err)
		}
		if _, err := o.Callback(ctx, "sim", "s", "c", "", "", "b"); !errors.Is(err, ErrOIDCDisabled) {
			t.Errorf("%s: Callback = %v, want ErrOIDCDisabled", name, err)
		}
	}
	var nilOIDC *OIDC
	if nilOIDC.Enabled() {
		t.Error("nil *OIDC reports enabled")
	}
}

func TestOIDCUnknownProviderIsRefusedAtStart(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	o := NewOIDC(svc, oneProvider(), nil)
	if _, err := o.StartLogin(context.Background(), "nope", "/", "198.51.100.10"); !errors.Is(err, ErrOIDCUnknownProvider) {
		t.Fatalf("StartLogin(unknown) = %v, want ErrOIDCUnknownProvider", err)
	}
}

func TestOIDCStartLoginReturnsURLBindingAndStoresState(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	o := NewOIDC(svc, oneProvider(), nil)
	res, err := o.StartLogin(context.Background(), "sim", "/calls", "198.51.100.10")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.AuthorizationURL, "https://idp.example.test/authorize?state=") {
		t.Fatalf("authorization URL = %q", res.AuthorizationURL)
	}
	if res.BindingToken == "" || res.ExpiresAt.IsZero() {
		t.Fatalf("missing binding or expiry: %+v", res)
	}
}

// One client cannot hold every pending slot. Its flows past the per-client cap
// are refused as busy and logged, while another client still starts a flow.
func TestOIDCPerClientPendingCapRefusesOnlyTheFlooder(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	var logs strings.Builder
	o := NewOIDC(svc, oneProvider(), slog.New(slog.NewTextHandler(&logs, nil)))
	ctx := context.Background()
	const flooder, other = "198.51.100.20", "198.51.100.21"
	for i := 0; i < OIDCMaxPendingStatesPerIP; i++ {
		if _, err := o.StartLogin(ctx, "sim", "/", flooder); err != nil {
			t.Fatalf("start %d within the per-client cap: %v", i, err)
		}
	}
	if _, err := o.StartLogin(ctx, "sim", "/", flooder); !errors.Is(err, ErrOIDCBusy) {
		t.Fatalf("flow past the per-client cap = %v, want ErrOIDCBusy", err)
	}
	if _, err := o.StartLogin(ctx, "sim", "/", other); err != nil {
		t.Fatalf("second client refused by the first client's flood: %v", err)
	}
	if !strings.Contains(logs.String(), "OIDC pending sign-in cap reached") || !strings.Contains(logs.String(), "scope=client") {
		t.Fatalf("cap hit was not logged as a warning: %q", logs.String())
	}
}

// Behind a trusted proxy, the forwarded client is the key, so one flooder does
// not share an allowance with everyone behind the proxy. An untrusted peer's
// X-Forwarded-For is ignored and cannot pick a fresh key.
func TestOIDCClientKeyBehindTrustedProxy(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	svc.WithTrustedProxies([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")})
	o := NewOIDC(svc, oneProvider(), nil)
	ctx := context.Background()

	flood := func(peer, xff string, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = peer
			r.Header.Set("X-Forwarded-For", xff)
			if _, err := o.StartLogin(ctx, "sim", "/", svc.ClientKey(r)); err != nil {
				t.Fatalf("start %d from %s: %v", i, xff, err)
			}
		}
	}
	// Client A fills its allowance through the trusted proxy.
	flood("10.0.0.2:4000", "198.51.100.30", OIDCMaxPendingStatesPerIP)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.2:4000"
	r.Header.Set("X-Forwarded-For", "198.51.100.30")
	if _, err := o.StartLogin(ctx, "sim", "/", svc.ClientKey(r)); !errors.Is(err, ErrOIDCBusy) {
		t.Fatalf("client A past its allowance = %v, want ErrOIDCBusy", err)
	}
	// Client B behind the same proxy is not affected.
	flood("10.0.0.2:4000", "198.51.100.31", 1)

	// An untrusted peer sending X-Forwarded-For is keyed on its own address,
	// so the forged header cannot pick a fresh allowance for each request.
	for i := 0; i < OIDCMaxPendingStatesPerIP; i++ {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "203.0.113.50:4000"
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("192.0.2.%d", i+1))
		if key := svc.ClientKey(r); key != "203.0.113.50" {
			t.Fatalf("untrusted peer keyed on %q, want its own address", key)
		}
	}
}

// Two IPv6 addresses in the same /64 share one pending allowance, so a host
// that rotates its low 64 bits cannot multiply its allowance.
func TestOIDCIPv6SameSlash64SharesAllowance(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	o := NewOIDC(svc, oneProvider(), nil)
	ctx := context.Background()
	a := "2001:db8:1:2::aaaa"
	b := "2001:db8:1:2:ffff:ffff:ffff:ffff"
	for i := 0; i < OIDCMaxPendingStatesPerIP; i++ {
		addr := a
		if i%2 == 1 {
			addr = b
		}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "[" + addr + "]:4000"
		if _, err := o.StartLogin(ctx, "sim", "/", svc.ClientKey(r)); err != nil {
			t.Fatalf("start %d from %s: %v", i, addr, err)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "[2001:db8:1:2:1234::1]:4000"
	if _, err := o.StartLogin(ctx, "sim", "/", svc.ClientKey(r)); !errors.Is(err, ErrOIDCBusy) {
		t.Fatalf("third address in the same /64 = %v, want ErrOIDCBusy", err)
	}
}

// A callback without iss is refused when the provider advertises iss support.
// When it does not advertise it, the iss rule allows the callback through to
// the token exchange. When discovery cannot be read, the flow is unavailable,
// not accepted.
func TestOIDCCallbackMissingIssFollowsAdvertisedSupport(t *testing.T) {
	cases := []struct {
		name     string
		required bool
		issErr   error
		want     string
	}{
		{"advertised and omitted", true, nil, OIDCErrTokenInvalid},
		{"not advertised and omitted", false, nil, OIDCErrProviderError},
		{"discovery unavailable", false, oidclogin.ErrUnavailable, OIDCErrUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _ := newOIDCFixture(t)
			p := oneProvider()
			p.issRequired = tc.required
			p.issErr = tc.issErr
			o := NewOIDC(svc, p, nil)
			ctx := context.Background()
			res, err := o.StartLogin(ctx, "sim", "/", "198.51.100.30")
			if err != nil {
				t.Fatal(err)
			}
			_, rest, _ := strings.Cut(res.AuthorizationURL, "state=")
			state, _, _ := strings.Cut(rest, "&")
			_, err = o.Callback(ctx, "sim", state, "code", "", "", res.BindingToken)
			var cbErr *OIDCCallbackError
			if !errors.As(err, &cbErr) || cbErr.Code != tc.want {
				t.Fatalf("callback without iss = %v, want code %q", err, tc.want)
			}
		})
	}
}

// The link re-authentication shares the sign-in lockout: wrong passwords lock
// the user, and a correct password is refused while locked.
func TestReauthenticateForLinkLocksOnWrongPasswordAndClearsOnSuccess(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	ctx := context.Background()
	u, err := svc.store.GetUserByUsername(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	p := &Principal{User: u, SessionID: "sess"}
	const ip = "198.51.100.40"
	for i := 0; i < throttleMaxFails-1; i++ {
		if err := svc.ReauthenticateForLink(ctx, p, "wrong wrong wrong", ip); !errors.Is(err, ErrInvalidLogin) {
			t.Fatalf("wrong password %d = %v, want ErrInvalidLogin", i+1, err)
		}
	}
	// A correct password clears the failures before the lock is reached.
	if err := svc.ReauthenticateForLink(ctx, p, pwAdmin, ip); err != nil {
		t.Fatalf("correct password before lock: %v", err)
	}
	for i := 0; i < throttleMaxFails; i++ {
		_ = svc.ReauthenticateForLink(ctx, p, "wrong wrong wrong", ip)
	}
	if err := svc.ReauthenticateForLink(ctx, p, pwAdmin, ip); !errors.Is(err, ErrThrottled) {
		t.Fatalf("correct password while locked = %v, want ErrThrottled", err)
	}
	if err := svc.ReauthenticateForLink(ctx, nil, pwAdmin, ip); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("nil principal = %v, want ErrUnauthenticated", err)
	}
}

// N-a: a locked client address is refused for link re-auth even when the user
// is not locked. Failures from one address cannot be used to keep guessing
// against the account from that address.
func TestReauthenticateForLinkRefusesLockedAddress(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	ctx := context.Background()
	u, err := svc.store.GetUserByUsername(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	p := &Principal{User: u, SessionID: "sess"}
	// Failures come from several different accounts, all from one address. No
	// single user reaches its lock, but the address does. Only the IP lock can
	// refuse the correct password for root from this address.
	const bad = "198.51.100.41"
	const other = "198.51.100.42"
	for i := 0; i < throttleIPMaxFails; i++ {
		// Each attempt names a different user so no user key accrues.
		fake := &Principal{User: storage.User{Username: fmt.Sprintf("ghost%d", i), ID: u.ID}, SessionID: "sess"}
		_ = svc.ReauthenticateForLink(ctx, fake, "wrong wrong wrong", bad)
	}
	if err := svc.ReauthenticateForLink(ctx, p, pwAdmin, bad); !errors.Is(err, ErrThrottled) {
		t.Fatalf("correct password from locked address = %v, want ErrThrottled", err)
	}
	// Another address is not locked, so the correct password succeeds for root.
	if err := svc.ReauthenticateForLink(ctx, p, pwAdmin, other); err != nil {
		t.Fatalf("correct password from another address = %v, want nil", err)
	}
}

func TestOIDCStartLinkRequiresPrincipal(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	o := NewOIDC(svc, oneProvider(), nil)
	if _, err := o.StartLink(context.Background(), "sim", nil, "198.51.100.10"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("StartLink(nil) = %v, want ErrUnauthenticated", err)
	}
}

func TestOIDCStartPropagatesProviderFailure(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	failing := &fakeProviders{list: oneProvider().list, err: oidclogin.ErrUnavailable}
	o := NewOIDC(svc, failing, nil)
	if _, err := o.StartLogin(context.Background(), "sim", "/", "198.51.100.10"); !errors.Is(err, oidclogin.ErrUnavailable) {
		t.Fatalf("StartLogin with unavailable provider = %v", err)
	}
}

func TestOIDCCallbackRefusesMissingStateAndBinding(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	o := NewOIDC(svc, oneProvider(), nil)
	ctx := context.Background()
	cases := map[string][4]string{
		"no state":   {"", "code", "", "binding"},
		"no binding": {"state", "code", "", ""},
	}
	for name, c := range cases {
		_, err := o.Callback(ctx, "sim", c[0], c[1], c[2], "", c[3])
		assertCallbackCode(t, name, err, OIDCErrStateInvalid)
	}
	_, err := o.Callback(ctx, "unknown", "state", "code", "", "", "binding")
	assertCallbackCode(t, "unknown provider", err, OIDCErrStateInvalid)
}

func assertCallbackCode(t *testing.T, name string, err error, want string) {
	t.Helper()
	var cb *OIDCCallbackError
	if !errors.As(err, &cb) || cb.Code != want {
		t.Fatalf("%s: error = %v, want code %q", name, err, want)
	}
	if !errors.Is(err, ErrOIDCFlowRejected) {
		t.Fatalf("%s: error does not wrap ErrOIDCFlowRejected", name)
	}
	if cb.Error() != "oidc: "+want {
		t.Fatalf("%s: Error() = %q", name, cb.Error())
	}
}

func TestSanitizeReturnToKeepsSafeAndDefaultsOther(t *testing.T) {
	if got := SanitizeReturnTo("/calls?page=2#top"); got != "/calls?page=2#top" {
		t.Errorf("safe path changed: %q", got)
	}
	for _, bad := range []string{"  ", "/a\x7fb", "/a\\b", "\\\\host"} {
		if got := SanitizeReturnTo(bad); got != "/" {
			t.Errorf("SanitizeReturnTo(%q) = %q, want /", bad, got)
		}
	}
}

func TestSanitizeUsernameBoundsAndCases(t *testing.T) {
	if got := sanitizeUsername(strings.Repeat("a", 60)); len(got) != 48 {
		t.Errorf("long name length = %d, want 48", len(got))
	}
	if got := sanitizeUsername("...."); got != "" {
		t.Errorf("dots only = %q, want empty", got)
	}
	if got := constantEqual("abc", "abd"); got {
		t.Error("constantEqual on different strings = true")
	}
	if got := constantEqual("abc", "ab"); got {
		t.Error("constantEqual on different lengths = true")
	}
	if got := constantEqual("abc", "abc"); !got {
		t.Error("constantEqual on equal strings = false")
	}
}

func TestOIDCUnlinkRulesAndErrors(t *testing.T) {
	svc, _, store := newFixture(t)
	o := NewOIDC(svc, oneProvider(), nil)
	ctx := context.Background()
	if err := o.Unlink(ctx, nil); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("Unlink(nil) = %v", err)
	}
	// A password-less account cannot remove its only sign-in method.
	now := ts(svc.now())
	u := storage.User{
		ID: "usr_unlink", Username: "dana", Role: RoleUser, Active: true,
		CreatedAt: now, UpdatedAt: now, RecordingRetentionDays: 30, TranscriptRetentionDays: 90,
		OIDCIssuer: "https://idp.example.test", OIDCSubject: "sub-dana",
	}
	if err := store.CreateUser(ctx, u, storage.AuditEvent{OccurredAt: now, Action: "test", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	p := &Principal{User: u}
	if err := o.Unlink(ctx, p); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("Unlink OIDC-only = %v, want ErrPasswordRequired", err)
	}
	if err := o.AdminUnlink(ctx, &Principal{User: storage.User{Role: RoleUser}}, u.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("AdminUnlink by non-admin = %v, want ErrForbidden", err)
	}
	if err := o.AdminUnlink(ctx, &Principal{User: storage.User{ID: "usr_admin", Role: RoleAdmin, Active: true}}, "usr_missing"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("AdminUnlink missing target = %v, want ErrNotFound", err)
	}
}

func TestMapUnlinkErrCovers(t *testing.T) {
	if mapUnlinkErr(nil) != nil {
		t.Error("mapUnlinkErr(nil) != nil")
	}
	if !errors.Is(mapUnlinkErr(storage.ErrNotFound), storage.ErrNotFound) {
		t.Error("not found not preserved")
	}
	if !errors.Is(mapUnlinkErr(ErrPasswordRequired), ErrPasswordRequired) {
		t.Error("password required not preserved")
	}
	raw := errors.New("disk")
	if mapUnlinkErr(raw) == nil {
		t.Error("unexpected error was dropped")
	}
}

func TestOIDCRoutesWithoutProvidersAnswerNotFoundAndEmptyList(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	h := NewHandler(svc)
	mux := http.NewServeMux()
	NewOIDCRoutes(h, NewOIDC(svc, nil, nil)).Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/oidc/providers")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var list []map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || len(list) != 0 {
		t.Fatalf("providers = %d %v, want 200 []", resp.StatusCode, list)
	}

	for _, path := range []string{"/api/oidc/sim/login", "/api/oidc/sim/callback"} {
		r, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, r.StatusCode)
		}
	}
}

func TestOIDCRoutesEnabledStartLoginRedirects(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	h := NewHandler(svc)
	mux := http.NewServeMux()
	NewOIDCRoutes(h, NewOIDC(svc, oneProvider(), nil)).Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(srv.URL + "/api/oidc/sim/login?return_to=/calls")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("login = %d, want 302", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Header.Get("Location"), "https://idp.example.test/authorize") {
		t.Fatalf("Location = %q", resp.Header.Get("Location"))
	}
	var bound bool
	for _, c := range resp.Cookies() {
		if c.Name == OIDCBindingCookieName && c.HttpOnly && c.Secure {
			bound = true
		}
	}
	if !bound {
		t.Fatal("binding cookie missing or not HttpOnly/Secure")
	}

	unknown, err := client.Get(srv.URL + "/api/oidc/nope/login")
	if err != nil {
		t.Fatal(err)
	}
	_ = unknown.Body.Close()
	if unknown.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown provider login = %d, want 404", unknown.StatusCode)
	}
}

func TestOIDCRoutesUnavailableProviderAnswers503(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	h := NewHandler(svc)
	mux := http.NewServeMux()
	failing := &fakeProviders{list: oneProvider().list, err: oidclogin.ErrUnavailable}
	NewOIDCRoutes(h, NewOIDC(svc, failing, nil)).Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(srv.URL + "/api/oidc/sim/login")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unavailable provider login = %d, want 503", resp.StatusCode)
	}
}
