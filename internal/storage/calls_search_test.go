package storage

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/outcome"
)

// seedSearchCall inserts an ended call for owner with a to number and an
// optional brief recipient. It writes rows directly because the test needs only
// the columns search reads; the brief JSON has the production shape.
func seedSearchCall(t *testing.T, s *Store, id, owner, to, recipient, createdAt string) {
	t.Helper()
	ctx := context.Background()
	brief := `{"version":1,"objective":"o"`
	if recipient != "" {
		brief += `,"recipient":"` + recipient + `"`
	}
	brief += `}`
	// Only terminal calls may carry ended_at (schema CHECK), so seeded calls are
	// ended at creation time.
	_, err := s.db.ExecContext(ctx, `INSERT INTO calls
		(id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at)
		VALUES (?, ?, ?, ?, ?, ?, 'ended', 300, ?, ?, ?)`,
		id, owner, owner+"-tel", owner+"-ai", "k-"+id, to, createdAt, createdAt, createdAt)
	if err != nil {
		t.Fatalf("seed call %s: %v", id, err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO call_briefs
		(call_id, owner_user_id, version, content_json, content_sha256, created_at)
		VALUES (?, ?, 1, ?, ?, ?)`,
		id, owner, brief, "0000000000000000000000000000000000000000000000000000000000000000", createdAt)
	if err != nil {
		t.Fatalf("seed brief %s: %v", id, err)
	}
}

func idSet(calls []Call) map[string]bool {
	out := map[string]bool{}
	for _, c := range calls {
		out[c.ID] = true
	}
	return out
}

func TestListCallsSearchMatchesRecipientAndNumberCaseInsensitively(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	seedSearchCall(t, s, "c-dentist", "alice", "+14155550101", "Dr. Ana Lopez", "2026-11-24T10:00:00.000Z")
	seedSearchCall(t, s, "c-number", "alice", "+14155550199", "", "2026-11-24T09:00:00.000Z")
	seedSearchCall(t, s, "c-other", "alice", "+442071838750", "Bob", "2026-11-24T08:00:00.000Z")

	cases := map[string][]string{
		"lopez":          {"c-dentist"},
		"LOPEZ":          {"c-dentist"},
		"+14155550199":   {"c-number"},
		"4155550":        {"c-dentist", "c-number"},
		"+1 415 555":     {"c-dentist", "c-number"},
		"+1-415-555":     {"c-dentist", "c-number"},
		"(415) 555-0101": {"c-dentist"},
		"nomatch":        {},
	}
	for q, want := range cases {
		got, err := s.ListCalls(ctx, "alice", CallFilter{Query: q}, nil, 50)
		if err != nil {
			t.Fatalf("ListCalls(%q): %v", q, err)
		}
		gotSet := idSet(got)
		if len(gotSet) != len(want) {
			t.Fatalf("query %q matched %v, want %v", q, gotSet, want)
		}
		for _, w := range want {
			if !gotSet[w] {
				t.Fatalf("query %q missed %s; matched %v", q, w, gotSet)
			}
		}
	}
}

func TestListCallsSearchTreatsLikeWildcardsLiterally(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	seedSearchCall(t, s, "c-a", "alice", "+14155550101", "Ana%Smith", "2026-11-24T10:00:00.000Z")
	seedSearchCall(t, s, "c-b", "alice", "+14155550102", "Anaxsmith", "2026-11-24T09:00:00.000Z")
	seedSearchCall(t, s, "c-c", "alice", "+14155550103", "Ana_Lee", "2026-11-24T08:00:00.000Z")
	seedSearchCall(t, s, "c-d", "alice", "+14155550104", "AnaXLee", "2026-11-24T07:00:00.000Z")

	// A LIKE pattern would match every row; instr treats % and _ as text.
	for _, q := range []string{"%", "_", "a%s", "a_l"} {
		got, err := s.ListCalls(ctx, "alice", CallFilter{Query: q}, nil, 50)
		if err != nil {
			t.Fatalf("ListCalls(%q): %v", q, err)
		}
		switch q {
		case "%":
			if !idSet(got)["c-a"] || len(got) != 1 {
				t.Fatalf("query %% matched %v, want only c-a", idSet(got))
			}
		case "_":
			if !idSet(got)["c-c"] || len(got) != 1 {
				t.Fatalf("query _ matched %v, want only c-c", idSet(got))
			}
		case "a%s":
			if !idSet(got)["c-a"] || len(got) != 1 {
				t.Fatalf("query a%%s matched %v, want only c-a", idSet(got))
			}
		case "a_l":
			if !idSet(got)["c-c"] || len(got) != 1 {
				t.Fatalf("query a_l matched %v, want only c-c", idSet(got))
			}
		}
	}
}

func TestListCallsSearchNeverMatchesEverythingForSeparatorOnlyQuery(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	seedSearchCall(t, s, "c-a", "alice", "+14155550101", "", "2026-11-24T10:00:00.000Z")
	seedSearchCall(t, s, "c-b", "alice", "+14155550102", "Ana", "2026-11-24T09:00:00.000Z")

	// "-" strips to nothing; it must not degrade into an empty substring that
	// matches every call. The raw "-" matches nothing here.
	got, err := s.ListCalls(ctx, "alice", CallFilter{Query: "-"}, nil, 50)
	if err != nil {
		t.Fatalf("ListCalls: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("separator-only query matched %v, want none", ids(got))
	}
}

func TestListCallsSearchIsOwnerScoped(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	seedSearchCall(t, s, "alice-lopez", "alice", "+14155550101", "Lopez", "2026-11-24T10:00:00.000Z")
	seedSearchCall(t, s, "bob-lopez", "bob", "+14155550102", "Lopez", "2026-11-24T10:00:00.000Z")

	got, err := s.ListCalls(ctx, "alice", CallFilter{Query: "lopez"}, nil, 50)
	if err != nil {
		t.Fatalf("ListCalls: %v", err)
	}
	if len(got) != 1 || got[0].ID != "alice-lopez" {
		t.Fatalf("alice search matched %v, want only alice-lopez", ids(got))
	}
}

func TestListCallsRecipientIsOwnerJoinedNotCrossTenant(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	seedSearchCall(t, s, "alice-call", "alice", "+14155550101", "", "2026-11-24T10:00:00.000Z")
	// Bob's brief names "Zed". It must not leak into alice's search.
	seedSearchCall(t, s, "bob-call", "bob", "+14155550102", "Zed", "2026-11-24T10:00:00.000Z")

	got, err := s.ListCalls(ctx, "alice", CallFilter{Query: "zed"}, nil, 50)
	if err != nil {
		t.Fatalf("ListCalls: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("alice matched bob's recipient: %v", ids(got))
	}
}

func TestListCallsOutcomeFilterIncludesPending(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	seedSearchCall(t, s, "c-success", "alice", "+14155550101", "", "2026-11-24T10:00:00.000Z")
	seedSearchCall(t, s, "c-pending", "alice", "+14155550102", "", "2026-11-24T09:00:00.000Z")
	// Outcome fields are written together by RecordTaskOutcome, as production does.
	if _, err := s.db.ExecContext(ctx, `UPDATE calls SET status = 'ended', ended_at = ? WHERE id IN ('c-success', 'c-pending')`, testTime); err != nil {
		t.Fatalf("set ended: %v", err)
	}
	ok, err := s.RecordTaskOutcome(ctx, "c-success", outcome.Result{Outcome: outcome.Success, Source: outcome.SourceTechnical, ReasonCodes: []string{"objective_met"}}, mustParse(testTime))
	if err != nil || !ok {
		t.Fatalf("RecordTaskOutcome: ok=%v err=%v", ok, err)
	}

	success, err := s.ListCalls(ctx, "alice", CallFilter{Outcome: "success"}, nil, 50)
	if err != nil {
		t.Fatalf("success: %v", err)
	}
	if len(success) != 1 || success[0].ID != "c-success" {
		t.Fatalf("success matched %v", ids(success))
	}
	pending, err := s.ListCalls(ctx, "alice", CallFilter{Outcome: OutcomePending}, nil, 50)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if len(pending) != 1 || pending[0].ID != "c-pending" {
		t.Fatalf("pending matched %v", ids(pending))
	}
}

func TestListCallsCursorStaysValidAcrossFilteredPages(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	// Five matching calls interleaved with non-matching ones, two at one instant
	// to exercise the id tie-break.
	seedSearchCall(t, s, "m1", "alice", "+14155550101", "Lopez", "2026-11-24T10:05:00.000Z")
	seedSearchCall(t, s, "n1", "alice", "+14155550102", "Other", "2026-11-24T10:04:00.000Z")
	seedSearchCall(t, s, "m2", "alice", "+14155550103", "Lopez", "2026-11-24T10:03:00.000Z")
	seedSearchCall(t, s, "m3", "alice", "+14155550104", "Lopez", "2026-11-24T10:03:00.000Z")
	seedSearchCall(t, s, "n2", "alice", "+14155550105", "Other", "2026-11-24T10:02:00.000Z")
	seedSearchCall(t, s, "m4", "alice", "+14155550106", "Lopez", "2026-11-24T10:01:00.000Z")

	var seen []string
	var after *CallCursor
	for i := 0; i < 10; i++ {
		page, err := s.ListCalls(ctx, "alice", CallFilter{Query: "lopez"}, after, 2)
		if err != nil {
			t.Fatalf("page %d: %v", i, err)
		}
		for _, c := range page {
			seen = append(seen, c.ID)
		}
		if len(page) < 2 {
			break
		}
		last := page[len(page)-1]
		after = &CallCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	want := []string{"m1", "m3", "m2", "m4"}
	if len(seen) != len(want) {
		t.Fatalf("filtered pages = %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("filtered pages = %v, want %v", seen, want)
		}
	}
}

func TestListCallsRecipientNullAfterBriefRemoved(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	seedSearchCall(t, s, "c-a", "alice", "+14155550101", "Ana", "2026-11-24T10:00:00.000Z")

	// Retention purge is the only path that deletes a brief; it writes a marker
	// first. Mirror that so the delete is allowed.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO retention_purge_markers (scope, key, created_at) VALUES ('call', 'c-a', ?)`, testTime); err != nil {
		t.Fatalf("purge marker: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM call_briefs WHERE call_id = 'c-a'`); err != nil {
		t.Fatalf("delete brief: %v", err)
	}
	got, err := s.GetCall(ctx, "alice", "c-a")
	if err != nil {
		t.Fatalf("GetCall: %v", err)
	}
	if got.Recipient != "" {
		t.Fatalf("recipient after purge = %q, want empty", got.Recipient)
	}
}

func TestGetCallAnsweredAtIsEarliestAnsweredEvent(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	seedSearchCall(t, s, "c-a", "alice", "+14155550101", "", "2026-11-24T10:00:00.000Z")
	if _, err := s.db.ExecContext(ctx, `UPDATE calls SET status = 'ended', ended_at = '2026-11-24T10:01:30.000Z' WHERE id = 'c-a'`); err != nil {
		t.Fatalf("end call: %v", err)
	}
	// Earliest answered wins; a later answered event must not move it.
	for seq, ts := range map[int]string{1: "2026-11-24T10:00:40.000Z", 2: "2026-11-24T10:00:50.000Z"} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO call_events
			(call_id, owner_user_id, seq, kind, occurred_at, recorded_at, payload_json)
			VALUES ('c-a', 'alice', ?, 'answered', ?, ?, '{}')`, seq, ts, ts); err != nil {
			t.Fatalf("seed answered %d: %v", seq, err)
		}
	}
	got, err := s.GetCall(ctx, "alice", "c-a")
	if err != nil {
		t.Fatalf("GetCall: %v", err)
	}
	if got.AnsweredAt != "2026-11-24T10:00:40.000Z" {
		t.Fatalf("AnsweredAt = %q, want earliest answered", got.AnsweredAt)
	}
}

func TestGetCallUnansweredHasNoAnsweredAt(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()
	seedSearchCall(t, s, "c-a", "alice", "+14155550101", "", "2026-11-24T10:00:00.000Z")
	got, err := s.GetCall(ctx, "alice", "c-a")
	if err != nil {
		t.Fatalf("GetCall: %v", err)
	}
	if got.AnsweredAt != "" {
		t.Fatalf("AnsweredAt = %q, want empty for an unanswered call", got.AnsweredAt)
	}
}
