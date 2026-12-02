package aiprofile

import (
	"context"
	"net/http"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// deniedAuditRows returns every denied row for an action, newest first (the
// order ListAuditEvents returns), so rows[0] is the refusal a test just made.
func deniedAuditRows(t *testing.T, f fixture, action string) []storage.AuditRow {
	t.Helper()
	rows, err := f.store.ListAuditEvents(context.Background(), storage.AuditFilter{}, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	var out []storage.AuditRow
	for _, e := range rows {
		if e.Action == action && e.Outcome == "denied" {
			out = append(out, e)
		}
	}
	return out
}

// TestAdminRoutesRefuseNonAdminWithDeniedRow: a plain user who writes an
// installation default or an endpoint policy is refused with 403, and the refusal
// leaves one denied row under the user's own role. The old helper always wrote
// "admin", so the role is what this checks.
func TestAdminRoutesRefuseNonAdminWithDeniedRow(t *testing.T) {
	g := newGrantFixture(t)
	cases := []struct {
		name, action, method, path, body string
	}{
		{"installation default", "ai_profile.installation_default", http.MethodPut, "/api/v1/admin/ai-profile-default", `{"profile_id":null}`},
		{"endpoint policy", "ai_endpoint_policy.update", http.MethodPut, "/api/v1/admin/ai-endpoint-policy", `{"access":"all_users"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := len(deniedAuditRows(t, g.fixture, c.action))
			rec := rawCall(g, c.method, c.path, c.body, g.userCookie, g.userCSRF)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rec.Code)
			}
			rows := deniedAuditRows(t, g.fixture, c.action)
			if len(rows) != before+1 {
				t.Fatalf("denied rows = %d, want %d", len(rows), before+1)
			}
			got := rows[0]
			if got.ActorRole != "user" {
				t.Fatalf("actor role = %q, want user: a refusal records the caller's real role", got.ActorRole)
			}
		})
	}
}

// TestAdminReadRefusalIsNotAudited: a refused read changes nothing, so it writes
// no row. This pins the rule that only mutating refusals are audited.
func TestAdminReadRefusalIsNotAudited(t *testing.T) {
	g := newGrantFixture(t)
	before := len(deniedAuditRows(t, g.fixture, "ai_endpoint_policy.update"))
	if rec := g.call(t, http.MethodGet, "/api/v1/admin/ai-endpoint-policy", nil, g.userCookie, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("user get = %d, want 403", rec.Code)
	}
	if got := len(deniedAuditRows(t, g.fixture, "ai_endpoint_policy.update")); got != before {
		t.Fatalf("read refusal wrote %d rows, want none", got-before)
	}
}

// TestGrantRefusalsAreAuditedWithRealRole: each grant refusal leaves one denied
// row. A plain user is refused on list, grant and revoke under the user role. A
// non-owner administrator is refused as not found under the admin role.
func TestGrantRefusalsAreAuditedWithRealRole(t *testing.T) {
	g := newGrantFixture(t)
	base := "/api/v1/ai-profiles/" + g.profileID + "/grants"

	before := len(deniedAuditRows(t, g.fixture, actionGrantGrant))
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, g.userCookie, g.userCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("user grant: %d, want 403", rec.Code)
	}
	rows := deniedAuditRows(t, g.fixture, actionGrantGrant)
	if len(rows) != before+1 {
		t.Fatalf("user grant denied rows = %d, want %d", len(rows), before+1)
	}
	if rows[0].ActorRole != "user" {
		t.Fatalf("user grant role = %q, want user", rows[0].ActorRole)
	}

	beforeList := len(deniedAuditRows(t, g.fixture, actionGrantList))
	if rec := g.call(t, http.MethodGet, base, nil, g.userCookie, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("user list: %d, want 403", rec.Code)
	}
	if got := len(deniedAuditRows(t, g.fixture, actionGrantList)); got != beforeList+1 {
		t.Fatalf("user list denied rows = %d, want %d", got, beforeList+1)
	}

	beforeRevoke := len(deniedAuditRows(t, g.fixture, actionGrantRevoke))
	if rec := g.call(t, http.MethodDelete, g.grantURL("bob"), nil, g.userCookie, g.userCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("user revoke: %d, want 403", rec.Code)
	}
	if got := len(deniedAuditRows(t, g.fixture, actionGrantRevoke)); got != beforeRevoke+1 {
		t.Fatalf("user revoke denied rows = %d, want %d", got, beforeRevoke+1)
	}

	// A second administrator does not own the profile: refused as not found.
	if _, err := g.svc.CreateUser(context.Background(), adminPrincipal(t, g.fixture), "root2", pwUser, "admin"); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := g.login(t, "root2")
	beforeOther := len(deniedAuditRows(t, g.fixture, actionGrantGrant))
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, cookie, csrf); rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner admin grant: %d, want 404", rec.Code)
	}
	otherRows := deniedAuditRows(t, g.fixture, actionGrantGrant)
	if len(otherRows) != beforeOther+1 {
		t.Fatalf("non-owner grant denied rows = %d, want %d", len(otherRows), beforeOther+1)
	}
	if got := otherRows[0].ActorRole; got != "admin" {
		t.Fatalf("non-owner admin role = %q, want admin: the caller is an administrator", got)
	}
}
