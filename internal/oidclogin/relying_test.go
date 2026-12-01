package oidclogin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/oidcsim"
)

const (
	relClientID = "callharbor"
	relSecret   = "relying-test-secret"
	relRedirect = "https://callharbor.test/api/oidc/corp/callback"
)

// relFixture runs the simulator over real HTTP and returns a registry for it.
func relFixture(t *testing.T) (*Registry, *oidcsim.Server, string) {
	t.Helper()
	return relFixtureWith(t, false)
}

// relFixtureWith is relFixture with a choice of whether discovery advertises
// authorization_response_iss_parameter_supported.
func relFixtureWith(t *testing.T, omitIssSupport bool) (*Registry, *oidcsim.Server, string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	t.Cleanup(srv.Close)
	issuer := srv.URL
	// The simulator uses the wall clock, not an injected one: the zitadel
	// verifier checks token expiry against time.Now and cannot be given a clock.
	sim, err := oidcsim.New(oidcsim.Config{
		Issuer: issuer, ClientID: relClientID, ClientSecret: relSecret,
		RedirectURIs: []string{relRedirect}, OmitIssSupport: omitIssSupport,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = sim.Handler()
	reg := NewRegistry([]Provider{{
		ID: "corp", DisplayName: "Corp", Issuer: issuer, ClientID: relClientID,
		ClientSecret: relSecret, Scopes: DefaultScopes, RedirectURI: relRedirect,
	}}, srv.Client())
	return reg, sim, issuer
}

// driveAuth performs the browser part of a sign-in against the simulator:
// fetch the authorization URL, submit the form, and return the code and the
// `iss` the provider sent back. It never follows the redirect to the client.
func driveAuth(t *testing.T, reg *Registry, sim *oidcsim.Server, a Attempt, subject string) (code, iss string) {
	t.Helper()
	ctx := context.Background()
	authURL, err := reg.AuthURL(ctx, "corp", a)
	if err != nil {
		t.Fatalf("AuthURL: %v", err)
	}
	u, _ := url.Parse(authURL)
	if got := u.Query().Get("code_challenge_method"); got != "S256" {
		t.Fatalf("code_challenge_method = %q, want S256", got)
	}
	if got := u.Query().Get("nonce"); got != a.Nonce {
		t.Fatalf("nonce not sent: %q", got)
	}
	form := url.Values{
		"client_id": {relClientID}, "redirect_uri": {relRedirect}, "state": {a.State},
		"nonce": {a.Nonce}, "code_challenge": {u.Query().Get("code_challenge")},
		"code_challenge_method": {"S256"}, "response_type": {"code"},
		"scope": {u.Query().Get("scope")}, "subject": {subject}, "decision": {"approve"},
		"email": {"user@example.test"}, "name": {"Test User"},
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.PostForm(u.Scheme+"://"+u.Host+"/authorize", form)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("redirect: %v", err)
	}
	if loc.Query().Get("state") != a.State {
		t.Fatalf("state echoed %q, want %q", loc.Query().Get("state"), a.State)
	}
	return loc.Query().Get("code"), loc.Query().Get("iss")
}

func TestRelyingPartyHappyPath(t *testing.T) {
	reg, sim, _ := relFixture(t)
	a, err := NewAttempt()
	if err != nil {
		t.Fatal(err)
	}
	code, iss := driveAuth(t, reg, sim, a, "subject-1")
	if !CallbackIssuerOK(reg.entries["corp"].provider, iss) {
		t.Fatalf("callback iss %q rejected", iss)
	}
	id, err := reg.Exchange(context.Background(), "corp", code, a)
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if id.Subject != "subject-1" || id.Issuer != reg.entries["corp"].provider.Issuer {
		t.Fatalf("identity = %+v", id)
	}
	if id.Email != "user@example.test" || !id.EmailVerified {
		t.Fatalf("profile claims = %+v", id)
	}
}

func TestRelyingPartyRejectsCodeReplay(t *testing.T) {
	reg, sim, _ := relFixture(t)
	a, _ := NewAttempt()
	code, _ := driveAuth(t, reg, sim, a, "subject-1")
	if _, err := reg.Exchange(context.Background(), "corp", code, a); err != nil {
		t.Fatalf("first exchange: %v", err)
	}
	_, err := reg.Exchange(context.Background(), "corp", code, a)
	if !errors.Is(err, ErrProviderRejected) {
		t.Fatalf("replayed code = %v, want ErrProviderRejected", err)
	}
}

func TestRelyingPartyRejectsWrongVerifier(t *testing.T) {
	reg, sim, _ := relFixture(t)
	a, _ := NewAttempt()
	code, _ := driveAuth(t, reg, sim, a, "subject-1")
	other := a
	other.CodeVerifier = "a-different-verifier-value-that-is-long-enough-to-be-valid-0123456789"
	_, err := reg.Exchange(context.Background(), "corp", code, other)
	if !errors.Is(err, ErrProviderRejected) {
		t.Fatalf("wrong PKCE verifier = %v, want ErrProviderRejected", err)
	}
}

// Each fault corrupts only the ID token, while the token endpoint still answers
// 200. Every one of them must therefore surface as ErrTokenInvalid, never as
// ErrProviderRejected (that is reserved for a refused code) or ErrUnavailable.
func TestRelyingPartyFaultsAreRejected(t *testing.T) {
	cases := []struct {
		name  string
		fault oidcsim.Fault
	}{
		{"wrong nonce", oidcsim.FaultWrongNonce},
		{"wrong issuer claim", oidcsim.FaultWrongIssuer},
		{"wrong audience", oidcsim.FaultWrongAudience},
		{"expired", oidcsim.FaultExpired},
		{"bad signature", oidcsim.FaultBadSignature},
		{"issuer under alternate claim name", oidcsim.FaultAlternateIssuerClaim},
		{"missing id_token", oidcsim.FaultMissingIDToken},
		// Algorithms outside the pinned set are refused even with a valid
		// signature: HS256 is the algorithm-confusion forgery, RS512 is a real
		// RSA signature under an unlisted algorithm.
		{"hs256 algorithm confusion", oidcsim.FaultAlgHS256},
		{"rs512 outside the pinned set", oidcsim.FaultAlgRS512},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg, sim, _ := relFixture(t)
			a, _ := NewAttempt()
			code, _ := driveAuth(t, reg, sim, a, "subject-1")
			if err := sim.SetFault(tc.fault); err != nil {
				t.Fatal(err)
			}
			_, err := reg.Exchange(context.Background(), "corp", code, a)
			if !errors.Is(err, ErrTokenInvalid) {
				t.Fatalf("fault %s error = %v, want ErrTokenInvalid", tc.fault, err)
			}
			if errors.Is(err, ErrProviderRejected) || errors.Is(err, ErrUnavailable) {
				t.Fatalf("fault %s error = %v, must not be classed as rejection or outage", tc.fault, err)
			}
		})
	}
}

func TestRelyingPartyWrongCallbackIssuerIsDetected(t *testing.T) {
	reg, sim, _ := relFixture(t)
	a, _ := NewAttempt()
	if err := sim.SetFault(oidcsim.FaultCallbackIssuer); err != nil {
		t.Fatal(err)
	}
	_, iss := driveAuth(t, reg, sim, a, "subject-1")
	if CallbackIssuerOK(reg.entries["corp"].provider, iss) {
		t.Fatalf("callback iss %q accepted", iss)
	}
	if !CallbackIssuerOK(reg.entries["corp"].provider, "") {
		t.Fatal("absent iss must be allowed")
	}
}

// A provider that advertises iss support must always send it. Discovery reports
// that requirement, and a callback that omits iss is then refused by the
// identity layer. The simulator sends no iss under FaultCallbackNoIss.
func TestRelyingPartyAdvertisedIssIsRequired(t *testing.T) {
	reg, sim, _ := relFixture(t)
	required, err := reg.IssRequired(context.Background(), "corp")
	if err != nil {
		t.Fatalf("IssRequired: %v", err)
	}
	if !required {
		t.Fatal("discovery advertises iss support but IssRequired = false")
	}
	a, _ := NewAttempt()
	if err := sim.SetFault(oidcsim.FaultCallbackNoIss); err != nil {
		t.Fatal(err)
	}
	_, iss := driveAuth(t, reg, sim, a, "subject-1")
	if iss != "" {
		t.Fatalf("callback iss = %q, want none under FaultCallbackNoIss", iss)
	}
}

// A provider that does not advertise iss support may omit it, so the same
// callback is allowed by the discovery rule.
func TestRelyingPartyUnadvertisedIssIsOptional(t *testing.T) {
	reg, sim, _ := relFixtureWith(t, true)
	required, err := reg.IssRequired(context.Background(), "corp")
	if err != nil {
		t.Fatalf("IssRequired: %v", err)
	}
	if required {
		t.Fatal("discovery does not advertise iss support but IssRequired = true")
	}
	a, _ := NewAttempt()
	if err := sim.SetFault(oidcsim.FaultCallbackNoIss); err != nil {
		t.Fatal(err)
	}
	if _, iss := driveAuth(t, reg, sim, a, "subject-1"); iss != "" {
		t.Fatalf("callback iss = %q, want none", iss)
	}
}

func TestDiscoveryFailureIsRetriedNotCached(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer down.Close()
	reg := NewRegistry([]Provider{{
		ID: "corp", DisplayName: "Corp", Issuer: down.URL, ClientID: relClientID,
		ClientSecret: relSecret, Scopes: DefaultScopes, RedirectURI: relRedirect,
	}}, down.Client())
	a, _ := NewAttempt()
	for i := 0; i < 2; i++ {
		if _, err := reg.AuthURL(context.Background(), "corp", a); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("attempt %d = %v, want ErrUnavailable", i, err)
		}
	}
	if reg.entries["corp"].rp != nil {
		t.Fatal("failed discovery was cached")
	}
}

func TestUnknownProviderIsRejected(t *testing.T) {
	reg := NewRegistry(nil, nil)
	if _, err := reg.AuthURL(context.Background(), "nope", Attempt{}); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown provider = %v", err)
	}
}
