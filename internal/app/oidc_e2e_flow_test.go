package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
)

// Sign-in, identity linking, logout and unlinking over the real app and
// simulator.

// linkStart posts the link start for user and returns the status, the body and
// the binding cookie the browser must carry to the callback.
func linkStart(t *testing.T, e *oidcEnv, user *session, providerID, password string) (int, []byte, *http.Cookie) {
	t.Helper()
	status, hdr, body := sendJSON(t, user.client, http.MethodPost,
		e.base+"/api/oidc/"+providerID+"/link", map[string]string{"password": password}, user.headers(true))
	return status, body, bindingCookie(t, hdr)
}

// linkAccount links user to subject through the full link flow and asserts
// the success redirect.
func linkAccount(t *testing.T, e *oidcEnv, user *session, subject string) {
	t.Helper()
	status, body, binding := linkStart(t, e, user, e.providerID, e2ePassword)
	if status != http.StatusOK {
		t.Fatalf("link start = %d %s", status, body)
	}
	authURL := decodeObject(t, body)["authorization_url"].(string)
	loc := e.providerApprove(authURL, subject, "", "")
	st, hdr := e.callback(e.providerID, loc.Query(), binding, nil)
	q := assertRedirectTo(t, st, hdr, "/settings")
	if q.Get("oidc_linked") != "1" {
		t.Fatalf("link callback query = %v, want oidc_linked=1", q)
	}
}

// identityLinked reads GET /api/oidc/identity for user.
func identityLinked(t *testing.T, e *oidcEnv, user *session) bool {
	t.Helper()
	status, _, body := send(t, user.client, http.MethodGet, e.base+"/api/oidc/identity", nil, user.headers(false))
	if status != http.StatusOK {
		t.Fatalf("identity = %d %s", status, body)
	}
	v, _ := decodeObject(t, body)["linked"].(bool)
	return v
}

// usernameFor reads the signed-in user's name from /api/session.
func usernameFor(t *testing.T, e *oidcEnv, s *session) string {
	t.Helper()
	_, _, body := send(t, e.client, http.MethodGet, e.base+"/api/session", nil, s.headers(false))
	return decodeObject(t, body)["user"].(map[string]any)["username"].(string)
}

// userIDOf finds a user's id through the admin list.
func userIDOf(t *testing.T, e *oidcEnv, admin *session, username string) string {
	t.Helper()
	_, _, body := send(t, admin.client, http.MethodGet, e.base+"/api/users", nil, admin.headers(false))
	var out struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"users"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("users: %v %s", err, body)
	}
	for _, u := range out.Users {
		if u.Username == username {
			return u.ID
		}
	}
	t.Fatalf("user %s not found", username)
	return ""
}

// auditCount counts audit events with action and outcome by reading the
// instance database directly. The app exposes no audit endpoint to users, so
// this is the only way to assert that a change was recorded.
func auditCount(t *testing.T, e *oidcEnv, action, outcome string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(e.dataDir, datadir.DatabaseFile)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM audit_events WHERE action = ? AND outcome = ?", action, outcome).Scan(&n); err != nil {
		t.Fatalf("audit count: %v", err)
	}
	return n
}

func TestOIDCE2ESignInWithLinkedIdentityReturnsToRequestedPage(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")
	linkAccount(t, e, alice, "subject-alice")

	authURL, binding := e.startLogin(e.providerID, "/calls?page=2")
	loc := e.providerApprove(authURL, "subject-alice", "", "")
	status, hdr := e.callback(e.providerID, loc.Query(), binding, nil)
	if status != http.StatusSeeOther {
		t.Fatalf("callback = %d, want 303", status)
	}
	if got := hdr.Get("Location"); got != "/calls?page=2" {
		t.Fatalf("Location = %q, want /calls?page=2", got)
	}
	s := e.sessionFromCookie(sessionCookieFrom(t, hdr))
	if got := usernameFor(t, e, s); got != "alice" {
		t.Fatalf("signed in as %q, want alice", got)
	}
}

func TestOIDCE2ELinkRefusesWrongPasswordMissingCSRFAndNoSession(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")

	if status, _, _ := linkStart(t, e, alice, e.providerID, "wrong password here"); status != http.StatusForbidden {
		t.Fatalf("link with wrong password = %d, want 403", status)
	}
	if identityLinked(t, e, alice) {
		t.Fatal("wrong password still linked the account")
	}

	status, _, _ := sendJSON(t, alice.client, http.MethodPost,
		e.base+"/api/oidc/"+e.providerID+"/link", map[string]string{"password": e2ePassword}, alice.headers(false))
	if status != http.StatusForbidden {
		t.Fatalf("link without CSRF = %d, want 403", status)
	}

	status, _, _ = sendJSON(t, e.client, http.MethodPost,
		e.base+"/api/oidc/"+e.providerID+"/link", map[string]string{"password": e2ePassword}, nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("link without session = %d, want 401", status)
	}
}

// The link start re-checks the password through the same lockout as sign-in.
// Repeated wrong passwords lock the account even for a correct one, and the
// failures are audited.
func TestOIDCE2ELinkPasswordGuessesAreThrottled(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")

	for i := 0; i < 5; i++ {
		if status, _, _ := linkStart(t, e, alice, e.providerID, "wrong password here"); status != http.StatusForbidden {
			t.Fatalf("wrong guess %d = %d, want 403", i+1, status)
		}
	}
	status, hdr, body := sendJSON(t, alice.client, http.MethodPost,
		e.base+"/api/oidc/"+e.providerID+"/link", map[string]string{"password": e2ePassword}, alice.headers(true))
	if status != http.StatusTooManyRequests {
		t.Fatalf("correct password while locked = %d %s, want 429", status, body)
	}
	if hdr.Get("Retry-After") == "" {
		t.Fatal("throttled link start has no Retry-After")
	}
	if got := decodeObject(t, body)["error"].(map[string]any)["code"]; got != "throttled" {
		t.Fatalf("error code = %v, want throttled", got)
	}
	if identityLinked(t, e, alice) {
		t.Fatal("locked link start linked the account")
	}
	if n := auditCount(t, e, "user.oidc_link", "denied"); n == 0 {
		t.Fatal("throttled and failed link attempts were not audited")
	}
}

func TestOIDCE2ELinkCallbackFailsWhenSessionEnds(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")

	status, body, binding := linkStart(t, e, alice, e.providerID, e2ePassword)
	if status != http.StatusOK {
		t.Fatalf("link start = %d %s", status, body)
	}
	authURL := decodeObject(t, body)["authorization_url"].(string)

	if s, _, _ := send(t, e.client, http.MethodDelete, e.base+"/api/session", nil, alice.headers(true)); s != http.StatusNoContent {
		t.Fatalf("logout = %d", s)
	}
	loc := e.providerApprove(authURL, "subject-late", "", "")
	st, hdr := e.callback(e.providerID, loc.Query(), binding, nil)
	assertRedirectTo(t, st, hdr, "/settings")
	if got := oidcError(t, hdr); got != "state_invalid" {
		t.Fatalf("oidc_error = %q, want state_invalid", got)
	}
	// The session is gone, so the identity check itself must fail.
	if s, _, _ := send(t, e.client, http.MethodGet, e.base+"/api/oidc/identity", nil, alice.headers(false)); s != http.StatusUnauthorized {
		t.Fatalf("identity after logout = %d, want 401", s)
	}
}

func TestOIDCE2ELogoutRevokesSessionAndNewSignInIsFresh(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")
	linkAccount(t, e, alice, "subject-alice")

	if s, _, body := send(t, e.client, http.MethodGet, e.base+"/api/session", nil, alice.headers(false)); s != http.StatusOK {
		t.Fatalf("session before logout = %d %s", s, body)
	}
	if s, _, _ := send(t, e.client, http.MethodDelete, e.base+"/api/session", nil, alice.headers(true)); s != http.StatusNoContent {
		t.Fatalf("logout = %d", s)
	}
	if s, _, _ := send(t, e.client, http.MethodGet, e.base+"/api/session", nil, alice.headers(false)); s != http.StatusUnauthorized {
		t.Fatalf("session after logout = %d, want 401", s)
	}

	status, _, sess := e.completeLogin("subject-alice", "")
	if status != http.StatusSeeOther || sess == nil {
		t.Fatalf("re-sign-in = %d, session=%v", status, sess != nil)
	}
	if sess.Value == alice.token {
		t.Fatal("re-sign-in reused the revoked session token")
	}
}

func TestOIDCE2EUnlinkRulesAndLocalLoginStillWorks(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")
	linkAccount(t, e, alice, "subject-alice")

	if s, _, _ := send(t, e.client, http.MethodDelete, e.base+"/api/oidc/identity", nil, alice.headers(false)); s != http.StatusForbidden {
		t.Fatalf("unlink without CSRF = %d, want 403", s)
	}
	if s, _, _ := send(t, e.client, http.MethodDelete, e.base+"/api/oidc/identity", nil, alice.headers(true)); s != http.StatusNoContent {
		t.Fatalf("unlink = %d, want 204", s)
	}
	if identityLinked(t, e, alice) {
		t.Fatal("still linked after unlink")
	}
	if s, _, _ := send(t, e.client, http.MethodDelete, e.base+"/api/oidc/identity", nil, alice.headers(true)); s != http.StatusNotFound {
		t.Fatalf("second unlink = %d, want 404 not_linked", s)
	}
	login(t, e.client, e.base, "alice")
}

func TestOIDCE2EOIDCOnlyAccountCannotUnlinkOrPasswordLogin(t *testing.T) {
	e := startOIDC(t, providerSpec{id: "sim", allowSignup: true})
	status, _, sess := e.completeLogin("subject-signup", "signup@example.test")
	if status != http.StatusSeeOther || sess == nil {
		t.Fatalf("signup sign-in = %d", status)
	}
	signed := e.sessionFromCookie(sess)
	username := usernameFor(t, e, signed)

	s, _, body := send(t, e.client, http.MethodDelete, e.base+"/api/oidc/identity", nil, signed.headers(true))
	if s != http.StatusConflict || !strings.Contains(string(body), "password_required") {
		t.Fatalf("unlink OIDC-only = %d %s, want 409 password_required", s, body)
	}
	for _, pw := range []string{"not-the-password-123", e2ePassword} {
		st, _, _ := sendJSON(t, e.client, http.MethodPost, e.base+"/api/session",
			map[string]string{"username": username, "password": pw}, nil)
		if st != http.StatusUnauthorized {
			t.Fatalf("password %q for OIDC-only account = %d, want 401", pw, st)
		}
	}
}

func TestOIDCE2EAdminUnlinkRBACAndAudit(t *testing.T) {
	e := startOIDC(t)
	alice := createUser(t, e.admin, "alice")
	bob := createUser(t, e.admin, "bob")
	linkAccount(t, e, alice, "subject-alice")
	aliceID := userIDOf(t, e, e.admin, "alice")
	path := e.base + "/api/users/" + aliceID + "/oidc"

	if s, _, _ := send(t, e.client, http.MethodDelete, path, nil, bob.headers(true)); s != http.StatusForbidden {
		t.Fatalf("user unlinks another = %d, want 403", s)
	}
	if !identityLinked(t, e, alice) {
		t.Fatal("forbidden unlink still removed the link")
	}
	if s, _, _ := send(t, e.client, http.MethodDelete, path, nil, e.admin.headers(false)); s != http.StatusForbidden {
		t.Fatalf("admin unlink without CSRF = %d, want 403", s)
	}
	if s, _, _ := send(t, e.client, http.MethodDelete, path, nil, e.admin.headers(true)); s != http.StatusNoContent {
		t.Fatalf("admin unlink = %d, want 204", s)
	}
	if identityLinked(t, e, alice) {
		t.Fatal("admin unlink did not remove the link")
	}
	if n := auditCount(t, e, "user.oidc_unlink", "success"); n < 1 {
		t.Fatalf("admin unlink not audited (count %d)", n)
	}
}
