package aiprofile

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// rawCall sends body exactly as written. fixture.call JSON-encodes its body,
// which would wrap a raw body in a JSON string and test the wrong thing.
func rawCall(g grantFixture, method, path, body string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.30:5555"
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set(identity.CSRFHeader, csrf)
	}
	rec := httptest.NewRecorder()
	g.mux.ServeHTTP(rec, req)
	return rec
}

// deniedRows returns the denied audit rows for an action.
func deniedRows(t *testing.T, f fixture, action string) int {
	t.Helper()
	return outcomeRows(t, f, action, "denied")
}

// successRows returns the success audit rows for an action.
func successRows(t *testing.T, f fixture, action string) int {
	t.Helper()
	return outcomeRows(t, f, action, "success")
}

// outcomeRows counts audit rows for an action with the given outcome.
func outcomeRows(t *testing.T, f fixture, action, outcome string) int {
	t.Helper()
	rows, err := f.store.ListAuditEvents(context.Background(), storage.AuditFilter{}, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range rows {
		if e.Action == action && e.Outcome == outcome {
			n++
		}
	}
	return n
}

// TestInstallationDefaultRefusalsAreAudited: a malformed body, an invalid id and
// a profile the admin does not own are each refused with invalid_input, audited
// as denied, and change nothing.
func TestInstallationDefaultRefusalsAreAudited(t *testing.T) {
	g := newGrantFixture(t)
	const action = "ai_profile.installation_default"
	url := "/api/v1/admin/ai-profile-default"

	bad := []struct {
		name string
		body string
	}{
		{"malformed json", `{"profile_id":`},
		{"unknown field", `{"profile_id":null,"extra":1}`},
		{"invalid id", `{"profile_id":"not a profile id!"}`},
		{"unknown profile", `{"profile_id":"ai_does_not_exist"}`},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			before := deniedRows(t, g.fixture, action)
			rec := rawCall(g, http.MethodPut, url, c.body, g.adminCookie, g.adminCSRF)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if got := deniedRows(t, g.fixture, action); got != before+1 {
				t.Fatalf("denied rows = %d, want %d", got, before+1)
			}
		})
	}

	// Nothing was stored by any refusal.
	def, err := g.store.GetInstallationAIDefault(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if def.ProfileID != "" {
		t.Fatalf("refused write stored default %q", def.ProfileID)
	}
}

// TestInstallationDefaultNonAdminGetIsForbidden: a plain user cannot read the
// installation default, and the refusal is an error, not a leak.
func TestInstallationDefaultNonAdminGetIsForbidden(t *testing.T) {
	g := newGrantFixture(t)
	if rec := g.call(t, http.MethodGet, "/api/v1/admin/ai-profile-default", nil, g.userCookie, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("user get default = %d, want 403", rec.Code)
	}
}

// TestEndpointPolicyRefusalIsAudited: an unknown access value is refused and
// audited as denied under the endpoint policy action.
func TestEndpointPolicyRefusalIsAudited(t *testing.T) {
	g := newGrantFixture(t)
	const action = "ai_endpoint_policy.update"
	before := deniedRows(t, g.fixture, action)
	rec := rawCall(g, http.MethodPut, "/api/v1/admin/ai-endpoint-policy", `{"access":"everyone"}`, g.adminCookie, g.adminCSRF)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if got := deniedRows(t, g.fixture, action); got != before+1 {
		t.Fatalf("denied rows = %d, want %d", got, before+1)
	}
	pol, err := g.store.GetAIEndpointPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The fixture migrates an empty installation, so the stored default is administrators.
	if pol.Access != storage.AIPrivateAccessAdministrators {
		t.Fatalf("refused write changed access to %q", pol.Access)
	}
}
