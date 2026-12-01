package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
		"nil providers": NewOIDC(svc, nil),
		"empty list":    NewOIDC(svc, &fakeProviders{}),
	} {
		if o.Enabled() {
			t.Errorf("%s: Enabled() = true", name)
		}
		if got := o.Providers(); got != nil {
			t.Errorf("%s: Providers() = %v, want nil", name, got)
		}
		if _, err := o.StartLogin(ctx, "sim", "/"); !errors.Is(err, ErrOIDCDisabled) {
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
	o := NewOIDC(svc, oneProvider())
	if _, err := o.StartLogin(context.Background(), "nope", "/"); !errors.Is(err, ErrOIDCUnknownProvider) {
		t.Fatalf("StartLogin(unknown) = %v, want ErrOIDCUnknownProvider", err)
	}
}

func TestOIDCStartLoginReturnsURLBindingAndStoresState(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	o := NewOIDC(svc, oneProvider())
	res, err := o.StartLogin(context.Background(), "sim", "/calls")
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

func TestOIDCStartLinkRequiresPrincipal(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	o := NewOIDC(svc, oneProvider())
	if _, err := o.StartLink(context.Background(), "sim", nil); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("StartLink(nil) = %v, want ErrUnauthenticated", err)
	}
}

func TestOIDCStartPropagatesProviderFailure(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	failing := &fakeProviders{list: oneProvider().list, err: oidclogin.ErrUnavailable}
	o := NewOIDC(svc, failing)
	if _, err := o.StartLogin(context.Background(), "sim", "/"); !errors.Is(err, oidclogin.ErrUnavailable) {
		t.Fatalf("StartLogin with unavailable provider = %v", err)
	}
}

func TestOIDCCallbackRefusesMissingStateAndBinding(t *testing.T) {
	svc, _, _ := newOIDCFixture(t)
	o := NewOIDC(svc, oneProvider())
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
	o := NewOIDC(svc, oneProvider())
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
	NewOIDCRoutes(h, NewOIDC(svc, nil)).Register(mux)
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
	NewOIDCRoutes(h, NewOIDC(svc, oneProvider())).Register(mux)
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
	NewOIDCRoutes(h, NewOIDC(svc, failing)).Register(mux)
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
