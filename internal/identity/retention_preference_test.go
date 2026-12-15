package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/storage"
	_ "modernc.org/sqlite"
)

// retentionFixture opens a migrated store at a known path, sets the
// installation maximums to 100 recording and 200 transcript days with a
// 365-day audit window, and creates root, ops, alice and bob.
func retentionFixture(t *testing.T) (*Service, *storage.Store, map[string]session, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "retention.db")
	store, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	clk := &clock{t: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	svc, err := NewService(store, clk.now)
	if err != nil {
		t.Fatal(err)
	}
	svc.WithRetentionDefaults(30, 90).WithRetentionLimits(100, 200, 365)
	if _, err := svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	root := loginSession(t, svc, "root", pwAdmin)
	if _, err := svc.CreateUser(ctx, root.p, "ops", pwAdmin, RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(ctx, root.p, "alice", pwUser, RoleUser); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(ctx, root.p, "bob", pwUser, RoleUser); err != nil {
		t.Fatal(err)
	}
	return svc, store, map[string]session{
		"root":  root,
		"ops":   loginSession(t, svc, "ops", pwAdmin),
		"alice": loginSession(t, svc, "alice", pwUser),
		"bob":   loginSession(t, svc, "bob", pwUser),
	}, raw
}

// retentionHTTP is the identity HTTP mux over the retention fixture's service.
func retentionHTTP(t *testing.T) *http.ServeMux {
	t.Helper()
	svc, _, _, _ := retentionFixture(t)
	mux := http.NewServeMux()
	NewHandler(svc).Register(mux)
	return mux
}

func TestRetentionPreferenceDefaultsAndEffectiveView(t *testing.T) {
	svc, _, sess, _ := retentionFixture(t)
	got, err := svc.GetRetentionPreference(context.Background(), sess["alice"].p)
	if err != nil {
		t.Fatal(err)
	}
	if got.RecordingRetentionDays != 30 || got.TranscriptRetentionDays != 90 {
		t.Fatalf("stored = %+v", got)
	}
	if got.EffectiveRecordingRetentionDays != 30 || got.EffectiveTranscriptRetentionDays != 90 ||
		got.MaxRecordingRetentionDays != 100 || got.MaxTranscriptRetentionDays != 200 || got.AuditRetentionDays != 365 {
		t.Fatalf("view = %+v", got)
	}
}

func TestRetentionPreferenceRejectsOutOfRange(t *testing.T) {
	svc, _, sess, _ := retentionFixture(t)
	ctx := context.Background()
	for _, in := range []RetentionPreferenceInput{
		{RecordingDays: 0, TranscriptDays: 10},
		{RecordingDays: 101, TranscriptDays: 10},
		{RecordingDays: 10, TranscriptDays: 0},
		{RecordingDays: 10, TranscriptDays: 201},
	} {
		if _, err := svc.SetRetentionPreference(ctx, sess["alice"].p, in); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%+v = %v, want ErrInvalidInput", in, err)
		}
	}
}

func TestRetentionPreferenceSaveClampsNothingAndIsPerUser(t *testing.T) {
	svc, store, sess, _ := retentionFixture(t)
	ctx := context.Background()
	got, err := svc.SetRetentionPreference(ctx, sess["alice"].p, RetentionPreferenceInput{RecordingDays: 100, TranscriptDays: 200})
	if err != nil {
		t.Fatal(err)
	}
	if got.RecordingRetentionDays != 100 || got.TranscriptRetentionDays != 200 {
		t.Fatalf("saved = %+v, want the values as given", got)
	}
	bob, err := store.GetRetentionPreference(ctx, userID(t, store, "bob"))
	if err != nil {
		t.Fatal(err)
	}
	if bob.RecordingRetentionDays != 30 || bob.TranscriptRetentionDays != 90 {
		t.Fatalf("bob's retention changed by alice's write: %+v", bob)
	}
}

func TestRetentionPreferenceLeavesOptInUnchanged(t *testing.T) {
	svc, store, sess, _ := retentionFixture(t)
	ctx := context.Background()
	alice := sess["alice"].p
	if _, err := svc.SetRetentionPreference(ctx, alice, RetentionPreferenceInput{RecordingDays: 10, TranscriptDays: 20}); err != nil {
		t.Fatal(err)
	}
	if got := recordingState(t, store, "alice"); got.Enabled || got.AcknowledgedAt != "" {
		t.Fatalf("opt-in OFF changed by a retention write: %+v", got)
	}
	if _, err := svc.SetRecordingPreference(ctx, alice, true, true); err != nil {
		t.Fatal(err)
	}
	before := recordingState(t, store, "alice")
	if _, err := svc.SetRetentionPreference(ctx, alice, RetentionPreferenceInput{RecordingDays: 11, TranscriptDays: 21}); err != nil {
		t.Fatal(err)
	}
	after := recordingState(t, store, "alice")
	if !after.Enabled || after.AcknowledgedAt != before.AcknowledgedAt {
		t.Fatalf("opt-in ON changed by a retention write: before %+v after %+v", before, after)
	}
}

func TestRetentionPreferenceAuditRowHoldsOnlyNumbers(t *testing.T) {
	svc, store, sess, _ := retentionFixture(t)
	ctx := context.Background()
	if _, err := svc.SetRetentionPreference(ctx, sess["alice"].p, RetentionPreferenceInput{RecordingDays: 12, TranscriptDays: 34}); err != nil {
		t.Fatal(err)
	}
	n, err := store.CountAuditEvents(ctx, "retention.preference_changed", "success")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("retention audit rows = %d, want 1", n)
	}
}

func TestRetentionPreferenceHTTPAuthAndStrictBody(t *testing.T) {
	mux := retentionHTTP(t)
	ck, csrf := loginHTTP(t, mux, "alice", pwUser)
	valid := map[string]int{"recording_retention_days": 10, "transcript_retention_days": 20}

	if rec := do(t, mux, http.MethodGet, "/api/preferences/retention", nil, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET = %d", rec.Code)
	}
	if rec := do(t, mux, http.MethodPut, "/api/preferences/retention", valid, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous PUT = %d", rec.Code)
	}
	if rec := do(t, mux, http.MethodPut, "/api/preferences/retention", valid, ck, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("PUT without CSRF = %d, want 403", rec.Code)
	}
	if rec := do(t, mux, http.MethodPut, "/api/preferences/retention", valid, ck, "wrong-token-value"); rec.Code != http.StatusForbidden {
		t.Fatalf("PUT with wrong CSRF = %d, want 403", rec.Code)
	}
	unknown := map[string]any{"recording_retention_days": 10, "transcript_retention_days": 20, "user_id": "root"}
	if rec := do(t, mux, http.MethodPut, "/api/preferences/retention", unknown, ck, csrf); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400", rec.Code)
	}
	if rec := do(t, mux, http.MethodPut, "/api/preferences/retention", map[string]int{"recording_retention_days": 10}, ck, csrf); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing transcript field = %d, want 400", rec.Code)
	}
	if rec := do(t, mux, http.MethodPut, "/api/preferences/retention", map[string]int{"recording_retention_days": 0, "transcript_retention_days": 20}, ck, csrf); rec.Code != http.StatusBadRequest {
		t.Fatalf("zero value = %d, want 400", rec.Code)
	}
	if rec := do(t, mux, http.MethodPut, "/api/preferences/retention", map[string]int{"recording_retention_days": 101, "transcript_retention_days": 20}, ck, csrf); rec.Code != http.StatusBadRequest {
		t.Fatalf("over max = %d, want 400", rec.Code)
	}
	rec := do(t, mux, http.MethodPut, "/api/preferences/retention", valid, ck, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"recording_retention_days", "transcript_retention_days", "effective_recording_retention_days",
		"effective_transcript_retention_days", "max_recording_retention_days", "max_transcript_retention_days", "audit_retention_days"} {
		if _, ok := out[k]; !ok {
			t.Fatalf("response missing %s: %v", k, out)
		}
	}
	if out["recording_retention_days"] != float64(10) || out["transcript_retention_days"] != float64(20) {
		t.Fatalf("response values = %v", out)
	}
	if _, ok := out["user_id"]; ok {
		t.Fatalf("response exposes a user id: %v", out)
	}
	if rec := do(t, mux, http.MethodGet, "/api/preferences/retention", nil, ck, ""); rec.Code != http.StatusOK {
		t.Fatalf("GET = %d", rec.Code)
	}
}

// TestAdminPatchRefusesRetentionFields checks that the admin user update does
// not accept retention fields for any user. The strict decode refuses them.
func TestAdminPatchRefusesRetentionFields(t *testing.T) {
	mux := retentionHTTP(t)
	rootCk, rootCSRF := loginHTTP(t, mux, "root", pwAdmin)
	bobID := ""
	rec := do(t, mux, http.MethodGet, "/api/users", nil, rootCk, "")
	var list struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, u := range list.Users {
		if u.Username == "bob" {
			bobID = u.ID
		}
	}
	if bobID == "" {
		t.Fatal("bob not listed")
	}
	for _, body := range []map[string]any{
		{"recording_retention_days": 5},
		{"transcript_retention_days": 5},
		{"role": "user", "recording_retention_days": 5},
	} {
		rec := do(t, mux, http.MethodPatch, "/api/users/"+bobID, body, rootCk, rootCSRF)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PATCH %v = %d %s, want 400", body, rec.Code, rec.Body.String())
		}
	}
}

func TestRecordingPreferenceReportsEffectiveRetentionAboveLoweredMax(t *testing.T) {
	svc, store, sess, raw := retentionFixture(t)
	ctx := context.Background()
	if _, err := raw.ExecContext(ctx, `UPDATE users SET recording_retention_days = 300 WHERE id = ?`, userID(t, store, "alice")); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetRecordingPreference(ctx, sess["alice"].p)
	if err != nil {
		t.Fatal(err)
	}
	if got.RetentionDays != 100 {
		t.Fatalf("retention_days = %d, want the effective 100", got.RetentionDays)
	}
	ret, err := svc.GetRetentionPreference(ctx, sess["alice"].p)
	if err != nil {
		t.Fatal(err)
	}
	if ret.RecordingRetentionDays != 300 || ret.EffectiveRecordingRetentionDays != 100 {
		t.Fatalf("stored %d, effective %d: want 300 stored and 100 effective", ret.RecordingRetentionDays, ret.EffectiveRecordingRetentionDays)
	}
}
