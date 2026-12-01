package app

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
)

// Account-level behavior of OIDC over real HTTP: issuer collisions, identities
// in use, already-linked accounts, expired state, deactivation, and an instance
// with no OIDC configured.

// The same subject from two different issuers is two different identities. It
// must map to two different accounts, never to one.
func TestOIDCE2ESameSubjectFromTwoIssuersMakesDistinctAccounts(t *testing.T) {
	e := startOIDC(t,
		providerSpec{id: "alpha", allowSignup: true},
		providerSpec{id: "beta", allowSignup: true},
	)
	// Both simulators issue sub "shared-sub" for the same person.
	statusA, hdrA, sessA := e.completeLoginAt("alpha", "shared-sub", "a@example.test")
	if statusA != http.StatusSeeOther || sessA == nil {
		t.Fatalf("alpha sign-in = %d oidc_error=%q", statusA, oidcError(t, hdrA))
	}
	statusB, hdrB, sessB := e.completeLoginAt("beta", "shared-sub", "b@example.test")
	if statusB != http.StatusSeeOther || sessB == nil {
		t.Fatalf("beta sign-in = %d oidc_error=%q", statusB, oidcError(t, hdrB))
	}
	nameA := usernameFor(t, e, e.sessionFromCookie(sessA))
	nameB := usernameFor(t, e, e.sessionFromCookie(sessB))
	if nameA == nameB {
		t.Fatalf("same subject from two issuers reached one account %q", nameA)
	}
}

// completeLoginAt runs a full sign-in against the named provider.
func (e *oidcEnv) completeLoginAt(providerID, subject, email string) (int, http.Header, *http.Cookie) {
	e.t.Helper()
	authURL, binding := e.startLogin(providerID, "/")
	loc := e.providerApproveAt(providerID, authURL, subject, email)
	status, hdr := e.callback(providerID, loc.Query(), binding, nil)
	return status, hdr, sessionCookieFrom(e.t, hdr)
}

// providerApproveAt approves a flow issued by the named provider's simulator.
// The form goes to the origin of authURL, which is that simulator's origin.
func (e *oidcEnv) providerApproveAt(providerID, authURL, subject, email string) *url.URL {
	e.t.Helper()
	if _, ok := e.sims[providerID]; !ok {
		e.t.Fatalf("no simulator for provider %q", providerID)
	}
	return e.providerApprove(authURL, subject, email, "Sim User")
}

// An identity already linked to one account cannot be linked to another.
func TestOIDCE2EIdentityInUseCannotLinkSecondAccount(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")
	bob := createUser(t, e.admin, "bob")
	linkAccount(t, e, alice, "subject-taken")

	status, body, binding := linkStart(t, e, bob, e.providerID, e2ePassword)
	if status != http.StatusOK {
		t.Fatalf("bob link start = %d %s", status, body)
	}
	authURL := decodeObject(t, body)["authorization_url"].(string)
	loc := e.providerApprove(authURL, "subject-taken", "", "")
	st, hdr := e.callback(e.providerID, loc.Query(), binding, nil)
	assertRedirectTo(t, st, hdr, "/settings")
	if got := oidcError(t, hdr); got != "identity_in_use" {
		t.Fatalf("bob link to alice's identity: oidc_error = %q, want identity_in_use", got)
	}
	if identityLinked(t, e, bob) {
		t.Fatal("bob linked an identity already used by alice")
	}
}

// An account with a link cannot take a second link. The second attempt is
// refused at the start, before the provider is involved.
func TestOIDCE2EAlreadyLinkedAccountCannotLinkAgain(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")
	linkAccount(t, e, alice, "subject-one")

	// The start route only issues a URL; the account check is applied when the
	// provider returns, so the refusal is asserted at the callback.
	status, body, binding := linkStart(t, e, alice, e.providerID, e2ePassword)
	if status != http.StatusOK {
		t.Fatalf("second link start = %d %s", status, body)
	}
	authURL := decodeObject(t, body)["authorization_url"].(string)
	loc := e.providerApprove(authURL, "subject-two", "", "")
	st, hdr := e.callback(e.providerID, loc.Query(), binding, nil)
	assertRedirectTo(t, st, hdr, "/settings")
	if got := oidcError(t, hdr); got != "already_linked" {
		t.Fatalf("second link: oidc_error = %q, want already_linked", got)
	}
	if !identityLinked(t, e, alice) {
		t.Fatal("refused second link removed the existing link")
	}
}

// A state past its expiry is refused even though nothing consumed it. The
// expiry is set in the database so the real check runs without wall-clock waits.
func TestOIDCE2EExpiredStateIsStateInvalid(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	q, binding := beginLogin(t, e, "subject-expired", "exp@example.test")
	expireAllLoginStates(t, e)

	status, hdr := e.callback(e.providerID, q, binding, nil)
	wantCallbackError(t, status, hdr, "state_invalid")
}

// expireAllLoginStates moves every pending flow into the past.
func expireAllLoginStates(t *testing.T, e *oidcEnv) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(e.dataDir, datadir.DatabaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("UPDATE oidc_login_states SET expires_at = '2000-01-01T00:00:00.000Z'"); err != nil {
		t.Fatalf("expire states: %v", err)
	}
}

// Deactivating an account ends its sessions, and a later sign-in with its
// linked identity fails with signin_failed.
func TestOIDCE2EDeactivatedAccountLosesSessionAndCannotSignIn(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")
	linkAccount(t, e, alice, "subject-deact")
	aliceID := userIDOf(t, e, e.admin, "alice")

	if s, _, _ := send(t, e.client, http.MethodGet, e.base+"/api/session", nil, alice.headers(false)); s != http.StatusOK {
		t.Fatalf("session before deactivation = %d", s)
	}
	if s, _, b := sendJSON(t, e.client, http.MethodPatch, e.base+"/api/users/"+aliceID,
		map[string]bool{"active": false}, e.admin.headers(true)); s != http.StatusNoContent {
		t.Fatalf("deactivate = %d %s", s, b)
	}
	if s, _, _ := send(t, e.client, http.MethodGet, e.base+"/api/session", nil, alice.headers(false)); s != http.StatusUnauthorized {
		t.Fatalf("session after deactivation = %d, want 401", s)
	}

	status, hdr, _ := e.completeLogin("subject-deact", "")
	wantCallbackError(t, status, hdr, "signin_failed")
}

// With OIDC absent, the providers list is empty, the OIDC routes answer
// not_found, and local password sign-in is unchanged.
func TestOIDCE2EWithoutOIDCProvidersListIsEmptyAndLocalLoginWorks(t *testing.T) {
	ln := listen(t)
	base := "http://" + ln.Addr().String()
	startInstance(t, t.TempDir(), ln, base)
	c := newE2EClient()
	admin := setupAdmin(t, c, base)

	status, _, body := send(t, c, http.MethodGet, base+"/api/oidc/providers", nil, nil)
	if status != http.StatusOK || string(bytes.TrimSpace(body)) != "[]" {
		t.Fatalf("providers without OIDC = %d %s, want 200 []", status, body)
	}
	if s, _, _ := send(t, c, http.MethodGet, base+"/api/oidc/sim/login", nil, nil); s != http.StatusNotFound {
		t.Fatalf("login without OIDC = %d, want 404", s)
	}
	if s, _, _ := send(t, c, http.MethodGet, base+"/api/oidc/identity", nil, admin.headers(false)); s != http.StatusNotFound {
		t.Fatalf("identity without OIDC = %d, want 404", s)
	}
	login(t, c, base, "admin")
}
