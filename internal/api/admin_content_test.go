package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/service"
)

// adminGet sends a GET with optional session and Range header.
func adminGet(t *testing.T, f *fixture, path string, ck *http.Cookie, rangeHeader string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if ck != nil {
		req.AddCookie(ck)
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec
}

// accessRow is one admin.content_access audit row.
type accessRow struct {
	resourceType, resourceID, target, role, detail string
}

// contentAccessRows returns the admin.content_access rows for one outcome.
func contentAccessRows(t *testing.T, f *fixture, outcome string) []accessRow {
	t.Helper()
	rows, err := f.raw.Query(
		`SELECT resource_type, resource_id, COALESCE(target_user_id, ''), actor_role, detail_json
		 FROM audit_events WHERE action = 'admin.content_access' AND outcome = ? ORDER BY id`, outcome)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []accessRow
	for rows.Next() {
		var r accessRow
		if err := rows.Scan(&r.resourceType, &r.resourceID, &r.target, &r.role, &r.detail); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// auditActionRows returns the rows for one action as (actor, role, target).
func auditActionRows(t *testing.T, f *fixture, action string) [][3]string {
	t.Helper()
	rows, err := f.raw.Query(
		`SELECT actor_user_id, actor_role, COALESCE(target_user_id, '') FROM audit_events WHERE action = ? ORDER BY id`, action)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out [][3]string
	for rows.Next() {
		var a, r, tg string
		if err := rows.Scan(&a, &r, &tg); err != nil {
			t.Fatal(err)
		}
		out = append(out, [3]string{a, r, tg})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

const adminAliceCallPath = "/api/v1/admin/calls/alice-call"

// adminContentSeed gives alice's call a brief, events and a transcript so every
// admin resource has real content to return.
func adminContentSeed(t *testing.T, f *fixture) {
	t.Helper()
	seedBrief(t, f, "alice-call", service.Brief{Objective: "renew the lease"})
	seedEvent(t, f, "alice-call", 1, "call.started", `{}`, "")
	seedTranscript(t, f, 2)
}

// TestAdminContentBodiesMatchOwnerAndAreAudited: for every admin resource, the
// body equals the owner's body, the access row is written, and the per-resource
// row names the admin as actor and alice as target.
func TestAdminContentBodiesMatchOwnerAndAreAudited(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	adminContentSeed(t, f)
	writeAliceRecording(t, f, "alice-call", bytes.Repeat([]byte{1, 2, 3, 4}, 64))
	// The reason is query-escaped: a raw space would not parse as a request.
	const reason = "support ticket 4411"
	q := "?reason=" + url.QueryEscape(reason)

	pairs := []struct {
		name, owner, admin string
	}{
		{"call", "/api/v1/calls/alice-call", "/api/v1/admin/calls/alice-call"},
		{"brief", "/api/v1/calls/alice-call/brief", "/api/v1/admin/calls/alice-call/brief"},
		{"events", "/api/v1/calls/alice-call/events", "/api/v1/admin/calls/alice-call/events"},
		{"transcript", "/api/v1/calls/alice-call/transcript", "/api/v1/admin/calls/alice-call/transcript"},
		{"recording", "/api/v1/calls/alice-call/recording", "/api/v1/admin/calls/alice-call/recording"},
	}
	for _, p := range pairs {
		t.Run(p.name, func(t *testing.T) {
			owner := get(t, f.mux, p.owner, f.aliceCk)
			admin := adminGet(t, f, p.admin+q, ck, "")
			if owner.Code != http.StatusOK {
				t.Fatalf("owner %s = %d %s, want 200 so the comparison means something", p.owner, owner.Code, owner.Body.String())
			}
			if admin.Code != owner.Code {
				t.Fatalf("admin = %d %s, owner = %d %s", admin.Code, admin.Body.String(), owner.Code, owner.Body.String())
			}
			if !bytes.Equal(admin.Body.Bytes(), owner.Body.Bytes()) {
				t.Fatalf("admin body differs from owner body\nadmin: %s\nowner: %s", admin.Body.String(), owner.Body.String())
			}
		})
	}

	// The call list for alice, through the user route, equals the owner list.
	ownerList := get(t, f.mux, "/api/v1/calls", f.aliceCk)
	adminList := adminGet(t, f, "/api/v1/admin/users/alice/calls"+q, ck, "")
	if adminList.Code != http.StatusOK || !bytes.Equal(adminList.Body.Bytes(), ownerList.Body.Bytes()) {
		t.Fatalf("admin list = %d %s, want owner list %s", adminList.Code, adminList.Body.String(), ownerList.Body.String())
	}

	// Each admin read wrote an access row with the reason: five call-scoped reads
	// (call, brief, events, transcript, recording) and the user call list.
	access := contentAccessRows(t, f, "success")
	if len(access) != 6 {
		t.Fatalf("success access rows = %d, want 6 (one per admin read): %+v", len(access), access)
	}
	for _, r := range access {
		if r.role != "admin" || r.target != "alice" || !strings.Contains(r.detail, `"reason":"support ticket 4411"`) {
			t.Fatalf("access row = %+v", r)
		}
	}
	// The owner comparison above also logged alice's own brief read. Only the
	// administrator's row is checked here: it must name the admin as actor and
	// alice as target.
	var adminRows [][3]string
	for _, r := range auditActionRows(t, f, "call.brief_read") {
		if r[0] == "root" {
			adminRows = append(adminRows, r)
		}
	}
	if len(adminRows) != 1 || adminRows[0] != [3]string{"root", "admin", "alice"} {
		t.Fatalf("admin brief per-resource rows = %+v, want one root/admin/alice row", adminRows)
	}
}

// TestAdminContentReasonRefusedWithNoRowsAndNoData: a missing, short, long or
// control-character reason is 400 with no data and no access row.
func TestAdminContentReasonRefusedWithNoRowsAndNoData(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	adminContentSeed(t, f)

	long := strings.Repeat("x", 201)
	cases := map[string]string{
		"missing": "",
		"short":   "?reason=ab",
		"long":    "?reason=" + long,
		"control": "?reason=ticket%0A4411",
	}
	for name, query := range cases {
		t.Run(name, func(t *testing.T) {
			rec := adminGet(t, f, adminAliceCallPath+query, ck, "")
			if rec.Code != http.StatusBadRequest || errCode(t, rec) != "invalid_input" {
				t.Fatalf("%s = %d %s, want 400 invalid_input", name, rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "renew the lease") {
				t.Fatalf("%s leaked brief content", name)
			}
		})
	}
	if n := len(contentAccessRows(t, f, "success")) + len(contentAccessRows(t, f, "denied")); n != 0 {
		t.Fatalf("rows written for a bad reason = %d, want 0", n)
	}
}

// TestAdminContentNonAdminIs403WithDeniedRow: a non-administrator session is
// refused and the refusal is audited.
func TestAdminContentNonAdminIs403WithDeniedRow(t *testing.T) {
	f := newFixture(t)
	adminContentSeed(t, f)

	rec := adminGet(t, f, adminAliceCallPath+"/brief?reason=support+ticket", f.bobCk, "")
	if rec.Code != http.StatusForbidden || errCode(t, rec) != "forbidden" {
		t.Fatalf("non-admin = %d %s, want 403 forbidden", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "renew the lease") {
		t.Fatalf("non-admin got brief content")
	}
	denied := contentAccessRows(t, f, "denied")
	if len(denied) != 1 || denied[0].role != "user" || denied[0].target != "" {
		t.Fatalf("denied rows = %+v, want one user-role row with no target", denied)
	}
}

// TestAdminContentAnonymousIs401: no session is unauthenticated, not forbidden.
func TestAdminContentAnonymousIs401(t *testing.T) {
	f := newFixture(t)
	adminContentSeed(t, f)
	rec := adminGet(t, f, adminAliceCallPath+"/brief?reason=support+ticket", nil, "")
	if rec.Code != http.StatusUnauthorized || errCode(t, rec) != "unauthenticated" {
		t.Fatalf("anonymous = %d %s, want 401", rec.Code, rec.Body.String())
	}
}

// TestAdminContentUnknownCallAndUserAre404WithDeniedRow: an unknown call or
// user is 404 and writes a denied row with no target.
func TestAdminContentUnknownCallAndUserAre404WithDeniedRow(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	const q = "?reason=support+ticket"

	for _, path := range []string{
		"/api/v1/admin/calls/no-such-call" + q,
		"/api/v1/admin/calls/no-such-call/brief" + q,
		"/api/v1/admin/users/no-such-user/calls" + q,
	} {
		rec := adminGet(t, f, path, ck, "")
		if rec.Code != http.StatusNotFound || errCode(t, rec) != "not_found" {
			t.Fatalf("%s = %d %s, want 404 not_found", path, rec.Code, rec.Body.String())
		}
	}
	denied := contentAccessRows(t, f, "denied")
	if len(denied) != 3 {
		t.Fatalf("denied rows = %d, want 3", len(denied))
	}
	for _, r := range denied {
		if r.target != "" {
			t.Fatalf("denied row has a target: %+v", r)
		}
	}
	if n := len(contentAccessRows(t, f, "success")); n != 0 {
		t.Fatalf("success rows for missing targets = %d, want 0", n)
	}
}

// TestAdminRecordingAudioRangeIs206: the admin audio path honors Range exactly
// as the owner path does.
func TestAdminRecordingAudioRangeIs206(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	pcm := bytes.Repeat([]byte{1, 2, 3, 4}, 64)
	writeAliceRecording(t, f, "alice-call", pcm)

	rec := adminGet(t, f, "/api/v1/admin/calls/alice-call/recording/audio?reason=support+ticket", ck, "bytes=0-9")
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("admin range = %d %s, want 206", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 10 {
		t.Fatalf("admin range body = %d bytes, want 10", rec.Body.Len())
	}
	if rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if n := len(contentAccessRows(t, f, "success")); n != 1 {
		t.Fatalf("access rows = %d, want 1", n)
	}
}

// TestAdminRecordingAudioRangeWritesOneRowPerRequest measures the audit cost of
// playback. A browser sends one Range request per seek or chunk, and each request
// is a separate read of the recording, so each one writes its own
// admin.content_access success row. Nothing is deduplicated per playback.
func TestAdminRecordingAudioRangeWritesOneRowPerRequest(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	pcm := bytes.Repeat([]byte{1, 2, 3, 4}, 64)
	writeAliceRecording(t, f, "alice-call", pcm)

	const path = "/api/v1/admin/calls/alice-call/recording/audio?reason=support+ticket"
	// Three requests: the first chunk, a seek to the middle, then the tail.
	for _, r := range []string{"bytes=0-9", "bytes=100-199", "bytes=200-"} {
		rec := adminGet(t, f, path, ck, r)
		if rec.Code != http.StatusPartialContent {
			t.Fatalf("range %q = %d, want 206", r, rec.Code)
		}
	}
	if n := len(contentAccessRows(t, f, "success")); n != 3 {
		t.Fatalf("success access rows after 3 Range requests = %d, want 3", n)
	}
	// A request without Range is also one read, one row.
	if rec := adminGet(t, f, path, ck, ""); rec.Code != http.StatusOK {
		t.Fatalf("full read = %d, want 200", rec.Code)
	}
	if n := len(contentAccessRows(t, f, "success")); n != 4 {
		t.Fatalf("success access rows after a full read = %d, want 4", n)
	}
}

// TestAdminOwnerRoutesStayScopedForAdministrators: an administrator on the owner
// routes still gets 404 on another user's data, and no admin access row is written.
func TestAdminOwnerRoutesStayScopedForAdministrators(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	adminContentSeed(t, f)
	for _, path := range []string{
		"/api/v1/calls/alice-call",
		"/api/v1/calls/alice-call/brief",
		"/api/v1/calls/alice-call/events",
		"/api/v1/calls/alice-call/transcript",
		"/api/v1/calls/alice-call/recording",
		"/api/v1/calls/alice-call/recording/audio",
	} {
		rec := get(t, f.mux, path, ck)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("admin on owner route %s = %d %s, want 404", path, rec.Code, rec.Body.String())
		}
	}
	if n := len(contentAccessRows(t, f, "success")); n != 0 {
		t.Fatalf("owner routes wrote %d admin access rows", n)
	}
}

// TestAdminContentAuditFailureReturnsInternalAndNoData: when the access row
// cannot be written, the read fails with 500 and returns no data.
func TestAdminContentAuditFailureReturnsInternalAndNoData(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	adminContentSeed(t, f)
	if _, err := f.raw.Exec(`DROP TRIGGER IF EXISTS fail_audit`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.raw.Exec(`CREATE TRIGGER fail_audit BEFORE INSERT ON audit_events
		WHEN NEW.action = 'admin.content_access' AND NEW.outcome = 'success'
		BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}

	rec := adminGet(t, f, adminAliceCallPath+"/brief?reason=support+ticket", ck, "")
	if rec.Code != http.StatusInternalServerError || errCode(t, rec) != "internal" {
		t.Fatalf("audit fault = %d %s, want 500 internal", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "renew the lease") {
		t.Fatalf("audit fault leaked content")
	}
}

// TestAdminContentReasonIsAQueryParameter: a reason sent in a body is not read.
// The read has no reason query parameter, so it is refused as invalid_input.
func TestAdminContentReasonIsAQueryParameter(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	adminContentSeed(t, f)
	req := httptest.NewRequest(http.MethodGet, adminAliceCallPath+"/brief", bytes.NewBufferString(`{"reason":"support ticket"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || errCode(t, rec) != "invalid_input" {
		t.Fatalf("body reason = %d %s, want 400 invalid_input", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "renew the lease") {
		t.Fatalf("body-reason request leaked brief content")
	}
}
