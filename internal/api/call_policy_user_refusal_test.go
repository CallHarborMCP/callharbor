package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/identity"
)

// putJSONPath sends a JSON PUT to any path with optional session and CSRF.
func putJSONPath(t *testing.T, mux http.Handler, path, body string, ck *http.Cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if ck != nil {
		req.AddCookie(ck)
	}
	if csrf != "" {
		req.Header.Set(identity.CSRFHeader, csrf)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestUserCallPolicyMalformedBodyIsAuditedDenied: a malformed per-user body is
// refused with invalid_input and leaves one denied row that names the target.
// The defaults route shares this decoder and is covered in its own test.
func TestUserCallPolicyMalformedBodyIsAuditedDenied(t *testing.T) {
	f := newFixture(t)
	ck, csrf := admSeedAdmin(t, f)

	rec := putJSONPath(t, f.mux, "/api/v1/users/alice/call-policy", `{"surprise":true}`, ck, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed put = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if errCode(t, rec) != "invalid_input" {
		t.Fatalf("code = %q, want invalid_input", errCode(t, rec))
	}
	var n int
	var target string
	if err := f.raw.QueryRow(
		`SELECT COUNT(*), COALESCE(MAX(target_user_id), '') FROM audit_events
		 WHERE action = 'user_call_policy.update' AND outcome = 'denied'`,
	).Scan(&n, &target); err != nil {
		t.Fatal(err)
	}
	if n != 1 || target != "alice" {
		t.Fatalf("denied rows = %d target = %q, want 1 and alice", n, target)
	}
}

// TestUserCallPolicyUnknownUserKeepsTargetNull: an administrator refused for an
// unknown user id still gets a denied row, with the id in resource_id and the
// target left NULL, so the foreign key is not violated.
func TestUserCallPolicyUnknownUserKeepsTargetNull(t *testing.T) {
	f := newFixture(t)
	ck, csrf := admSeedAdmin(t, f)

	rec := putJSONPath(t, f.mux, "/api/v1/users/ghost/call-policy", `{"surprise":true}`, ck, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("put = %d %s, want 400", rec.Code, rec.Body.String())
	}
	var n int
	var resource string
	var target *string
	if err := f.raw.QueryRow(
		`SELECT COUNT(*), COALESCE(MAX(resource_id), ''), MAX(target_user_id) FROM audit_events
		 WHERE action = 'user_call_policy.update' AND outcome = 'denied'`,
	).Scan(&n, &resource, &target); err != nil {
		t.Fatal(err)
	}
	if n != 1 || resource != "ghost" || target != nil {
		t.Fatalf("denied rows = %d resource = %q target = %v, want 1, ghost, NULL", n, resource, target)
	}
}
