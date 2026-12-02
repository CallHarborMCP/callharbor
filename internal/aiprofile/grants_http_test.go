package aiprofile

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// grantFixture seeds an admin root, admin "ops" who owns profiles, a user
// "bob" and a user "carol". Every user is active. It returns the admin and
// user sessions and the admin-owned profile id.
type grantFixture struct {
	fixture
	adminCookie *http.Cookie
	adminCSRF   string
	bobCookie   *http.Cookie
	bobCSRF     string
	userCookie  *http.Cookie
	userCSRF    string
	profileID   string
	// userIDs maps each fixture username to its user id.
	userIDs map[string]string
}

func newGrantFixture(t *testing.T) grantFixture {
	t.Helper()
	return newGrantFixtureWithValidator(t, nil)
}

// newGrantFixtureWithValidator is newGrantFixture with a connectivity validator
// wired, so validate routes reach the owner check instead of answering 503.
func newGrantFixtureWithValidator(t *testing.T, v Validator) grantFixture {
	t.Helper()
	var f fixture
	if v == nil {
		f = newFixture(t)
	} else {
		f = newFixtureWith(t, nil, v)
	}
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateUser(ctx, adminPrincipal(t, f), "ops", pwUser, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateUser(ctx, adminPrincipal(t, f), "bob", pwUser, "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateUser(ctx, adminPrincipal(t, f), "carol", pwUser, "user"); err != nil {
		t.Fatal(err)
	}
	g := grantFixture{fixture: f}
	g.adminCookie, g.adminCSRF = f.login(t, "ops")
	g.bobCookie, g.bobCSRF = f.login(t, "bob")
	g.userCookie, g.userCSRF = f.login(t, "carol")

	rec := f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), g.adminCookie, g.adminCSRF)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create profile: %d %s", rec.Code, rec.Body.String())
	}
	var made map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil {
		t.Fatal(err)
	}
	g.profileID, _ = made["id"].(string)
	g.userIDs = map[string]string{}
	for _, name := range []string{"ops", "bob", "carol"} {
		u, err := f.store.GetUserByUsername(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		g.userIDs[name] = u.ID
	}
	return g
}

// grantURL names the grant route by the grantee's user id, which is what the
// API takes. username is looked up from the fixture's user table.
func (g grantFixture) grantURL(username string) string {
	return "/api/v1/ai-profiles/" + g.profileID + "/grants/" + g.userIDs[username]
}

func TestAIGrantAdminOwnerSuccessAndAudit(t *testing.T) {
	g := newGrantFixture(t)
	base := "/api/v1/ai-profiles/" + g.profileID + "/grants"

	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusNoContent {
		t.Fatalf("grant: %d %s", rec.Code, rec.Body.String())
	}
	// Idempotent: a second grant is also 204.
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusNoContent {
		t.Fatalf("regrant: %d", rec.Code)
	}
	rec := g.call(t, http.MethodGet, base, nil, g.adminCookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Grants []struct {
			UserID    string `json:"user_id"`
			GrantedBy string `json:"granted_by"`
		} `json:"grants"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Grants) != 1 || list.Grants[0].UserID != g.userIDs["bob"] {
		t.Fatalf("grants = %+v", list.Grants)
	}

	if rec := g.call(t, http.MethodDelete, g.grantURL("bob"), nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d", rec.Code)
	}
	if rec := g.call(t, http.MethodDelete, g.grantURL("bob"), nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("revoke missing: %d, want 404", rec.Code)
	}

	events := auditActions(t, g.fixture, "ai_profile.")
	if got := events["ai_profile.grant"]; got != 2 {
		t.Fatalf("grant audit rows = %d, want 2 (one per successful grant)", got)
	}
	// The second revoke finds no grant and is refused, so it writes a denied row.
	// Count the outcomes separately: one success for the first revoke, one denied for the refusal.
	if got := successRows(t, g.fixture, "ai_profile.revoke"); got != 1 {
		t.Fatalf("revoke success rows = %d, want 1", got)
	}
	if got := deniedRows(t, g.fixture, "ai_profile.revoke"); got != 1 {
		t.Fatalf("revoke denied rows = %d, want 1 for the missing grant", got)
	}
}

// auditActions counts audit rows by action for the given prefix.
func auditActions(t *testing.T, f fixture, prefix string) map[string]int {
	t.Helper()
	rows, err := f.store.ListAuditEvents(context.Background(), storage.AuditFilter{}, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, e := range rows {
		if strings.HasPrefix(e.Action, prefix) {
			out[e.Action]++
		}
	}
	return out
}

func TestAIGrantTargetAndDetailAreRecorded(t *testing.T) {
	g := newGrantFixture(t)
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusNoContent {
		t.Fatalf("grant: %d", rec.Code)
	}
	rows, err := g.store.ListAuditEvents(context.Background(), storage.AuditFilter{}, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range rows {
		if e.Action == "ai_profile.grant" {
			found = true
			if e.TargetUserID != g.userIDs["bob"] || e.ResourceID != g.profileID || e.ResourceType != "ai_profile" || e.Outcome != "success" {
				t.Fatalf("grant audit row = %+v", e)
			}
		}
	}
	if !found {
		t.Fatal("no ai_profile.grant audit row")
	}
}

func TestAIGrantNonAdminOwnerAndNonOwnerAdmin(t *testing.T) {
	g := newGrantFixture(t)
	base := "/api/v1/ai-profiles/" + g.profileID + "/grants"

	// A plain user cannot list, grant or revoke on any profile.
	if rec := g.call(t, http.MethodGet, base, nil, g.userCookie, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("user list: %d, want 403", rec.Code)
	}
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, g.userCookie, g.userCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("user grant: %d, want 403", rec.Code)
	}
	if rec := g.call(t, http.MethodDelete, g.grantURL("bob"), nil, g.userCookie, g.userCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("user revoke: %d, want 403", rec.Code)
	}

	// Another administrator does not own the profile, so the profile is not found.
	if _, err := g.svc.CreateUser(context.Background(), adminPrincipal(t, g.fixture), "root2", pwUser, "admin"); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := g.login(t, "root2")
	if rec := g.call(t, http.MethodGet, base, nil, cookie, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner admin list: %d, want 404", rec.Code)
	}
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, cookie, csrf); rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner admin grant: %d, want 404", rec.Code)
	}
	if rec := g.call(t, http.MethodDelete, g.grantURL("bob"), nil, cookie, csrf); rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner admin revoke: %d, want 404", rec.Code)
	}
}

func TestAIGrantUnknownAndInactiveGranteeAreInvalid(t *testing.T) {
	g := newGrantFixture(t)
	// A well-formed id with no user row is an unknown grantee.
	if rec := g.call(t, http.MethodPut, "/api/v1/ai-profiles/"+g.profileID+"/grants/usr_unknown_user_id_xx", nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown grantee: %d, want 400", rec.Code)
	}
	// An over-long grantee id is invalid input, never a server error, as telephony.
	if rec := g.call(t, http.MethodPut, "/api/v1/ai-profiles/"+g.profileID+"/grants/"+strings.Repeat("x", 80), nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed grantee: %d, want 400", rec.Code)
	}
	// Deactivate bob through the real identity path; a grant to an inactive user is refused.
	bob, err := g.store.GetUserByUsername(context.Background(), "bob")
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if err := g.svc.UpdateUser(context.Background(), adminPrincipal(t, g.fixture), bob.ID, nil, &off); err != nil {
		t.Fatal(err)
	}
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusBadRequest {
		t.Fatalf("inactive grantee: %d, want 400", rec.Code)
	}
}

func TestAIGrantRoutesRequireCSRF(t *testing.T) {
	g := newGrantFixture(t)
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, g.adminCookie, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("grant without csrf: %d, want 403", rec.Code)
	}
}

func TestAIGranteeListingHidesSecrets(t *testing.T) {
	g := newGrantFixture(t)
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusNoContent {
		t.Fatalf("grant: %d", rec.Code)
	}
	rec := g.call(t, http.MethodGet, "/api/v1/ai-profiles", nil, g.bobCookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("grantee list: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, secret := range []string{"wss://ai.example.test", "X-Tenant", "Be brief.", "api_secret", "has_api_key", "header_names", "endpoint_url", "instructions", "handshake_timeout_seconds", "api_key_owned"} {
		if strings.Contains(body, secret) {
			t.Fatalf("grantee listing leaked %q: %s", secret, body)
		}
	}
	var out struct {
		Profiles []map[string]any `json:"profiles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Profiles) != 1 {
		t.Fatalf("grantee profiles = %d, want 1", len(out.Profiles))
	}
	p := out.Profiles[0]
	if p["id"] != g.profileID || p["access"] != "granted" {
		t.Fatalf("granted row = %v", p)
	}
	if p["is_installation_default"] != false {
		t.Fatalf("is_installation_default = %v", p["is_installation_default"])
	}
	for _, k := range []string{"id", "name", "protocol", "primary_transport", "model", "voice", "connectivity_status", "connectivity_reason", "connectivity_checked_at", "is_installation_default", "access"} {
		if _, ok := p[k]; !ok {
			t.Fatalf("granted row missing %q", k)
		}
	}
	if len(p) != 11 {
		t.Fatalf("granted row has %d fields, want 11: %v", len(p), p)
	}
}

func TestAIOwnerListingAddsAccessOwner(t *testing.T) {
	g := newGrantFixture(t)
	rec := g.call(t, http.MethodGet, "/api/v1/ai-profiles", nil, g.adminCookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("owner list: %d", rec.Code)
	}
	var out struct {
		Profiles []map[string]any `json:"profiles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Profiles) != 1 || out.Profiles[0]["access"] != "owner" {
		t.Fatalf("owner list = %v", out.Profiles)
	}
}

func TestAIGranteeCannotMutateOrReadOwnerRoutes(t *testing.T) {
	g := newGrantFixtureWithValidator(t, stubValidator{})
	if rec := g.call(t, http.MethodPut, g.grantURL("bob"), nil, g.adminCookie, g.adminCSRF); rec.Code != http.StatusNoContent {
		t.Fatalf("grant: %d", rec.Code)
	}
	id := "/api/v1/ai-profiles/" + g.profileID
	if rec := g.call(t, http.MethodGet, id, nil, g.bobCookie, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("grantee get: %d, want 404", rec.Code)
	}
	if rec := g.call(t, http.MethodPut, id, validProfile(), g.bobCookie, g.bobCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("grantee update: %d, want 404", rec.Code)
	}
	if rec := g.call(t, http.MethodDelete, id, nil, g.bobCookie, g.bobCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("grantee delete: %d, want 404", rec.Code)
	}
	if rec := g.call(t, http.MethodPut, id+"/default", nil, g.bobCookie, g.bobCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("grantee set default: %d, want 404", rec.Code)
	}
	if rec := g.call(t, http.MethodPost, id+"/validate", nil, g.bobCookie, g.bobCSRF); rec.Code != http.StatusNotFound {
		t.Fatalf("grantee validate: %d, want 404", rec.Code)
	}
	if rec := g.call(t, http.MethodGet, "/api/v1/ai-profiles/"+g.profileID+"/grants", nil, g.bobCookie, ""); rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
		t.Fatalf("grantee list grants: %d", rec.Code)
	}
	if rec := g.call(t, http.MethodDelete, g.grantURL("bob"), nil, g.bobCookie, g.bobCSRF); rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
		t.Fatalf("grantee revoke: %d", rec.Code)
	}
}

func TestAIInstallationDefaultAdminOnlyAndOwnedByAdmin(t *testing.T) {
	g := newGrantFixture(t)
	path := "/api/v1/admin/ai-profile-default"

	if rec := g.call(t, http.MethodGet, path, nil, g.userCookie, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("user get default: %d, want 403", rec.Code)
	}
	if rec := g.call(t, http.MethodPut, path, map[string]any{"profile_id": g.profileID}, g.userCookie, g.userCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("user set default: %d, want 403", rec.Code)
	}
	if rec := g.call(t, http.MethodPut, path, map[string]any{"profile_id": g.profileID}, g.adminCookie, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("set default without csrf: %d, want 403", rec.Code)
	}

	rec := g.call(t, http.MethodPut, path, map[string]any{"profile_id": g.profileID}, g.adminCookie, g.adminCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("set default: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), g.profileID) {
		t.Fatalf("set default body = %s", rec.Body.String())
	}

	// The default does not grant the profile to anyone.
	bob := g.call(t, http.MethodGet, "/api/v1/ai-profiles", nil, g.bobCookie, "")
	if strings.Contains(bob.Body.String(), g.profileID) {
		t.Fatalf("installation default leaked to a non-grantee: %s", bob.Body.String())
	}

	// Unknown profile and a non-admin-owned profile are invalid input.
	if rec := g.call(t, http.MethodPut, path, map[string]any{"profile_id": "ai_unknown_profile_id_xx"}, g.adminCookie, g.adminCSRF); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown default: %d, want 400", rec.Code)
	}
	userProfile := g.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), g.userCookie, g.userCSRF)
	if userProfile.Code != http.StatusCreated {
		t.Fatalf("user create: %d %s", userProfile.Code, userProfile.Body.String())
	}
	var made map[string]any
	if err := json.Unmarshal(userProfile.Body.Bytes(), &made); err != nil {
		t.Fatal(err)
	}
	userID, _ := made["id"].(string)
	if rec := g.call(t, http.MethodPut, path, map[string]any{"profile_id": userID}, g.adminCookie, g.adminCSRF); rec.Code != http.StatusBadRequest {
		t.Fatalf("non-admin-owned default: %d, want 400", rec.Code)
	}

	// Clearing with null is allowed.
	if rec := g.call(t, http.MethodPut, path, map[string]any{"profile_id": nil}, g.adminCookie, g.adminCSRF); rec.Code != http.StatusOK {
		t.Fatalf("clear default: %d", rec.Code)
	}
	if rec := g.call(t, http.MethodGet, path, nil, g.adminCookie, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"profile_id":null`) {
		t.Fatalf("cleared default = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAIEndpointPolicyDefaultsAndAdminOnly(t *testing.T) {
	g := newGrantFixture(t)
	path := "/api/v1/admin/ai-endpoint-policy"

	if rec := g.call(t, http.MethodGet, path, nil, g.userCookie, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("user get policy: %d, want 403", rec.Code)
	}
	if rec := g.call(t, http.MethodPut, path, map[string]any{"access": "administrators"}, g.userCookie, g.userCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("user set policy: %d, want 403", rec.Code)
	}

	rec := g.call(t, http.MethodGet, path, nil, g.adminCookie, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"access":"administrators"`) {
		t.Fatalf("default policy = %d %s", rec.Code, rec.Body.String())
	}

	if rec := g.call(t, http.MethodPut, path, map[string]any{"access": "everyone"}, g.adminCookie, g.adminCSRF); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown access: %d, want 400", rec.Code)
	}
	if rec := g.call(t, http.MethodPut, path, map[string]any{"access": "administrators", "allowed_networks": []string{"0.0.0.0/0"}}, g.adminCookie, g.adminCSRF); rec.Code != http.StatusBadRequest {
		t.Fatalf("widening field: %d, want 400", rec.Code)
	}

	rec = g.call(t, http.MethodPut, path, map[string]any{"access": "administrators"}, g.adminCookie, g.adminCSRF)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"access":"administrators"`) {
		t.Fatalf("set policy = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"updated_by"`) {
		t.Fatalf("policy response has no updated_by: %s", rec.Body.String())
	}
	// The refusals above (unknown access, widening field) are audited as denied.
	// Only the accepted write is a success row.
	// Three denied rows: a plain user's PUT, an unknown access value and a widening
	// field. The plain user's GET is a refused read, which writes no row by design.
	// Plus the one accepted write.
	events := auditActions(t, g.fixture, "ai_endpoint_policy.")
	if events["ai_endpoint_policy.update"] != 4 {
		t.Fatalf("policy audit rows = %v, want 4 (one success, three denied)", events)
	}
	if n := deniedRows(t, g.fixture, "ai_endpoint_policy.update"); n != 3 {
		t.Fatalf("denied policy rows = %d, want 3", n)
	}
	if n := successRows(t, g.fixture, "ai_endpoint_policy.update"); n != 1 {
		t.Fatalf("success policy rows = %d, want 1", n)
	}
}
