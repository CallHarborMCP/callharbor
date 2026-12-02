package service

import (
	"context"
	"encoding/base64"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// These tests run the administrator paths against a migrated real SQLite store.
// Nothing here stands in for the store: rows are written through the exported
// storage write paths, and assertions read the audit log back through
// storage.Store.ListAuditEvents.

const adminStoreReason = "ticket 4411"

// seedAdminUser creates an active administrator with the id as its username.
func seedAdminUser(t *testing.T, s *storage.Store, id string) {
	t.Helper()
	ctx := context.Background()
	audit := storage.AuditEvent{OccurredAt: statsNow, Action: "user.create", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}
	u := storage.User{ID: id, Username: id, Role: "admin", PasswordHash: "hash", Active: true, CreatedAt: statsNow, UpdatedAt: statsNow}
	if err := s.CreateUser(ctx, u, audit); err != nil {
		t.Fatalf("CreateUser(%s): %v", id, err)
	}
}

// auditRowsFor returns the audit rows with one action, newest first.
func auditRowsFor(t *testing.T, s *storage.Store, f storage.AuditFilter, action string) []storage.AuditRow {
	t.Helper()
	f.Action = action
	rows, err := s.ListAuditEvents(context.Background(), f, 0, 100)
	if err != nil {
		t.Fatalf("ListAuditEvents(%s): %v", action, err)
	}
	return rows
}

// adminStoreAdmin is the seeded administrator row named admin in these tests.
// sameDecimal reports whether two decimal strings are the same amount.
func sameDecimal(a, b string) bool {
	ma, errA := config.ParseMicros(a)
	mb, errB := config.ParseMicros(b)
	return errA == nil && errB == nil && ma == mb
}

func derefOr(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func adminStoreAdmin() Actor {
	return Actor{UserID: "admin", Scopes: []string{ScopeRead}, Admin: true}
}

func userActor(id string) Actor {
	return Actor{UserID: id, Scopes: []string{ScopeRead}}
}

// --- Audit log read -------------------------------------------------------

func TestListAuditEventsPagesWithCursorAndNeverRepeats(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	seedStatsOwner(t, s, "bob")
	svc := New(s).WithAuditEvents(s)
	ctx := context.Background()

	all, err := svc.ListAuditEvents(ctx, adminStoreAdmin(), ListAuditEventsInput{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Items) < 2 || all.NextCursor != nil {
		t.Fatalf("full read = %d items, next %v; want at least two items and no cursor", len(all.Items), all.NextCursor)
	}

	seen := map[int64]bool{}
	var got []int64
	cursor := ""
	for pages := 0; pages < 100; pages++ {
		page, err := svc.ListAuditEvents(ctx, adminStoreAdmin(), ListAuditEventsInput{Limit: 1, Cursor: cursor})
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		for _, it := range page.Items {
			if seen[it.ID] {
				t.Fatalf("id %d repeated across pages", it.ID)
			}
			seen[it.ID] = true
			got = append(got, it.ID)
		}
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
	}
	if len(got) != len(all.Items) {
		t.Fatalf("paged %d rows, full read has %d", len(got), len(all.Items))
	}
	for i, it := range all.Items {
		if got[i] != it.ID {
			t.Fatalf("paged order %v differs from full read at %d", got, i)
		}
	}
	// Usernames come from the join, so a row written for alice names her.
	for _, it := range all.Items {
		if it.ActorUserID == "alice" && it.ActorUsername != "alice" {
			t.Fatalf("actor username = %q, want alice", it.ActorUsername)
		}
	}
}

func TestListAuditEventsInvalidCursorAndFilters(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	svc := New(s).WithAuditEvents(s)
	ctx := context.Background()

	badCursors := map[string]string{
		"not base64":     "!!!not-a-cursor!!!",
		"wrong version":  base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"i":5}`)),
		"non-positive i": base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"i":0}`)),
	}
	for name, c := range badCursors {
		_, err := svc.ListAuditEvents(ctx, adminStoreAdmin(), ListAuditEventsInput{Limit: 10, Cursor: c})
		if errorCodeOf(t, err) != CodeInvalidInput {
			t.Fatalf("%s: code = %v, want invalid_input", name, errorCodeOf(t, err))
		}
	}

	refusals := map[string]ListAuditEventsInput{
		"outcome outside vocabulary": {Outcome: "maybe"},
		"since not RFC 3339":         {Since: "yesterday"},
		"until not RFC 3339":         {Until: "2026-11-23"},
		"since after until":          {Since: "2026-11-24T00:00:00Z", Until: "2026-11-23T00:00:00Z"},
		"action too long":            {Action: strings.Repeat("a", maxAuditActionLength+1)},
		"limit above maximum":        {Limit: MaxLimit + 1},
	}
	for name, in := range refusals {
		if in.Limit == 0 {
			in.Limit = 10
		}
		_, err := svc.ListAuditEvents(ctx, adminStoreAdmin(), in)
		if errorCodeOf(t, err) != CodeInvalidInput {
			t.Fatalf("%s: code = %v, want invalid_input", name, errorCodeOf(t, err))
		}
	}
}

func TestListAuditEventsFilterNarrowsAndTimesAreUTC(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	svc := New(s).WithAuditEvents(s)
	ctx := context.Background()

	// An offset instant is converted to UTC before the storage comparison.
	in := ListAuditEventsInput{Limit: 100, Since: "2000-01-01T00:00:00+02:00"}
	res, err := svc.ListAuditEvents(ctx, adminStoreAdmin(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) == 0 {
		t.Fatal("since in the distant past should match the seeded rows")
	}
	none, err := svc.ListAuditEvents(ctx, adminStoreAdmin(), ListAuditEventsInput{Limit: 100, Action: "no.such.action"})
	if err != nil {
		t.Fatal(err)
	}
	if len(none.Items) != 0 || none.Items == nil {
		t.Fatalf("no-match items = %#v, want empty non-nil slice", none.Items)
	}
	// The read filter is on the stored action, so the user.create rows match it.
	created, err := svc.ListAuditEvents(ctx, adminStoreAdmin(), ListAuditEventsInput{Limit: 100, Action: "user.create"})
	if err != nil {
		t.Fatal(err)
	}
	if len(created.Items) == 0 || created.Items[0].Action != "user.create" {
		t.Fatalf("action filter items = %+v", created.Items)
	}
	if created.Items[0].Detail == nil {
		t.Fatal("detail must always be an object, never null")
	}
}

func TestListAuditEventsNonAdminIsForbiddenAndRefusalIsAudited(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	svc := New(s).WithAuditEvents(s)

	_, err := svc.ListAuditEvents(context.Background(), userActor("alice"), ListAuditEventsInput{Limit: 10})
	if errorCodeOf(t, err) != CodeForbidden {
		t.Fatalf("code = %v, want forbidden", errorCodeOf(t, err))
	}
	denied := auditRowsFor(t, s, storage.AuditFilter{}, auditReadAction)
	if len(denied) != 1 || denied[0].Outcome != "denied" || denied[0].ActorUserID != "alice" || denied[0].ActorRole != "user" {
		t.Fatalf("audit.read rows = %+v, want one denied row by alice", denied)
	}
}

func TestListAuditEventsWithoutScopeIsUnauthenticatedOrInsufficient(t *testing.T) {
	s := statsStore(t)
	svc := New(s).WithAuditEvents(s)
	_, err := svc.ListAuditEvents(context.Background(), Actor{Admin: true}, ListAuditEventsInput{Limit: 10})
	if errorCodeOf(t, err) != CodeUnauthenticated {
		t.Fatalf("no user id: code = %v, want unauthenticated", errorCodeOf(t, err))
	}
	_, err = svc.ListAuditEvents(context.Background(), Actor{UserID: "admin", Admin: true}, ListAuditEventsInput{Limit: 10})
	if errorCodeOf(t, err) != CodeInsufficientScope {
		t.Fatalf("no scope: code = %v, want insufficient_scope", errorCodeOf(t, err))
	}
}

// --- Session revocation ---------------------------------------------------

func TestRevokeUserSessionsEndsOnlyTargetAndAudits(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	seedStatsOwner(t, s, "bob")
	seedAdminUser(t, s, "admin")
	ctx := context.Background()
	for i, sess := range []struct{ hash, user string }{
		{strings.Repeat("a", 64), "alice"},
		{strings.Repeat("b", 64), "alice"},
		{strings.Repeat("c", 64), "bob"},
	} {
		if err := s.CreateSession(ctx, storage.Session{
			TokenHash: sess.hash, CSRFToken: strings.Repeat("x", 40+i), UserID: sess.user,
			CreatedAt: statsNow, LastSeenAt: statsNow, ExpiresAt: "2027-01-01T00:00:00.000Z",
		}); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
	}
	svc := New(s).WithUserSessions(s).WithClock(func() time.Time { return time.Date(2026, 11, 23, 11, 0, 0, 0, time.UTC) })

	res, err := svc.RevokeUserSessions(ctx, adminStoreAdmin(), "alice")
	if err != nil {
		t.Fatalf("RevokeUserSessions: %v", err)
	}
	if res.SessionsRevoked != 2 || res.OAuthGrantsRevoked != 0 {
		t.Fatalf("counts = %+v, want 2 sessions and 0 grants", res)
	}
	alice, err := s.GetSession(ctx, strings.Repeat("a", 64))
	if err != nil || alice.RevokedAt == "" {
		t.Fatalf("alice session after revoke = %+v, %v; want revoked", alice, err)
	}
	bob, err := s.GetSession(ctx, strings.Repeat("c", 64))
	if err != nil || bob.RevokedAt != "" {
		t.Fatalf("bob session after revoke = %+v, %v; want still live", bob, err)
	}

	rows := auditRowsFor(t, s, storage.AuditFilter{}, auditUserSessionsRevoked)
	if len(rows) != 1 {
		t.Fatalf("revoke audit rows = %d, want 1", len(rows))
	}
	r := rows[0]
	if r.ActorUserID != "admin" || r.TargetUserID != "alice" || r.Outcome != "success" || r.ResourceID != "alice" {
		t.Fatalf("revoke audit row = %+v", r)
	}
	if r.DetailJSON != `{"sessions":2,"oauth_grants":0}` {
		t.Fatalf("revoke detail = %q, want counts only", r.DetailJSON)
	}
	if strings.Contains(r.DetailJSON, strings.Repeat("a", 64)) {
		t.Fatal("audit detail must never carry a session token")
	}
}

func TestRevokeUserSessionsRefusalsWriteNothingLive(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	seedStatsOwner(t, s, "bob")
	seedAdminUser(t, s, "admin")
	ctx := context.Background()
	if err := s.CreateSession(ctx, storage.Session{
		TokenHash: strings.Repeat("d", 64), CSRFToken: strings.Repeat("y", 40), UserID: "bob",
		CreatedAt: statsNow, LastSeenAt: statsNow, ExpiresAt: "2027-01-01T00:00:00.000Z",
	}); err != nil {
		t.Fatal(err)
	}
	svc := New(s).WithUserSessions(s)

	// A non-admin is forbidden, and the denied attempt is audited.
	_, err := svc.RevokeUserSessions(ctx, userActor("alice"), "bob")
	if errorCodeOf(t, err) != CodeForbidden {
		t.Fatalf("non-admin code = %v, want forbidden", errorCodeOf(t, err))
	}
	denied := auditRowsFor(t, s, storage.AuditFilter{Outcome: "denied"}, auditUserSessionsRevoked)
	if len(denied) != 1 || denied[0].TargetUserID != "bob" || denied[0].ActorUserID != "alice" {
		t.Fatalf("denied revoke rows = %+v, want one by alice targeting bob", denied)
	}

	// An administrator cannot revoke their own sessions this way.
	_, err = svc.RevokeUserSessions(ctx, adminStoreAdmin(), "admin")
	if errorCodeOf(t, err) != CodeInvalidInput {
		t.Fatalf("self revoke code = %v, want invalid_input", errorCodeOf(t, err))
	}

	// An unknown user is not_found and no session is touched.
	_, err = svc.RevokeUserSessions(ctx, adminStoreAdmin(), "nobody")
	if errorCodeOf(t, err) != CodeNotFound {
		t.Fatalf("unknown user code = %v, want not_found", errorCodeOf(t, err))
	}
	bob, err := s.GetSession(ctx, strings.Repeat("d", 64))
	if err != nil || bob.RevokedAt != "" {
		t.Fatalf("bob session = %+v, %v; refusals must not revoke", bob, err)
	}
	if n := len(auditRowsFor(t, s, storage.AuditFilter{Outcome: "success"}, auditUserSessionsRevoked)); n != 0 {
		t.Fatalf("success revoke rows = %d after only refusals, want 0", n)
	}
}

// --- Per-user and default call policy -------------------------------------

func newPolicyService(t *testing.T, s *storage.Store) *Service {
	t.Helper()
	return New(s).WithCallPolicy(s, config.DefaultCallPolicy()).
		WithClock(func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) })
}

func TestPutUserCallPolicyStoresOverrideAndAuditsInOneWrite(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "bob")
	seedAdminUser(t, s, "admin")
	svc := newPolicyService(t, s)
	ctx := context.Background()

	calls := int64(2)
	amount := "1.50"
	view, err := svc.PutUserCallPolicy(ctx, adminStoreAdmin(), "bob", UserCallPolicyInput{
		MaxConcurrentCalls: &calls,
		MaxCostAmount:      &amount,
		DenyPrefixes:       []string{"+1900"},
	})
	if err != nil {
		t.Fatalf("PutUserCallPolicy: %v", err)
	}
	if view.Overrides.MaxConcurrentCalls == nil || *view.Overrides.MaxConcurrentCalls != 2 {
		t.Fatalf("overrides = %+v", view.Overrides)
	}
	// Money is stored as micros and rendered as a decimal string. The value is
	// what matters here, so 1.5 and 1.50 both pass.
	if view.Overrides.MaxCostAmount == nil || !sameDecimal(*view.Overrides.MaxCostAmount, "1.5") {
		t.Fatalf("cost override = %v, want decimal 1.5", derefOr(view.Overrides.MaxCostAmount))
	}
	if view.Effective.MaxConcurrentCalls > 2 {
		t.Fatalf("effective concurrency = %d, the override must cap it", view.Effective.MaxConcurrentCalls)
	}
	if view.UpdatedBy != "admin" || view.UpdatedAt == "" {
		t.Fatalf("updated_by/at = %q/%q", view.UpdatedBy, view.UpdatedAt)
	}

	// The read path returns what was stored, and the own-policy view agrees.
	got, err := svc.GetUserCallPolicyForAdmin(ctx, adminStoreAdmin(), "bob")
	if err != nil {
		t.Fatal(err)
	}
	if got.Overrides.MaxConcurrentCalls == nil || *got.Overrides.MaxConcurrentCalls != 2 {
		t.Fatalf("stored override = %+v", got.Overrides)
	}
	own, err := svc.GetOwnCallPolicy(ctx, userActor("bob"))
	if err != nil {
		t.Fatal(err)
	}
	if own.MaxConcurrentCalls != got.Effective.MaxConcurrentCalls || len(own.DenyPrefixes) != 1 || own.DenyPrefixes[0] != "+1900" {
		t.Fatalf("own policy = %+v, admin view effective = %+v", own, got.Effective)
	}

	rows := auditRowsFor(t, s, storage.AuditFilter{TargetUserID: "bob"}, "user_call_policy.update")
	if len(rows) != 1 || rows[0].Outcome != "success" || rows[0].ActorUserID != "admin" || rows[0].ResourceType != "user_call_policy" {
		t.Fatalf("policy audit rows = %+v, want one success row by admin", rows)
	}
}

func TestPutUserCallPolicyRefusalsAreAuditedAndWriteNothing(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "bob")
	seedAdminUser(t, s, "admin")
	svc := newPolicyService(t, s)
	ctx := context.Background()
	zero := int64(0)

	// Non-admin: forbidden, denied row with the target that exists.
	_, err := svc.PutUserCallPolicy(ctx, userActor("bob"), "bob", UserCallPolicyInput{})
	if errorCodeOf(t, err) != CodeForbidden {
		t.Fatalf("non-admin code = %v, want forbidden", errorCodeOf(t, err))
	}
	// Out-of-range value: invalid_input, denied row.
	_, err = svc.PutUserCallPolicy(ctx, adminStoreAdmin(), "bob", UserCallPolicyInput{MaxConcurrentCalls: &zero})
	if errorCodeOf(t, err) != CodeInvalidInput {
		t.Fatalf("zero concurrency code = %v, want invalid_input", errorCodeOf(t, err))
	}
	// Bad prefix: invalid_input.
	_, err = svc.PutUserCallPolicy(ctx, adminStoreAdmin(), "bob", UserCallPolicyInput{DenyPrefixes: []string{"1415"}})
	if errorCodeOf(t, err) != CodeInvalidInput {
		t.Fatalf("bad prefix code = %v, want invalid_input", errorCodeOf(t, err))
	}
	// Unknown user: not_found, denied row with no target.
	_, err = svc.PutUserCallPolicy(ctx, adminStoreAdmin(), "nobody", UserCallPolicyInput{})
	if errorCodeOf(t, err) != CodeNotFound {
		t.Fatalf("unknown user code = %v, want not_found", errorCodeOf(t, err))
	}

	denied := auditRowsFor(t, s, storage.AuditFilter{Outcome: "denied"}, "user_call_policy.update")
	if len(denied) != 4 {
		t.Fatalf("denied policy rows = %d, want 4", len(denied))
	}
	for _, r := range denied {
		if r.ResourceID == "nobody" && r.TargetUserID != "" {
			t.Fatalf("unknown user row carries target %q; it must be NULL", r.TargetUserID)
		}
	}
	if n := len(auditRowsFor(t, s, storage.AuditFilter{Outcome: "success"}, "user_call_policy.update")); n != 0 {
		t.Fatalf("success policy rows = %d after refusals, want 0", n)
	}
	// Nothing was stored for bob.
	view, err := svc.GetUserCallPolicyForAdmin(ctx, adminStoreAdmin(), "bob")
	if err != nil {
		t.Fatal(err)
	}
	if view.Overrides.MaxConcurrentCalls != nil || view.UpdatedAt != "" {
		t.Fatalf("refused writes stored an override: %+v", view)
	}
}

func TestGetUserCallPolicyForAdminRefusesNonAdminWithoutReading(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "bob")
	svc := newPolicyService(t, s)
	_, err := svc.GetUserCallPolicyForAdmin(context.Background(), userActor("bob"), "bob")
	if errorCodeOf(t, err) != CodeForbidden {
		t.Fatalf("code = %v, want forbidden", errorCodeOf(t, err))
	}
}

func TestRefuseUserCallPolicyWriteAuditsAndReturnsCorrectError(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "bob")
	seedAdminUser(t, s, "admin")
	svc := newPolicyService(t, s)
	ctx := context.Background()
	malformed := newError(CodeInvalidInput, "body is not valid JSON")

	// For a non-admin the refusal is forbidden, whatever the body was.
	err := svc.RefuseUserCallPolicyWrite(ctx, userActor("bob"), "bob", malformed)
	if errorCodeOf(t, err) != CodeForbidden {
		t.Fatalf("non-admin code = %v, want forbidden", errorCodeOf(t, err))
	}
	// For an administrator the caller gets the transport's refusal.
	err = svc.RefuseUserCallPolicyWrite(ctx, adminStoreAdmin(), "bob", malformed)
	if errorCodeOf(t, err) != CodeInvalidInput {
		t.Fatalf("admin code = %v, want invalid_input", errorCodeOf(t, err))
	}
	if n := len(auditRowsFor(t, s, storage.AuditFilter{Outcome: "denied"}, "user_call_policy.update")); n != 2 {
		t.Fatalf("denied rows = %d, want 2", n)
	}
}

func TestCallPolicyDefaultsRefusalsAreAuditedAndWriteNothing(t *testing.T) {
	s := statsStore(t)
	seedAdminUser(t, s, "admin")
	seedStatsOwner(t, s, "bob")
	svc := newPolicyService(t, s)
	ctx := context.Background()
	malformed := newError(CodeInvalidInput, "body is not valid JSON")

	err := svc.RefuseCallPolicyDefaultsWrite(ctx, userActor("bob"), malformed)
	if errorCodeOf(t, err) != CodeForbidden {
		t.Fatalf("non-admin code = %v, want forbidden", errorCodeOf(t, err))
	}
	err = svc.RefuseCallPolicyDefaultsWrite(ctx, adminStoreAdmin(), malformed)
	if errorCodeOf(t, err) != CodeInvalidInput {
		t.Fatalf("admin code = %v, want invalid_input", errorCodeOf(t, err))
	}
	rows := auditRowsFor(t, s, storage.AuditFilter{Outcome: "denied"}, callPolicyDefaultsUpdateAction)
	if len(rows) != 2 {
		t.Fatalf("denied defaults rows = %d, want 2", len(rows))
	}
	if n := len(auditRowsFor(t, s, storage.AuditFilter{Outcome: "success"}, callPolicyDefaultsUpdateAction)); n != 0 {
		t.Fatalf("success defaults rows = %d, want 0", n)
	}
	view, err := svc.GetCallPolicyDefaults(ctx, adminStoreAdmin())
	if err != nil {
		t.Fatal(err)
	}
	if view.Defaults.MaxConcurrentCalls != nil || view.UpdatedAt != "" {
		t.Fatalf("refused defaults write stored a value: %+v", view)
	}
}

// --- Administrator recording audio ----------------------------------------

// adminRecordingFixture is a real store with one call owned by alice, one
// finalized recording with real encrypted bytes on disk, and an admin.
type adminRecordingFixture struct {
	store   *storage.Store
	svc     *Service
	dataDir string
	ring    *secrets.Keyring
	pcm     []byte
}

func newAdminRecordingFixture(t *testing.T, pcm []byte) adminRecordingFixture {
	t.Helper()
	ctx := context.Background()
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	seedAdminUser(t, s, "admin")
	if err := s.InsertCall(ctx, storage.CallInsert{
		ID: "c-alice", OwnerUserID: "alice", TelephonyProfileID: "alice-tel", AIProfileID: "alice-ai",
		IdempotencyKey: "k-c-alice", ToNumber: "+14155550111", MaxDurationSeconds: 300,
		BriefJSON: `{"version":1,"objective":"o"}`, BriefSHA256: statsZeroes, BriefVersion: 1,
		CreatedAt: time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("InsertCall: %v", err)
	}

	ring, err := secrets.NewKeyring(1, map[int][]byte{1: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	const recID = "rec_admin"
	if err := s.InsertRecording(ctx, storage.Recording{
		ID: recID, CallID: "c-alice", OwnerUserID: "alice", StoragePath: recording.RelPath("alice", recID),
		KeyVersion: 1, CreatedAt: statsNow,
	}); err != nil {
		t.Fatalf("InsertRecording: %v", err)
	}

	h := recording.Header{KeyVersion: 1, SampleRate: 8000}
	for i := range h.Salt {
		h.Salt[i] = byte(i + 1)
	}
	key, err := ring.DeriveRecordingKey(h.KeyVersion, h.Salt[:])
	if err != nil {
		t.Fatal(err)
	}
	w, err := recording.CreateFile(dataDir, "alice", recID, h, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Write(pcm); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinalizeRecording(ctx, storage.RecordingFinal{
		ID: recID, Status: storage.RecordingStatusComplete, ByteCount: int64(len(pcm)), DurationMS: 1000,
		SampleRate: 8000, QualityFlags: []string{recording.FlagAgentPlayoutEstimated},
		FinalizedAt: "2026-11-23T10:00:01.000Z",
	}); err != nil {
		t.Fatalf("FinalizeRecording: %v", err)
	}

	svc := New(s).WithRecordings(s, ring, dataDir).WithAdminContent(s).
		WithClock(func() time.Time { return time.Date(2026, 11, 23, 11, 0, 0, 0, time.UTC) })
	return adminRecordingFixture{store: s, svc: svc, dataDir: dataDir, ring: ring, pcm: pcm}
}

func TestAdminOpenRecordingAudioWritesAccessThenAudioRowAndStreams(t *testing.T) {
	pcm := make([]byte, 2*recording.SegmentSize+100)
	for i := range pcm {
		pcm[i] = byte(i % 251)
	}
	f := newAdminRecordingFixture(t, pcm)
	ctx := context.Background()

	open, err := f.svc.AdminOpenRecordingAudio(ctx, adminStoreAdmin(), "c-alice", adminStoreReason, "")
	if err != nil {
		t.Fatalf("AdminOpenRecordingAudio: %v", err)
	}
	defer func() { _ = open.Close() }()

	// Header first, then PCM from the start of the file.
	head := make([]byte, 44)
	if _, err := io.ReadFull(open.Audio, head); err != nil {
		t.Fatal(err)
	}
	if string(head[:4]) != "RIFF" {
		t.Fatalf("header = %q, want a WAV RIFF header", head[:4])
	}
	body := make([]byte, 16)
	if _, err := io.ReadFull(open.Audio, body); err != nil {
		t.Fatal(err)
	}
	if string(body) != string(pcm[:16]) {
		t.Fatal("first PCM bytes are wrong")
	}

	// Seek across the first segment boundary and read the window.
	start := int64(44 + recording.SegmentSize - 10)
	if _, err := open.Audio.Seek(start, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	window := make([]byte, 40)
	if _, err := io.ReadFull(open.Audio, window); err != nil {
		t.Fatal(err)
	}
	if string(window) != string(pcm[recording.SegmentSize-10:recording.SegmentSize+30]) {
		t.Fatal("window across the segment boundary is wrong")
	}

	// The access row is written before the audio row, both name alice as target.
	access := auditRowsFor(t, f.store, storage.AuditFilter{TargetUserID: "alice"}, auditContentAccess)
	// The access row names the resource kind (call) and the detail names the
	// read (recording_audio) and the reason.
	if len(access) != 1 || access[0].ActorUserID != "admin" || access[0].Outcome != "success" ||
		access[0].ResourceType != "call" || access[0].ResourceID != "c-alice" {
		t.Fatalf("access rows = %+v, want one success row on call c-alice", access)
	}
	if !strings.Contains(access[0].DetailJSON, `"resource":"recording_audio"`) ||
		!strings.Contains(access[0].DetailJSON, `"reason":"ticket 4411"`) {
		t.Fatalf("access detail = %q, want the resource and the reason", access[0].DetailJSON)
	}
	audio := auditRowsFor(t, f.store, storage.AuditFilter{TargetUserID: "alice"}, auditRecordingAudioRead)
	if len(audio) != 1 || audio[0].ActorUserID != "admin" || audio[0].Outcome != "success" || audio[0].ActorRole != auditRoleAdmin {
		t.Fatalf("audio rows = %+v, want one success row by admin", audio)
	}
	if access[0].ID >= audio[0].ID {
		t.Fatalf("access row id %d must be written before audio row id %d", access[0].ID, audio[0].ID)
	}
}

func TestAdminOpenRecordingAudioRangeIsRecordedInAuditDetail(t *testing.T) {
	f := newAdminRecordingFixture(t, make([]byte, 200))
	open, err := f.svc.AdminOpenRecordingAudio(context.Background(), adminStoreAdmin(), "c-alice", adminStoreReason, "bytes=0-99")
	if err != nil {
		t.Fatal(err)
	}
	_ = open.Close()
	rows := auditRowsFor(t, f.store, storage.AuditFilter{}, auditRecordingAudioRead)
	if len(rows) != 1 || !strings.Contains(rows[0].DetailJSON, "bytes=0-99") {
		t.Fatalf("audio rows = %+v, want the Range header in detail", rows)
	}
}

func TestAdminOpenRecordingAudioRefusalsWriteAccordingly(t *testing.T) {
	f := newAdminRecordingFixture(t, make([]byte, 64))
	ctx := context.Background()

	// A non-admin is forbidden and the attempt is recorded as denied, with no
	// target because the owner is not resolved on that path.
	_, err := f.svc.AdminOpenRecordingAudio(ctx, userActor("alice"), "c-alice", adminStoreReason, "")
	if errorCodeOf(t, err) != CodeForbidden {
		t.Fatalf("non-admin code = %v, want forbidden", errorCodeOf(t, err))
	}
	denied := auditRowsFor(t, f.store, storage.AuditFilter{Outcome: "denied"}, auditContentAccess)
	if len(denied) != 1 || denied[0].TargetUserID != "" || denied[0].ActorUserID != "alice" {
		t.Fatalf("denied rows = %+v, want one with no target", denied)
	}

	// A too-short reason is refused before any row is written.
	before := len(auditRowsFor(t, f.store, storage.AuditFilter{}, ""))
	_, err = f.svc.AdminOpenRecordingAudio(ctx, adminStoreAdmin(), "c-alice", "no", "")
	if errorCodeOf(t, err) != CodeInvalidInput {
		t.Fatalf("short reason code = %v, want invalid_input", errorCodeOf(t, err))
	}
	if after := len(auditRowsFor(t, f.store, storage.AuditFilter{}, "")); after != before {
		t.Fatalf("audit rows went from %d to %d on a refused reason; want no change", before, after)
	}

	// An unknown call is not_found and audited as denied.
	_, err = f.svc.AdminOpenRecordingAudio(ctx, adminStoreAdmin(), "c-nope", adminStoreReason, "")
	if errorCodeOf(t, err) != CodeNotFound {
		t.Fatalf("unknown call code = %v, want not_found", errorCodeOf(t, err))
	}
}

func TestAdminOpenRecordingAudioRejectsTamperedFile(t *testing.T) {
	f := newAdminRecordingFixture(t, make([]byte, 500))
	path, err := recording.Path(f.dataDir, "alice", "rec_admin")
	if err != nil {
		t.Fatal(err)
	}
	// Flip a byte inside the first encrypted segment's ciphertext.
	raw := readFileOrFail(t, path)
	raw[len(raw)/2] ^= 0xff
	writeFileOrFail(t, path, raw)

	open, err := f.svc.AdminOpenRecordingAudio(context.Background(), adminStoreAdmin(), "c-alice", adminStoreReason, "")
	if err == nil {
		// Opening can succeed; the authenticated read is what must fail.
		defer func() { _ = open.Close() }()
		buf := make([]byte, 500)
		if _, rerr := io.ReadFull(open.Audio, buf); rerr == nil {
			t.Fatal("reading a tampered recording returned silent bytes")
		}
		return
	}
	if errorCodeOf(t, err) != CodeInternal && errorCodeOf(t, err) != CodeUnavailable {
		t.Fatalf("tampered open code = %v", errorCodeOf(t, err))
	}
}

// --- Call-level configuration ---------------------------------------------

func TestNewServiceDefaultsWithoutAuditOrSessionStoreRefuse(t *testing.T) {
	s := statsStore(t)
	ctx := context.Background()
	svc := New(s)
	if _, err := svc.ListAuditEvents(ctx, adminStoreAdmin(), ListAuditEventsInput{Limit: 10}); errorCodeOf(t, err) != CodeInternal {
		t.Fatalf("audit without store = %v, want internal", errorCodeOf(t, err))
	}
	if _, err := svc.RevokeUserSessions(ctx, adminStoreAdmin(), "alice"); errorCodeOf(t, err) != CodeInternal {
		t.Fatalf("revoke without store = %v, want internal", errorCodeOf(t, err))
	}
	if _, err := svc.AdminOpenRecordingAudio(ctx, adminStoreAdmin(), "c-alice", adminStoreReason, ""); errorCodeOf(t, err) != CodeUnavailable {
		t.Fatalf("admin audio without content store = %v, want unavailable", errorCodeOf(t, err))
	}
}

func readFileOrFail(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeFileOrFail(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
