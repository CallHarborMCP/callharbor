package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// fakeAdminContent is an in-memory AdminContentStore. Owners map a call id to
// its owner, and users are known by id. Audit writes are kept and can be made to
// fail.
type fakeAdminContent struct {
	owners   map[string]string
	users    map[string]storage.User
	audits   []storage.AuditEvent
	auditErr error
}

func (f *fakeAdminContent) CallOwner(_ context.Context, callID string) (string, error) {
	if o, ok := f.owners[callID]; ok {
		return o, nil
	}
	return "", storage.ErrCallNotFound
}

func (f *fakeAdminContent) GetUserByID(_ context.Context, id string) (storage.User, error) {
	if u, ok := f.users[id]; ok {
		return u, nil
	}
	return storage.User{}, storage.ErrNotFound
}

func (f *fakeAdminContent) InsertAudit(_ context.Context, e storage.AuditEvent) error {
	if f.auditErr != nil {
		return f.auditErr
	}
	f.audits = append(f.audits, e)
	return nil
}

const adminReason = "support ticket 4411"

var (
	adminActor = Actor{UserID: "root", Admin: true, Scopes: []string{ScopeRead}}
	plainUser  = Actor{UserID: "bob", Scopes: []string{ScopeRead}}
)

// adminContentService builds a service whose owner "alice" owns call "c-1" and
// whose admin content store is fa. The detail, transcript and recording fakes
// are wired so an admin read reaches the real read code.
func adminContentService(t *testing.T, fa *fakeAdminContent) (*Service, *fakeDetails) {
	t.Helper()
	fd := &fakeDetails{
		owner:  "alice",
		brief:  storage.CallBrief{ContentJSON: `{"objective":"renew"}`, Version: 1, SHA256: "abc"},
		events: []storage.CallEventRow{{Seq: 1, Kind: "call.started"}},
	}
	svc := &Service{
		store:   detailStore{owner: "alice", call: "c-1"},
		details: fd,
		now:     func() time.Time { return time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC) },
	}
	svc.WithAdminContent(fa)
	return svc, fd
}

func newAdminContentFake() *fakeAdminContent {
	return &fakeAdminContent{
		owners: map[string]string{"c-1": "alice"},
		users: map[string]storage.User{
			"alice": {ID: "alice"},
			"bob":   {ID: "bob"},
		},
	}
}

// accessRows returns the admin.content_access rows, in order.
func accessRows(rows []storage.AuditEvent) []storage.AuditEvent {
	var out []storage.AuditEvent
	for _, r := range rows {
		if r.Action == auditContentAccess {
			out = append(out, r)
		}
	}
	return out
}

func TestAdminGetCallBriefWritesAccessRowBeforeReadAndAuditsAdminTarget(t *testing.T) {
	fa := newAdminContentFake()
	svc, fd := adminContentService(t, fa)

	res, err := svc.AdminGetCallBrief(context.Background(), adminActor, "c-1", adminReason)
	if err != nil {
		t.Fatalf("AdminGetCallBrief: %v", err)
	}
	if !res.Available || res.Brief == nil {
		t.Fatalf("brief not returned: %+v", res)
	}

	access := accessRows(fa.audits)
	if len(access) != 1 {
		t.Fatalf("access rows = %d, want 1", len(access))
	}
	a := access[0]
	if a.Outcome != auditOutcomeSuccess || a.ActorUserID != "root" || a.ActorRole != auditRoleAdmin ||
		a.TargetUserID != "alice" || a.ResourceType != contentKindCall || a.ResourceID != "c-1" {
		t.Fatalf("access row = %+v", a)
	}
	if a.DetailJSON != `{"reason":"support ticket 4411","resource":"brief"}` {
		t.Fatalf("access detail = %s", a.DetailJSON)
	}

	// The per-resource row is written by the read, with the admin as actor and
	// the owner as target.
	if len(fd.audits) != 1 {
		t.Fatalf("brief rows = %d, want 1", len(fd.audits))
	}
	r := fd.audits[0]
	if r.Action != auditCallBriefRead || r.ActorUserID != "root" || r.ActorRole != auditRoleAdmin || r.TargetUserID != "alice" {
		t.Fatalf("brief row = %+v", r)
	}
}

func TestAdminReadAccessRowIsWrittenBeforeTheRead(t *testing.T) {
	fa := newAdminContentFake()
	fa.auditErr = errors.New("disk full")
	svc, fd := adminContentService(t, fa)

	_, err := svc.AdminGetCallBrief(context.Background(), adminActor, "c-1", adminReason)
	if AsError(err).Code != CodeInternal {
		t.Fatalf("audit failure = %v, want internal", err)
	}
	if len(fd.audits) != 0 {
		t.Fatalf("read wrote %d rows after the access row failed; want none", len(fd.audits))
	}
}

func TestAdminReasonRefusedWithNoRowsAndNoData(t *testing.T) {
	cases := map[string]string{
		"missing": "",
		"blank":   "   ",
		"short":   "ab",
		"long":    strings.Repeat("x", maxReasonRunes+1),
		"control": "ticket\n4411",
		"tab":     "ticket\t4411",
	}
	for name, reason := range cases {
		t.Run(name, func(t *testing.T) {
			fa := newAdminContentFake()
			svc, fd := adminContentService(t, fa)
			_, err := svc.AdminGetCallBrief(context.Background(), adminActor, "c-1", reason)
			if AsError(err).Code != CodeInvalidInput {
				t.Fatalf("err = %v, want invalid_input", err)
			}
			if len(fa.audits) != 0 || len(fd.audits) != 0 {
				t.Fatalf("rows written for a bad reason: access=%d read=%d", len(fa.audits), len(fd.audits))
			}
		})
	}
}

func TestAdminReasonIsTrimmedBeforeAudit(t *testing.T) {
	fa := newAdminContentFake()
	svc, _ := adminContentService(t, fa)
	if _, err := svc.AdminGetCallBrief(context.Background(), adminActor, "c-1", "  "+adminReason+"  "); err != nil {
		t.Fatalf("AdminGetCallBrief: %v", err)
	}
	if got := accessRows(fa.audits)[0].DetailJSON; !strings.Contains(got, `"reason":"support ticket 4411"`) {
		t.Fatalf("access detail not trimmed: %s", got)
	}
}

func TestAdminNonAdminDeniedAndAuditedWithoutTarget(t *testing.T) {
	fa := newAdminContentFake()
	svc, fd := adminContentService(t, fa)

	_, err := svc.AdminGetCallBrief(context.Background(), plainUser, "c-1", adminReason)
	if AsError(err).Code != CodeForbidden {
		t.Fatalf("err = %v, want forbidden", err)
	}
	if len(fd.audits) != 0 {
		t.Fatalf("non-admin reached the read")
	}
	if len(fa.audits) != 1 {
		t.Fatalf("denied rows = %d, want 1", len(fa.audits))
	}
	d := fa.audits[0]
	if d.Outcome != auditOutcomeDenied || d.Action != auditContentAccess || d.TargetUserID != "" || d.ActorUserID != "bob" {
		t.Fatalf("denied row = %+v", d)
	}
}

func TestAdminUnauthenticatedScopeIsRefused(t *testing.T) {
	fa := newAdminContentFake()
	svc, _ := adminContentService(t, fa)
	noScope := Actor{UserID: "root", Admin: true}
	_, err := svc.AdminGetCallBrief(context.Background(), noScope, "c-1", adminReason)
	if AsError(err).Code != CodeInsufficientScope {
		t.Fatalf("err = %v, want insufficient_scope", err)
	}
	if len(fa.audits) != 0 {
		t.Fatalf("scope refusal wrote %d rows", len(fa.audits))
	}
}

func TestAdminUnknownCallIsNotFoundDeniedWithNullTarget(t *testing.T) {
	fa := newAdminContentFake()
	svc, fd := adminContentService(t, fa)

	_, err := svc.AdminGetCallBrief(context.Background(), adminActor, "c-missing", adminReason)
	if AsError(err).Code != CodeNotFound {
		t.Fatalf("err = %v, want not_found", err)
	}
	if len(fd.audits) != 0 {
		t.Fatalf("read reached for a missing call")
	}
	if len(fa.audits) != 1 {
		t.Fatalf("denied rows = %d, want 1", len(fa.audits))
	}
	d := fa.audits[0]
	if d.Outcome != auditOutcomeDenied || d.TargetUserID != "" || d.ResourceID != "c-missing" ||
		d.DetailJSON != `{"reason":"not_found","resource":"brief"}` {
		t.Fatalf("denied row = %+v", d)
	}
}

func TestAdminUnknownUserIsNotFoundDeniedWithNullTarget(t *testing.T) {
	fa := newAdminContentFake()
	svc, _ := adminContentService(t, fa)

	_, err := svc.AdminListUserCalls(context.Background(), adminActor, "ghost", adminReason, ListCallsInput{})
	if AsError(err).Code != CodeNotFound {
		t.Fatalf("err = %v, want not_found", err)
	}
	if len(fa.audits) != 1 {
		t.Fatalf("denied rows = %d, want 1", len(fa.audits))
	}
	d := fa.audits[0]
	if d.Outcome != auditOutcomeDenied || d.TargetUserID != "" || d.ResourceID != "ghost" {
		t.Fatalf("denied row = %+v", d)
	}
}

func TestAdminListUserCallsRecordsUserAccessAndReadsOwnerScope(t *testing.T) {
	fa := newAdminContentFake()
	svc, _ := adminContentService(t, fa)
	st := &fakeStore{calls: []storage.Call{{
		ID: "c-1", OwnerUserID: "alice", Status: "completed",
		CreatedAt: "2026-11-23T10:00:00Z", UpdatedAt: "2026-11-23T10:00:00Z",
	}}}
	svc.store = st

	if _, err := svc.AdminListUserCalls(context.Background(), adminActor, "alice", adminReason, ListCallsInput{}); err != nil {
		t.Fatalf("AdminListUserCalls: %v", err)
	}
	if st.lastOwner != "alice" {
		t.Fatalf("storage owner = %q, want alice", st.lastOwner)
	}
	access := accessRows(fa.audits)
	if len(access) != 1 || access[0].ResourceType != contentKindUser || access[0].ResourceID != "alice" ||
		access[0].TargetUserID != "alice" || access[0].DetailJSON != `{"reason":"support ticket 4411","resource":"calls"}` {
		t.Fatalf("access row = %+v", access)
	}
}

func TestAdminAuditFailureReturnsInternalAndNoDataForEveryResource(t *testing.T) {
	fa := newAdminContentFake()
	fa.auditErr = errors.New("write failed")
	svc, fd := adminContentService(t, fa)
	ctx := context.Background()

	calls := map[string]func() error{
		"call":  func() error { _, err := svc.AdminGetCall(ctx, adminActor, "c-1", adminReason); return err },
		"brief": func() error { _, err := svc.AdminGetCallBrief(ctx, adminActor, "c-1", adminReason); return err },
		"events": func() error {
			_, err := svc.AdminGetCallEvents(ctx, adminActor, "c-1", adminReason, GetCallEventsInput{})
			return err
		},
		"transcript": func() error {
			_, err := svc.AdminGetTranscript(ctx, adminActor, "c-1", adminReason, GetTranscriptInput{})
			return err
		},
		"recording": func() error { _, err := svc.AdminGetRecording(ctx, adminActor, "c-1", adminReason); return err },
	}
	for name, call := range calls {
		if got := AsError(call()).Code; got != CodeInternal {
			t.Fatalf("%s: code = %v, want internal", name, got)
		}
	}
	if len(fd.audits) != 0 {
		t.Fatalf("reads wrote %d rows after the access row failed", len(fd.audits))
	}
}

func TestAdminContentUnavailableWithoutStore(t *testing.T) {
	svc := &Service{store: detailStore{owner: "alice", call: "c-1"}, now: time.Now}
	_, err := svc.AdminGetCallBrief(context.Background(), adminActor, "c-1", adminReason)
	if AsError(err).Code != CodeUnavailable {
		t.Fatalf("err = %v, want unavailable", err)
	}
}

// Owner reads keep their existing audit fields: role user, and the actor as the
// target. The admin row fields must not leak into an owner read.
func TestOwnerReadAuditRowUnchangedByScope(t *testing.T) {
	fd := &fakeDetails{owner: "alice", brief: storage.CallBrief{ContentJSON: `{"objective":"renew"}`, Version: 1, SHA256: "abc"}}
	svc := detailService(t, fd)
	if _, err := svc.GetCallBrief(context.Background(), detailAlice, "c-1"); err != nil {
		t.Fatalf("GetCallBrief: %v", err)
	}
	if len(fd.audits) != 1 {
		t.Fatalf("rows = %d, want 1", len(fd.audits))
	}
	r := fd.audits[0]
	if r.ActorUserID != "alice" || r.ActorRole != auditRoleUser || r.TargetUserID != "alice" {
		t.Fatalf("owner row = %+v", r)
	}
}
