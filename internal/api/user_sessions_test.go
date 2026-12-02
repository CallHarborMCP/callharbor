package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// admSeedAdmin creates an administrator through the raw handle and logs in,
// returning the session cookie and CSRF token.
func admSeedAdmin(t *testing.T, f *fixture) (*http.Cookie, string) {
	t.Helper()
	ctx := context.Background()
	hash, err := identity.HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.raw.ExecContext(ctx,
		`INSERT INTO users (id, username, role, password_hash, active, created_at, updated_at)
		 VALUES ('root', 'root', 'admin', ?, 1, ?, ?)`, hash, seedTime, seedTime); err != nil {
		t.Fatal(err)
	}
	return f.loginCSRF(t, "root")
}

// loginCSRF logs a fixture user in and returns the cookie and CSRF token.
func (f *fixture) loginCSRF(t *testing.T, user string) (*http.Cookie, string) {
	t.Helper()
	res, err := f.idSvc.Login(context.Background(), user, testPassword, "203.0.113.9")
	if err != nil {
		t.Fatalf("login %s: %v", user, err)
	}
	return &http.Cookie{Name: identity.SessionCookieName, Value: res.Token}, res.CSRFToken
}

// admSeedGrant gives a user one live OAuth grant family.
func admSeedGrant(t *testing.T, f *fixture, user, grantID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.raw.ExecContext(ctx,
		`INSERT OR IGNORE INTO oauth_clients (client_id, source, redirect_uris_json, created_at, updated_at)
		 VALUES ('https://client.example.test', 'metadata_document', '[]', ?, ?)`, seedTime, seedTime); err != nil {
		t.Fatal(err)
	}
	if _, err := f.raw.ExecContext(ctx,
		`INSERT INTO oauth_grants (id, user_id, client_id, resource, scopes, created_at)
		 VALUES (?, ?, 'https://client.example.test', 'https://r.example.test', 'mcp:read', ?)`,
		grantID, user, seedTime); err != nil {
		t.Fatal(err)
	}
}

func admPost(t *testing.T, mux http.Handler, path string, ck *http.Cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, nil)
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

// admScalar runs a single-value query against the fixture database.
func admScalar(t *testing.T, f *fixture, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.raw.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("scalar %q: %v", query, err)
	}
	return n
}

func TestRevokeUserSessionsAdminEndsSessionsGrantsAndAudits(t *testing.T) {
	f := newFixture(t)
	adminCk, csrf := admSeedAdmin(t, f)
	admSeedGrant(t, f, "alice", "g-alice")

	rec := admPost(t, f.mux, "/api/v1/users/alice/sessions/revoke", adminCk, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body.String())
	}
	m := decodeMap(t, rec)
	if m["sessions_revoked"] != float64(1) || m["oauth_grants_revoked"] != float64(1) {
		t.Fatalf("counts = %v", m)
	}
	if n := admScalar(t, f, "SELECT COUNT(*) FROM sessions WHERE user_id = 'alice' AND revoked_at IS NULL"); n != 0 {
		t.Fatalf("alice live sessions = %d, want 0", n)
	}
	if n := admScalar(t, f, "SELECT COUNT(*) FROM oauth_grants WHERE id = 'g-alice' AND revoked_at IS NULL"); n != 0 {
		t.Fatal("alice grant family still live")
	}
	// The revoked session cookie must no longer authenticate.
	if rec := get(t, f.mux, "/api/v1/calls", f.aliceCk); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked cookie status = %d, want 401", rec.Code)
	}
	// The audit row records the counts, the actor and the target.
	if n := admScalar(t, f, `SELECT COUNT(*) FROM audit_events
		WHERE action = 'user.sessions_revoked' AND outcome = 'success'
		AND actor_user_id = 'root' AND target_user_id = 'alice'
		AND resource_type = 'user' AND resource_id = 'alice'
		AND detail_json = '{"sessions":1,"oauth_grants":1}'`); n != 1 {
		t.Fatal("success audit row with counts missing")
	}
}

func TestRevokeUserSessionsRefusalsAndSafety(t *testing.T) {
	f := newFixture(t)
	adminCk, csrf := admSeedAdmin(t, f)
	path := "/api/v1/users/alice/sessions/revoke"

	t.Run("own id is invalid_input", func(t *testing.T) {
		rec := admPost(t, f.mux, "/api/v1/users/root/sessions/revoke", adminCk, csrf)
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != "invalid_input" {
			t.Fatalf("self revoke: %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("unknown user is not_found and writes no success row", func(t *testing.T) {
		rec := admPost(t, f.mux, "/api/v1/users/nobody/sessions/revoke", adminCk, csrf)
		if rec.Code != http.StatusNotFound || errCode(t, rec) != "not_found" {
			t.Fatalf("unknown: %d %s", rec.Code, rec.Body.String())
		}
		if n := admScalar(t, f, "SELECT COUNT(*) FROM audit_events WHERE action = 'user.sessions_revoked' AND outcome = 'success'"); n != 0 {
			t.Fatalf("success rows for unknown user = %d", n)
		}
	})

	t.Run("anonymous is unauthenticated", func(t *testing.T) {
		rec := admPost(t, f.mux, path, nil, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous: %d", rec.Code)
		}
	})

	t.Run("bad csrf is forbidden and revokes nothing", func(t *testing.T) {
		rec := admPost(t, f.mux, path, adminCk, "wrong-token")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("bad csrf: %d", rec.Code)
		}
		if n := admScalar(t, f, "SELECT COUNT(*) FROM sessions WHERE user_id = 'alice' AND revoked_at IS NULL"); n != 1 {
			t.Fatalf("alice live sessions = %d, want 1", n)
		}
	})

	t.Run("non-admin is forbidden with a denied row", func(t *testing.T) {
		aliceCk, aliceCSRF := f.loginCSRF(t, "alice")
		rec := admPost(t, f.mux, "/api/v1/users/bob/sessions/revoke", aliceCk, aliceCSRF)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-admin: %d %s", rec.Code, rec.Body.String())
		}
		if n := admScalar(t, f, `SELECT COUNT(*) FROM audit_events
			WHERE action = 'user.sessions_revoked' AND outcome = 'denied'
			AND actor_user_id = 'alice' AND target_user_id = 'bob'`); n != 1 {
			t.Fatal("denied audit row missing")
		}
		if n := admScalar(t, f, "SELECT COUNT(*) FROM sessions WHERE user_id = 'bob' AND revoked_at IS NOT NULL"); n != 0 {
			t.Fatal("non-admin revoked another user's sessions")
		}
	})

	t.Run("non-admin against an unknown id records the denial without a target", func(t *testing.T) {
		aliceCk, aliceCSRF := f.loginCSRF(t, "alice")
		rec := admPost(t, f.mux, "/api/v1/users/nobody/sessions/revoke", aliceCk, aliceCSRF)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-admin unknown: %d", rec.Code)
		}
		if n := admScalar(t, f, `SELECT COUNT(*) FROM audit_events
			WHERE action = 'user.sessions_revoked' AND outcome = 'denied'
			AND actor_user_id = 'alice' AND target_user_id IS NULL AND resource_id = 'nobody'`); n != 1 {
			t.Fatal("denied row for unknown id missing or wrongly targeted")
		}
	})
}

func TestUserViewsCarryLiveSessionAndConnectionCounts(t *testing.T) {
	f := newFixture(t)
	adminCk, csrf := admSeedAdmin(t, f)
	admSeedGrant(t, f, "alice", "g-alice")

	list := decodeMap(t, get(t, f.mux, "/api/users", adminCk))
	alice := findUser(t, list, "alice")
	if alice["active_sessions"] != float64(1) || alice["oauth_connections"] != float64(1) {
		t.Fatalf("alice counts before revoke = %v", alice)
	}
	// Existing fields keep their shape.
	if alice["username"] != "alice" || alice["role"] != "user" {
		t.Fatalf("existing fields changed: %v", alice)
	}

	if rec := admPost(t, f.mux, "/api/v1/users/alice/sessions/revoke", adminCk, csrf); rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d", rec.Code)
	}
	one := decodeMap(t, get(t, f.mux, "/api/users/alice", adminCk))
	if one["active_sessions"] != float64(0) || one["oauth_connections"] != float64(0) {
		t.Fatalf("alice counts after revoke = %v", one)
	}

	// A non-admin's own view carries no live counts.
	aliceCk, _ := f.loginCSRF(t, "alice")
	self := decodeMap(t, get(t, f.mux, "/api/users/alice", aliceCk))
	if _, ok := self["active_sessions"]; ok {
		t.Fatalf("non-admin sees counts: %v", self)
	}
}

func findUser(t *testing.T, list map[string]any, username string) map[string]any {
	t.Helper()
	users, ok := list["users"].([]any)
	if !ok {
		t.Fatalf("no users array in %v", list)
	}
	for _, u := range users {
		m := u.(map[string]any)
		if m["username"] == username {
			return m
		}
	}
	t.Fatalf("user %s not in list", username)
	return nil
}

func TestAuditEventsAdminReadsWithFiltersAndPaging(t *testing.T) {
	f := newFixture(t)
	adminCk, csrf := admSeedAdmin(t, f)
	admSeedGrant(t, f, "alice", "g-alice")
	if rec := admPost(t, f.mux, "/api/v1/users/alice/sessions/revoke", adminCk, csrf); rec.Code != http.StatusOK {
		t.Fatalf("seed revoke: %d", rec.Code)
	}

	rec := get(t, f.mux, "/api/v1/audit-events?action=user.sessions_revoked&outcome=success", adminCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	page := decodeMap(t, rec)
	items := page["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1: %s", len(items), rec.Body.String())
	}
	it := items[0].(map[string]any)
	if it["actor_username"] != "root" || it["actor_role"] != "admin" || it["target_username"] != "alice" ||
		it["action"] != "user.sessions_revoked" || it["outcome"] != "success" {
		t.Fatalf("item = %v", it)
	}
	detail := it["detail"].(map[string]any)
	if detail["sessions"] != float64(1) || detail["oauth_grants"] != float64(1) {
		t.Fatalf("detail = %v", detail)
	}
	if ts, _ := it["occurred_at"].(string); !strings.HasSuffix(ts, "Z") {
		t.Fatalf("occurred_at not UTC RFC3339: %v", it["occurred_at"])
	}

	// Each filter narrows the result set.
	for _, q := range []string{"actor_user_id=root", "target_user_id=alice", "outcome=success"} {
		r := get(t, f.mux, "/api/v1/audit-events?"+q+"&action=user.sessions_revoked", adminCk)
		if r.Code != http.StatusOK || len(decodeMap(t, r)["items"].([]any)) != 1 {
			t.Fatalf("filter %s: %d %s", q, r.Code, r.Body.String())
		}
	}
	none := get(t, f.mux, "/api/v1/audit-events?target_user_id=bob&action=user.sessions_revoked", adminCk)
	if len(decodeMap(t, none)["items"].([]any)) != 0 {
		t.Fatal("bob filter matched alice's row")
	}
	future := get(t, f.mux, "/api/v1/audit-events?since=2030-01-01T00:00:00Z", adminCk)
	if len(decodeMap(t, future)["items"].([]any)) != 0 {
		t.Fatal("since in the future matched rows")
	}
}

func TestAuditEventsPagingHasNoDuplicatesOrGaps(t *testing.T) {
	f := newFixture(t)
	adminCk, _ := admSeedAdmin(t, f)
	const total = 7
	for i := 0; i < total; i++ {
		if err := f.store.InsertAudit(context.Background(), storage.AuditEvent{
			OccurredAt: seedTime, ActorUserID: "root", ActorRole: "admin",
			Action: "test.page", ResourceType: "test", Outcome: "success", DetailJSON: "{}",
		}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[float64]bool{}
	var last float64
	cursor := ""
	pages := 0
	for {
		path := "/api/v1/audit-events?action=test.page&limit=3"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		rec := get(t, f.mux, path, adminCk)
		if rec.Code != http.StatusOK {
			t.Fatalf("page %d: %d %s", pages, rec.Code, rec.Body.String())
		}
		m := decodeMap(t, rec)
		for _, raw := range m["items"].([]any) {
			id := raw.(map[string]any)["id"].(float64)
			if seen[id] {
				t.Fatalf("duplicate id %v", id)
			}
			if last != 0 && id >= last {
				t.Fatalf("not newest first: %v after %v", id, last)
			}
			seen[id] = true
			last = id
		}
		pages++
		next, ok := m["next_cursor"].(string)
		if !ok {
			break
		}
		cursor = next
		if pages > total {
			t.Fatal("paging did not terminate")
		}
	}
	if len(seen) != total || pages != 3 {
		t.Fatalf("seen %d rows in %d pages, want %d in 3", len(seen), pages, total)
	}
}

func TestAuditEventsRejectInvalidInput(t *testing.T) {
	f := newFixture(t)
	adminCk, _ := admSeedAdmin(t, f)
	bad := []string{
		"limit=0", "limit=101", "limit=abc", "limit=-1",
		"since=yesterday", "until=2026-13-40T00:00:00Z",
		"since=2026-11-24T00:00:00Z&until=2026-11-23T00:00:00Z",
		"outcome=weird", "cursor=not-a-cursor", "cursor=" + strings.Repeat("a", 600),
		"action=" + strings.Repeat("x", 129),
	}
	for _, q := range bad {
		rec := get(t, f.mux, "/api/v1/audit-events?"+q, adminCk)
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != "invalid_input" {
			t.Fatalf("%s: %d %s", q, rec.Code, rec.Body.String())
		}
	}
}

func TestAuditEventsNonAdminAndAnonymous(t *testing.T) {
	f := newFixture(t)
	admSeedAdmin(t, f)
	aliceCk, _ := f.loginCSRF(t, "alice")

	rec := get(t, f.mux, "/api/v1/audit-events", aliceCk)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d %s", rec.Code, rec.Body.String())
	}
	if n := admScalar(t, f, `SELECT COUNT(*) FROM audit_events
		WHERE action = 'audit.read' AND outcome = 'denied' AND actor_user_id = 'alice'`); n != 1 {
		t.Fatal("denied audit.read row missing")
	}
	if rec := get(t, f.mux, "/api/v1/audit-events", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
}

func TestAuditEventsSuccessfulReadIsNotAudited(t *testing.T) {
	f := newFixture(t)
	adminCk, _ := admSeedAdmin(t, f)
	before := admScalar(t, f, "SELECT COUNT(*) FROM audit_events")
	if rec := get(t, f.mux, "/api/v1/audit-events", adminCk); rec.Code != http.StatusOK {
		t.Fatalf("admin read: %d", rec.Code)
	}
	if after := admScalar(t, f, "SELECT COUNT(*) FROM audit_events"); after != before {
		t.Fatalf("successful admin read wrote %d audit rows", after-before)
	}
}

func TestAuditEventsDetailFallsBackToEmptyObject(t *testing.T) {
	f := newFixture(t)
	adminCk, _ := admSeedAdmin(t, f)
	// The column is constrained to valid JSON, so these rows are valid JSON that
	// is not an object. They must still read back as {} rather than failing.
	for _, detail := range []string{`[1,2]`, `"text"`, `42`} {
		if _, err := f.raw.ExecContext(context.Background(),
			`INSERT INTO audit_events (occurred_at, actor_user_id, actor_role, action, resource_type, outcome, detail_json)
			 VALUES (?, 'root', 'admin', 'test.raw', 'test', 'success', ?)`, seedTime, detail); err != nil {
			t.Fatal(err)
		}
	}
	rec := get(t, f.mux, "/api/v1/audit-events?action=test.raw", adminCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
	}
	items := decodeMap(t, rec)["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("items = %d, want 3", len(items))
	}
	for _, it := range items {
		d := it.(map[string]any)["detail"].(map[string]any)
		if len(d) != 0 {
			t.Fatalf("detail = %v, want {}", d)
		}
	}
}
