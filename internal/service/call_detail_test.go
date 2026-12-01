package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// fakeDetails is an in-memory CallDetailStore. Reads for a caller who does not
// own the call return nothing, as the storage layer does. Audit writes are kept
// and can be made to fail.
type fakeDetails struct {
	brief    storage.CallBrief
	briefErr error
	events   []storage.CallEventRow
	owner    string
	audits   []storage.AuditEvent
	auditErr error
}

func (f *fakeDetails) GetCallBrief(_ context.Context, owner, _ string) (storage.CallBrief, error) {
	if f.briefErr != nil {
		return storage.CallBrief{}, f.briefErr
	}
	if owner != f.owner || f.brief.ContentJSON == "" {
		return storage.CallBrief{}, storage.ErrCallNotFound
	}
	return f.brief, nil
}

func (f *fakeDetails) ListCallEvents(_ context.Context, owner, _ string, afterSeq, limit int) ([]storage.CallEventRow, error) {
	if owner != f.owner {
		return []storage.CallEventRow{}, nil
	}
	out := []storage.CallEventRow{}
	for _, e := range f.events {
		if e.Seq > afterSeq && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeDetails) InsertAudit(_ context.Context, e storage.AuditEvent) error {
	if f.auditErr != nil {
		return f.auditErr
	}
	f.audits = append(f.audits, e)
	return nil
}

// detailStore answers the one call read the detail paths make. The embedded
// Store is nil, so any other method panics and a test notices the extra read.
type detailStore struct {
	Store
	owner string
	call  string
}

func (d detailStore) GetCall(_ context.Context, owner, id string) (storage.Call, error) {
	if owner != d.owner || id != d.call {
		return storage.Call{}, storage.ErrCallNotFound
	}
	return storage.Call{ID: id}, nil
}

func detailService(t *testing.T, fd *fakeDetails) *Service {
	t.Helper()
	fd.owner = "alice"
	return &Service{
		store:   detailStore{owner: "alice", call: "c-1"},
		details: fd,
		now:     func() time.Time { return time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC) },
	}
}

var detailAlice = Actor{UserID: "alice", Scopes: []string{ScopeRead}}

func TestSanitizeEventDetailAllowlistsScalarsOnly(t *testing.T) {
	d := sanitizeEventDetail("provider.event",
		`{"code":"rate_limit","status":"ok","audible":true,"played_ms":120,"sent_ms":300,`+
			`"caused_by":"caller_turn:4","turn_seq":7,"quality_flags":["a","b"],`+
			`"transcript":"secret words","nested":{"x":1},"item_id":"item_9"}`)
	if d.Code == nil || *d.Code != "rate_limit" || d.Status == nil || d.PlayedMS == nil || *d.PlayedMS != 120 {
		t.Fatalf("allowlisted scalars missing: %+v", d)
	}
	if d.Audible == nil || !*d.Audible || d.TurnSeq == nil || *d.TurnSeq != 7 || len(d.QualityFlags) != 2 {
		t.Fatalf("allowlisted scalars missing: %+v", d)
	}
	if d.Invalid != nil || d.Reason != nil {
		t.Fatalf("unexpected keys set: %+v", d)
	}
}

func TestSanitizeEventDetailDropsOversizedAndWrongTypes(t *testing.T) {
	long := strings.Repeat("x", maxDetailStringRunes+1)
	d := sanitizeEventDetail("provider.event", `{"code":"`+long+`","reason":7,"quality_flags":["`+strings.Repeat("f", maxDetailFlagRunes+1)+`","ok"]}`)
	if d.Code != nil || d.Reason != nil {
		t.Fatalf("oversized or wrong-typed values kept: %+v", d)
	}
	if len(d.QualityFlags) != 1 || d.QualityFlags[0] != "ok" {
		t.Fatalf("flags = %v, want only ok", d.QualityFlags)
	}
}

// A provider event id is the value the recorder stores in lastCut when no caller
// turn exists. It must never reach the API, in any position.
func TestSanitizeEventDetailNeverReturnsProviderEventIDAsCause(t *testing.T) {
	providerIDs := []string{
		"evt_9f3c2a7b1d",
		"event_01HZX8Y3Q4R5S6T7U8V9W0XYZ",
		"caller_turn:0",
		"caller_turn:-3",
		"caller_turn:04",
		"caller_turn:12x",
		"ch_oob_caller_turn:4",
		"item_123",
	}
	for _, id := range providerIDs {
		raw, err := json.Marshal(map[string]string{"caused_by": id})
		if err != nil {
			t.Fatal(err)
		}
		d := sanitizeEventDetail("provider.speech_started", string(raw))
		if d.CausedBy == nil || *d.CausedBy != causedByProviderSpeech {
			t.Fatalf("caused_by for %q = %v, want %q", id, d.CausedBy, causedByProviderSpeech)
		}
	}
	// A real local caller-turn cause passes unchanged.
	d := sanitizeEventDetail("provider.event", `{"caused_by":"caller_turn:12"}`)
	if d.CausedBy == nil || *d.CausedBy != "caller_turn:12" {
		t.Fatalf("local caller-turn cause = %v, want caller_turn:12", d.CausedBy)
	}
	// A cut with no cause carries no caused_by at all.
	none := sanitizeEventDetail("provider.event", `{"audible":true}`)
	if none.CausedBy != nil {
		t.Fatalf("absent cause = %v, want nil", *none.CausedBy)
	}
}

// Free text in provider strings is dropped, not sanitised: spaces, quotes and
// other punctuation mean the value is not a token.
func TestSanitizeEventDetailDropsFreeTextProviderStrings(t *testing.T) {
	payload := `{"code":"rate limit exceeded","reason":"caller said \"hello\"","status":"it's <b>bad</b>",` +
		`"quality_flags":["ok"]}`
	d := sanitizeEventDetail("provider.error", payload)
	if d.Code != nil || d.Reason != nil || d.Status != nil {
		t.Fatalf("free text kept: code=%v reason=%v status=%v", d.Code, d.Reason, d.Status)
	}
	if len(d.QualityFlags) != 1 || d.QualityFlags[0] != "ok" {
		t.Fatalf("flags = %v, want only ok", d.QualityFlags)
	}

	// Token values, including the separators providerCode allows, are kept.
	kept := sanitizeEventDetail("provider.error", `{"code":"response.failed-429_x","reason":"busy","status":"completed"}`)
	if kept.Code == nil || *kept.Code != "response.failed-429_x" || kept.Reason == nil || kept.Status == nil {
		t.Fatalf("token values dropped: %+v", kept)
	}
}

func TestSanitizeEventDetailAssessmentExposesOnlyInvalid(t *testing.T) {
	d := sanitizeEventDetail("assessment.reported", `{"outcome":"success","evidence":[{"quote":"secret"}]}`)
	if d.Invalid == nil || *d.Invalid {
		t.Fatalf("invalid = %v, want false", d.Invalid)
	}
	if d.Code != nil || d.Status != nil || d.Reason != nil {
		t.Fatalf("assessment detail leaked fields: %+v", d)
	}
	bad := sanitizeEventDetail("assessment.reported", `{"invalid":true}`)
	if bad.Invalid == nil || !*bad.Invalid {
		t.Fatalf("invalid marker lost: %+v", bad)
	}
}

func TestGetCallEventsAuditFailureFailsRequest(t *testing.T) {
	fd := &fakeDetails{auditErr: errors.New("disk full")}
	svc := detailService(t, fd)
	_, err := svc.GetCallEvents(context.Background(), detailAlice, GetCallEventsInput{CallID: "c-1"})
	if AsError(err).Code != CodeInternal {
		t.Fatalf("audit failure returned %v, want internal", err)
	}
}

func TestGetCallBriefAuditFailureFailsRequest(t *testing.T) {
	fd := &fakeDetails{auditErr: errors.New("disk full"), brief: storage.CallBrief{ContentJSON: `{"objective":"x"}`, Version: 1, SHA256: strings.Repeat("a", 64)}}
	svc := detailService(t, fd)
	_, err := svc.GetCallBrief(context.Background(), detailAlice, "c-1")
	if AsError(err).Code != CodeInternal {
		t.Fatalf("audit failure returned %v, want internal", err)
	}
}

func TestGetCallBriefForeignIsAuditedDenied(t *testing.T) {
	fd := &fakeDetails{brief: storage.CallBrief{ContentJSON: `{"objective":"x"}`, Version: 1}}
	svc := detailService(t, fd)
	_, err := svc.GetCallBrief(context.Background(), Actor{UserID: "bob", Scopes: []string{ScopeRead}}, "c-1")
	if AsError(err).Code != CodeNotFound {
		t.Fatalf("foreign = %v, want not_found", err)
	}
	if len(fd.audits) != 1 || fd.audits[0].Action != auditCallBriefRead || fd.audits[0].Outcome != auditOutcomeDenied {
		t.Fatalf("audit = %+v", fd.audits)
	}
}

func TestGetCallBriefPurgedIsAvailableFalseNotError(t *testing.T) {
	fd := &fakeDetails{}
	svc := detailService(t, fd)
	res, err := svc.GetCallBrief(context.Background(), detailAlice, "c-1")
	if err != nil {
		t.Fatalf("purged = %v", err)
	}
	if res.Available || res.Brief != nil || res.Version != nil || res.SHA256 != nil {
		t.Fatalf("purged result = %+v", res)
	}
}

func TestGetCallBriefUndecodableStoredBriefIsInternal(t *testing.T) {
	fd := &fakeDetails{brief: storage.CallBrief{ContentJSON: `{not json`, Version: 1}}
	svc := detailService(t, fd)
	if _, err := svc.GetCallBrief(context.Background(), detailAlice, "c-1"); AsError(err).Code != CodeInternal {
		t.Fatalf("undecodable brief = %v, want internal", err)
	}
}

func TestEventCursorRejectsTranscriptCursor(t *testing.T) {
	tc := base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"s":3}`))
	if _, err := decodeEventCursor(tc); AsError(err).Code != CodeInvalidInput {
		t.Fatalf("transcript cursor accepted: %v", err)
	}
	ok := encodeEventCursor(3)
	if s, err := decodeEventCursor(ok); err != nil || s != 3 {
		t.Fatalf("round trip = %d, %v", s, err)
	}
}
