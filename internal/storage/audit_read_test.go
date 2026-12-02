package storage

import (
	"context"
	"path/filepath"
	"testing"
)

// seedAuditUsers inserts an admin, alice and bob, and nine audit events with
// known, fixed ids. The rows are seeded with SQL so the ids and timestamps are
// known in advance. Each row has an actor or a system null, an optional target,
// an action, an outcome and a detail value.
func seedAuditUsers(t *testing.T, s *Store) {
	t.Helper()
	execSeed(t, s,
		`INSERT INTO users (id, username, role, password_hash, active, created_at, updated_at) VALUES
			('admin', 'admin', 'admin', 'hash', 1, '`+testTime+`', '`+testTime+`'),
			('alice', 'alice', 'user', 'hash', 1, '`+testTime+`', '`+testTime+`'),
			('bob', 'bob', 'user', 'hash', 1, '`+testTime+`', '`+testTime+`')`,
		// id 1: admin updates alice, success, 10:00
		`INSERT INTO audit_events (id, occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
			(1, '2026-11-23T10:00:00.000Z', 'admin', 'admin', 'alice', 'user.update', 'user', 'alice', 'success', '{"active":false}')`,
		// id 2: admin updates bob, success, 10:05
		`INSERT INTO audit_events (id, occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
			(2, '2026-11-23T10:05:00.000Z', 'admin', 'admin', 'bob', 'user.update', 'user', 'bob', 'success', '{}')`,
		// id 3: alice denied on a user read, 10:10, no target
		`INSERT INTO audit_events (id, occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
			(3, '2026-11-23T10:10:00.000Z', 'alice', 'user', NULL, 'user.update', 'user', 'bob', 'denied', '{}')`,
		// id 4: admin content access on alice, success, 10:15
		`INSERT INTO audit_events (id, occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
			(4, '2026-11-23T10:15:00.000Z', 'admin', 'admin', 'alice', 'admin.content_access', 'call', 'c-1', 'success', '{"resource":"calls","reason":"ticket"}')`,
		// id 5: a row whose detail is not an object (stored as text), 10:20
		`INSERT INTO audit_events (id, occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
			(5, '2026-11-23T10:20:00.000Z', 'admin', 'admin', NULL, 'diagnostics.read', 'diagnostics', NULL, 'success', '[]')`,
		// id 6: admin content access on bob, success, 10:25
		`INSERT INTO audit_events (id, occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
			(6, '2026-11-23T10:25:00.000Z', 'admin', 'admin', 'bob', 'admin.content_access', 'call', 'c-2', 'success', '{}')`,
		// id 7: alice denied, outcome denied, 11:00
		`INSERT INTO audit_events (id, occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
			(7, '2026-11-23T11:00:00.000Z', 'alice', 'user', NULL, 'audit.read', 'audit_events', NULL, 'denied', '{}')`,
		// id 8: failed write, 11:05
		`INSERT INTO audit_events (id, occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
			(8, '2026-11-23T11:05:00.000Z', 'admin', 'admin', 'alice', 'user.update', 'user', 'alice', 'failed', '{}')`,
		// id 9: a system row with no actor, 11:10
		`INSERT INTO audit_events (id, occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json) VALUES
			(9, '2026-11-23T11:10:00.000Z', NULL, 'system', NULL, 'retention.sweep', 'retention', NULL, 'success', '{}')`,
	)
}

// auditIDs returns the ids of one page in the order the query returns them.
func auditIDs(rows []AuditRow) []int64 {
	out := make([]int64, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

func sameIDs(got []int64, want ...int64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestListAuditEventsNewestFirstWithUsernamesJoined(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "audit.db"))
	seedAuditUsers(t, s)

	rows, err := s.ListAuditEvents(ctx, AuditFilter{}, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{9, 8, 7, 6, 5, 4, 3, 2, 1}; !sameIDs(auditIDs(rows), want...) {
		t.Fatalf("ids = %v, want newest first %v", auditIDs(rows), want)
	}
	// The usernames come from the join; a system row with no actor leaves them empty.
	byID := map[int64]AuditRow{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if byID[1].ActorUsername != "admin" || byID[1].TargetUsername != "alice" {
		t.Fatalf("row 1 usernames = actor %q target %q", byID[1].ActorUsername, byID[1].TargetUsername)
	}
	if byID[9].ActorUsername != "" || byID[9].TargetUsername != "" || byID[9].ActorRole != "system" {
		t.Fatalf("system row 9 = %+v", byID[9])
	}
	if byID[1].DetailJSON != `{"active":false}` {
		t.Fatalf("detail = %q", byID[1].DetailJSON)
	}
}

func TestListAuditEventsFiltersNarrowEachField(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "audit.db"))
	seedAuditUsers(t, s)

	cases := []struct {
		name string
		f    AuditFilter
		want []int64
	}{
		{"actor", AuditFilter{ActorUserID: "alice"}, []int64{7, 3}},
		{"target", AuditFilter{TargetUserID: "bob"}, []int64{6, 2}},
		{"action", AuditFilter{Action: "admin.content_access"}, []int64{6, 4}},
		{"outcome denied", AuditFilter{Outcome: "denied"}, []int64{7, 3}},
		{"outcome failed", AuditFilter{Outcome: "failed"}, []int64{8}},
		{"since is inclusive", AuditFilter{Since: "2026-11-23T10:15:00.000Z"}, []int64{9, 8, 7, 6, 5, 4}},
		{"until is inclusive", AuditFilter{Until: "2026-11-23T10:05:00.000Z"}, []int64{2, 1}},
		{"since and until bound a window", AuditFilter{Since: "2026-11-23T10:10:00.000Z", Until: "2026-11-23T10:20:00.000Z"}, []int64{5, 4, 3}},
		{"combined filters are ANDed", AuditFilter{ActorUserID: "admin", Action: "user.update"}, []int64{8, 2, 1}},
		{"no match is empty", AuditFilter{Action: "no.such.action"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rows, err := s.ListAuditEvents(ctx, c.f, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			if !sameIDs(auditIDs(rows), c.want...) {
				t.Fatalf("ids = %v, want %v", auditIDs(rows), c.want)
			}
		})
	}
}

func TestListAuditEventsKeysetPagingCoversEveryRowOnce(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "audit.db"))
	seedAuditUsers(t, s)

	// Page through in size 4 using the caller's limit+1 convention. The
	// position is the id of the last row returned, so the next page starts
	// strictly below it, and no row is repeated or skipped.
	var all []int64
	var after int64
	pages := 0
	for {
		rows, err := s.ListAuditEvents(ctx, AuditFilter{}, after, 4+1)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		if len(rows) > 4 {
			rows = rows[:4]
			after = rows[len(rows)-1].ID
			all = append(all, auditIDs(rows)...)
			continue
		}
		all = append(all, auditIDs(rows)...)
		break
	}
	if pages != 3 {
		t.Fatalf("pages = %d, want 3 for nine rows at size 4", pages)
	}
	if want := []int64{9, 8, 7, 6, 5, 4, 3, 2, 1}; !sameIDs(all, want...) {
		t.Fatalf("paged ids = %v, want %v", all, want)
	}
}

func TestListAuditEventsKeysetPagingRespectsFilters(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "audit.db"))
	seedAuditUsers(t, s)

	// user.update matches ids 8, 3, 2 and 1 (newest first). The filter must
	// apply on every page, so no row outside it can appear between pages.
	f := AuditFilter{Action: "user.update"}
	first, err := s.ListAuditEvents(ctx, f, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIDs(auditIDs(first), 8, 3) {
		t.Fatalf("first page = %v, want [8 3]", auditIDs(first))
	}
	rest, err := s.ListAuditEvents(ctx, f, 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIDs(auditIDs(rest), 2, 1) {
		t.Fatalf("rest after 3 = %v, want [2 1]", auditIDs(rest))
	}
}

func TestListAuditEventsReturnsEmptyForAfterIDBeyondOldest(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "audit.db"))
	seedAuditUsers(t, s)

	rows, err := s.ListAuditEvents(ctx, AuditFilter{}, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows after the oldest id = %v, want none", auditIDs(rows))
	}
}
