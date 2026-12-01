package app

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Provider sign-in must not run before first-time setup. With signup on and no
// accounts, a provider sign-in would otherwise create the first account, which
// bypasses the setup flow that makes the first user an administrator.

// setupRequired reads GET /api/setup without a session.
func setupRequired(t *testing.T, e *oidcEnv) bool {
	t.Helper()
	status, _, body := send(t, e.client, http.MethodGet, e.base+"/api/setup", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/setup = %d %s", status, body)
	}
	v, ok := decodeObject(t, body)["setup_required"].(bool)
	if !ok {
		t.Fatalf("setup_required missing: %s", body)
	}
	return v
}

func TestOIDCE2ESetupPendingRefusesSignInAndCreatesNoUser(t *testing.T) {
	e := startOIDCEnv(t, false, providerSpec{id: "sim", allowSignup: true})
	if !setupRequired(t, e) {
		t.Fatal("fresh instance reports setup complete")
	}

	// Starting a login is refused: a full-page navigation returns to / with
	// the setup_required code and no provider redirect.
	status, hdr, body := send(t, e.client, http.MethodGet,
		e.base+"/api/oidc/"+e.providerID+"/login", nil, nil)
	if status != http.StatusSeeOther {
		t.Fatalf("login while setup pending = %d %s, want 303", status, body)
	}
	wantCallbackError(t, status, hdr, "setup_required")
	if bindingCookie(t, hdr) != nil {
		t.Fatal("refused login still set a binding cookie")
	}

	// The provider list is empty, so the web app offers no sign-in button.
	status, _, body = send(t, e.client, http.MethodGet, e.base+"/api/oidc/providers", nil, nil)
	if status != http.StatusOK || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("providers while setup pending = %d %s, want 200 []", status, body)
	}

	// A callback with any state is refused before the state is consumed, so no
	// account is created and no session is issued.
	q := url.Values{"state": {"forged"}, "code": {"x"}}
	cbStatus, cbHdr := e.callback(e.providerID, q, nil, nil)
	wantCallbackError(t, cbStatus, cbHdr, "setup_required")

	if !setupRequired(t, e) {
		t.Fatal("refused sign-in created an account: setup is no longer pending")
	}
}

func TestOIDCE2EProviderSignInWorksAfterSetup(t *testing.T) {
	e := startOIDCEnv(t, false, providerSpec{id: "sim", allowSignup: true})
	e.admin = setupAdmin(t, e.client, e.base)
	if setupRequired(t, e) {
		t.Fatal("setup still pending after POST /api/setup")
	}

	status, hdr, sess := e.completeLogin("subject-after-setup", "after@example.test")
	if status != http.StatusSeeOther {
		t.Fatalf("callback after setup = %d, want 303", status)
	}
	if got := oidcError(t, hdr); got != "" {
		t.Fatalf("callback after setup carried oidc_error %q", got)
	}
	if sess == nil {
		t.Fatal("sign-in after setup produced no session")
	}
	s := e.sessionFromCookie(sess)
	if got := usernameFor(t, e, s); got == "admin" || got == "" {
		t.Fatalf("signed in as %q, want a new standard account", got)
	}
}
