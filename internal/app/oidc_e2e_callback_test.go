package app

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/oidcsim"
)

// Callback-side behavior of the OIDC flow over real HTTP: state, binding,
// provider mix-up, replay, claim validation, signup, duplicate email, deny,
// provider outage and redirect safety. Every assertion names its exact code.

// beginLogin starts a sign-in and approves it at the simulator. It returns the
// callback query and the binding cookie. The approval is not yet delivered.
func beginLogin(t *testing.T, e *oidcEnv, subject, email string) (url.Values, *http.Cookie) {
	t.Helper()
	authURL, binding := e.startLogin(e.providerID, "/")
	loc := e.providerApprove(authURL, subject, email, "Sim User")
	return loc.Query(), binding
}

// wantCallbackError asserts the callback redirected to / with exactly code and
// no session.
func wantCallbackError(t *testing.T, status int, hdr http.Header, code string) {
	t.Helper()
	assertRedirectTo(t, status, hdr, "/")
	if got := oidcError(t, hdr); got != code {
		t.Fatalf("oidc_error = %q, want %q", got, code)
	}
	if sessionCookieFrom(t, hdr) != nil {
		t.Fatalf("%s produced a session", code)
	}
}

func TestOIDCE2EMissingBindingCookieIsStateInvalid(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	q, _ := beginLogin(t, e, "subject-nobinding", "nb@example.test")
	status, hdr := e.callback(e.providerID, q, nil, nil)
	wantCallbackError(t, status, hdr, "state_invalid")
}

func TestOIDCE2EBindingFromAnotherFlowIsStateInvalid(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	q, _ := beginLogin(t, e, "subject-a", "a@example.test")
	_, otherBinding := beginLogin(t, e, "subject-b", "b@example.test")
	status, hdr := e.callback(e.providerID, q, otherBinding, nil)
	wantCallbackError(t, status, hdr, "state_invalid")
}

func TestOIDCE2EForgedMissingAndEmptyStateAreStateInvalid(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	cases := map[string]url.Values{
		"missing state": {"code": {"x"}},
		"empty state":   {"code": {"x"}, "state": {""}},
		"forged state":  {"code": {"x"}, "state": {strings.Repeat("f", 43)}},
	}
	for name, q := range cases {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			_, binding := beginLogin(t, e, "subject-"+strings.ReplaceAll(name, " ", "-"), "")
			status, hdr := e.callback(e.providerID, q, binding, nil)
			wantCallbackError(t, status, hdr, "state_invalid")
		})
	}
}

// A finished sign-in cannot be presented again: the state is single use.
func TestOIDCE2EStateReplayIsStateInvalid(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	q, binding := beginLogin(t, e, "subject-replay", "replay@example.test")
	status, hdr := e.callback(e.providerID, q, binding, nil)
	if status != http.StatusSeeOther || oidcError(t, hdr) != "" || sessionCookieFrom(t, hdr) == nil {
		t.Fatalf("first callback did not sign in: %d oidc_error=%q", status, oidcError(t, hdr))
	}
	status, hdr = e.callback(e.providerID, q, binding, nil)
	wantCallbackError(t, status, hdr, "state_invalid")
}

// The authorization code is spent on first use. The state is spent too, so a
// second delivery is refused before the code is even presented.
func TestOIDCE2ECodeReplayIsRefused(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	q, binding := beginLogin(t, e, "subject-code", "code@example.test")
	if status, hdr := e.callback(e.providerID, q, binding, nil); status != http.StatusSeeOther || sessionCookieFrom(t, hdr) == nil {
		t.Fatalf("first delivery did not sign in: %d", status)
	}
	status, hdr := e.callback(e.providerID, q, binding, nil)
	wantCallbackError(t, status, hdr, "state_invalid")
}

// Mix-up (RFC 9207): the callback names an issuer other than the configured
// one. The state is valid, so the refusal is the issuer check: token_invalid.
func TestOIDCE2EMixUpIssuerIsTokenInvalid(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	q, binding := beginLogin(t, e, "subject-mix", "mix@example.test")
	q.Set("iss", "https://attacker.example")
	status, hdr := e.callback(e.providerID, q, binding, nil)
	wantCallbackError(t, status, hdr, "token_invalid")
}

// The simulator's callback-iss fault sends a wrong iss on the redirect while
// the token stays correct. The same issuer check must refuse it.
func TestOIDCE2ECallbackIssuerFaultIsTokenInvalid(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	e.fault(oidcsim.FaultCallbackIssuer)
	q, binding := beginLogin(t, e, "subject-iss", "iss@example.test")
	status, hdr := e.callback(e.providerID, q, binding, nil)
	wantCallbackError(t, status, hdr, "token_invalid")
}

// The simulator advertises RFC 9207 support by default. A callback that omits
// iss from such a provider is not from its flow, so it is refused with no
// session and the identity is not linked.
func TestOIDCE2ECallbackWithoutIssIsRefusedWhenAdvertised(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	e.fault(oidcsim.FaultCallbackNoIss)
	q, binding := beginLogin(t, e, "subject-noiss", "noiss@example.test")
	status, hdr := e.callback(e.providerID, q, binding, nil)
	wantCallbackError(t, status, hdr, "token_invalid")
	if sessionCookieFrom(t, hdr) != nil {
		t.Fatal("callback without iss produced a session")
	}
}

// Each token fault corrupts only the ID token. Each must be token_invalid with
// no session. The fault is set before the approval so the token is the bad one.
func TestOIDCE2ETokenFaultsAreTokenInvalid(t *testing.T) {
	faults := []struct {
		name  string
		fault oidcsim.Fault
	}{
		{"wrong_nonce", oidcsim.FaultWrongNonce},
		{"wrong_issuer_claim", oidcsim.FaultWrongIssuer},
		{"wrong_audience", oidcsim.FaultWrongAudience},
		{"expired", oidcsim.FaultExpired},
		{"bad_signature", oidcsim.FaultBadSignature},
		{"alternate_issuer_claim", oidcsim.FaultAlternateIssuerClaim},
		{"missing_id_token", oidcsim.FaultMissingIDToken},
	}
	for _, tc := range faults {
		t.Run(tc.name, func(t *testing.T) {
			e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
			e.fault(tc.fault)
			q, binding := beginLogin(t, e, "subject-"+tc.name, "t@example.test")
			status, hdr := e.callback(e.providerID, q, binding, nil)
			wantCallbackError(t, status, hdr, "token_invalid")
		})
	}
}

// A signup-disabled provider refuses an unknown identity with not_linked.
// The simulator's email matches no local account, so this is the signup-off
// path with a fresh identity.
func TestOIDCE2EUnknownIdentityWithSignupOffIsNotLinked(t *testing.T) {
	e := startOIDC(t)
	status, hdr, sess := e.completeLogin("subject-unknown", "nobody@example.test")
	assertRedirectTo(t, status, hdr, "/")
	if got := oidcError(t, hdr); got != "not_linked" {
		t.Fatalf("oidc_error = %q, want not_linked", got)
	}
	if sess != nil {
		t.Fatal("unknown identity produced a session")
	}
}

// An email match alone never links an existing account. With signup off the
// identity is refused as not_linked. With signup on a new account is created,
// and it is never alice.
func TestOIDCE2EDuplicateEmailNeverLinksExistingAccount(t *testing.T) {
	t.Run("signup_off", func(t *testing.T) {
		e := startOIDC(t, providerSpec{id: "sim", allowSignup: false})
		alice := createUser(t, e.admin, "alice")
		// The simulator reports alice's exact email. Matching on email must
		// not attach the identity to her account.
		status, hdr, sess := e.completeLogin("subject-dup", "alice@example.test")
		wantCallbackError(t, status, hdr, "not_linked")
		if sess != nil {
			t.Fatal("signup off: duplicate email produced a session")
		}
		if identityLinked(t, e, alice) {
			t.Fatal("email match linked the existing account")
		}
	})

	t.Run("signup_on", func(t *testing.T) {
		e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
		alice := createUser(t, e.admin, "alice")
		status, hdr, sess := e.completeLogin("subject-dup", "alice@example.test")
		if status != http.StatusSeeOther || oidcError(t, hdr) != "" {
			t.Fatalf("signup on: callback = %d oidc_error=%q, want a session", status, oidcError(t, hdr))
		}
		if sess == nil {
			t.Fatal("signup on: no session for the new account")
		}
		if got := usernameFor(t, e, e.sessionFromCookie(sess)); got == "alice" || got == "" {
			t.Fatalf("duplicate email signed in as %q, want a new account", got)
		}
		if identityLinked(t, e, alice) {
			t.Fatal("email match linked the existing account")
		}
	})
}

// Signup creates a new password-less user-role account under a sanitized name,
// never the name of an existing account.
func TestOIDCE2ESignupCreatesNewAccount(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	alice := createUser(t, e.admin, "alice")
	status, hdr, sess := e.completeLogin("subject-new", "alice@example.test")
	if status != http.StatusSeeOther || sess == nil {
		t.Fatalf("signup = %d oidc_error=%q", status, oidcError(t, hdr))
	}
	created := e.sessionFromCookie(sess)
	name := usernameFor(t, e, created)
	if name == "alice" || name == "" {
		t.Fatalf("signup username = %q, want a new non-empty name", name)
	}
	if identityLinked(t, e, alice) {
		t.Fatal("signup linked the existing account")
	}
}

func TestOIDCE2EProviderDenyIsProviderError(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	authURL, binding := e.startLogin(e.providerID, "/")
	loc := e.providerDeny(authURL)
	status, hdr := e.callback(e.providerID, loc.Query(), binding, nil)
	wantCallbackError(t, status, hdr, "provider_error")
}

// With the provider down, sign-in reports unavailable while local password
// login keeps working.
func TestOIDCE2EProviderOutageLeavesLocalLoginWorking(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	e.simSrv.Close()

	status, _, body := send(t, e.client, http.MethodGet, e.base+"/api/oidc/"+e.providerID+"/login", nil, nil)
	if status != http.StatusServiceUnavailable || !strings.Contains(string(body), "unavailable") {
		t.Fatalf("login with provider down = %d %s, want 503 unavailable", status, body)
	}
	// Local login is unaffected by the outage: exactly 200 with a session cookie.
	s, hdr, b := sendJSON(t, e.client, http.MethodPost, e.base+"/api/session",
		map[string]string{"username": "admin", "password": e2ePassword}, nil)
	if s != http.StatusOK {
		t.Fatalf("local login during outage = %d %s, want 200", s, b)
	}
	if sessionCookieFrom(t, hdr) == nil {
		t.Fatal("local login during outage set no session cookie")
	}
}

// return_to must be a same-origin relative path. Anything else becomes "/" and
// the flow still completes.
func TestOIDCE2EReturnToIsSameOriginOnly(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	bad := []string{"https://evil.example/", "//evil.example/", "/\\evil.example", "javascript:alert(1)"}
	for _, target := range bad {
		authURL, binding := e.startLogin(e.providerID, target)
		loc := e.providerApprove(authURL, "subject-rt-"+strings.ReplaceAll(target, "/", "_"), "rt@example.test", "")
		status, hdr := e.callback(e.providerID, loc.Query(), binding, nil)
		if status != http.StatusSeeOther {
			t.Fatalf("return_to %q: callback = %d", target, status)
		}
		if got := hdr.Get("Location"); got != "/" {
			t.Fatalf("return_to %q: Location = %q, want /", target, got)
		}
	}
}

func TestOIDCE2EUnknownProviderIsNotFoundOnStartAndStateInvalidOnCallback(t *testing.T) {
	e := startOIDC(t)
	status, _, _ := send(t, e.client, http.MethodGet, e.base+"/api/oidc/nope/login", nil, nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown provider login = %d, want 404", status)
	}
	binding := &http.Cookie{Name: "callharbor_oidc_binding", Value: "z"}
	st, hdr := e.callback("nope", url.Values{"code": {"x"}, "state": {"y"}}, binding, nil)
	wantCallbackError(t, st, hdr, "state_invalid")
}
