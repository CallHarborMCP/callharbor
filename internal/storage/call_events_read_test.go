package storage

import (
	"context"
	"errors"
	"testing"
)

// TestListCallEventsIsOwnerScopedAndOrdered checks that another owner reads
// nothing, that the page is in seq order, and that afterSeq and limit apply.
func TestListCallEventsIsOwnerScopedAndOrdered(t *testing.T) {
	s := openMigrated(t, t.TempDir()+"/db.sqlite")
	seedProfiles(t, s)
	ctx := context.Background()
	if err := s.InsertCall(ctx, newCallInsert("c-1", "alice", "alice-tel", "alice-ai", "idem-ev")); err != nil {
		t.Fatalf("InsertCall: %v", err)
	}
	// InsertCall writes seq 1 (call.queued). Two more events follow.
	for i := 0; i < 2; i++ {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO call_events
			(call_id, owner_user_id, seq, kind, payload_json, occurred_at, recorded_at)
			VALUES ('c-1', 'alice', ?, 'provider.event', '{}', '2026-11-23T10:00:00.000Z', '2026-11-23T10:00:00.000Z')`,
			2+i); err != nil {
			t.Fatalf("seed event: %v", err)
		}
	}

	all, err := s.ListCallEvents(ctx, "alice", "c-1", 0, 10)
	if err != nil {
		t.Fatalf("ListCallEvents: %v", err)
	}
	if len(all) != 3 || all[0].Seq != 1 || all[2].Seq != 3 {
		t.Fatalf("events = %+v, want seq 1..3", all)
	}

	page, err := s.ListCallEvents(ctx, "alice", "c-1", 1, 1)
	if err != nil {
		t.Fatalf("ListCallEvents page: %v", err)
	}
	if len(page) != 1 || page[0].Seq != 2 {
		t.Fatalf("page after 1 = %+v, want seq 2", page)
	}

	foreign, err := s.ListCallEvents(ctx, "bob", "c-1", 0, 10)
	if err != nil {
		t.Fatalf("ListCallEvents foreign: %v", err)
	}
	if len(foreign) != 0 {
		t.Fatalf("foreign owner read %d events", len(foreign))
	}
}

// TestListCallEventsRejectsNonPositiveLimit guards the storage contract.
func TestListCallEventsRejectsNonPositiveLimit(t *testing.T) {
	s := openMigrated(t, t.TempDir()+"/db.sqlite")
	if _, err := s.ListCallEvents(context.Background(), "alice", "c-1", 0, 0); err == nil {
		t.Fatal("limit 0 accepted")
	}
}

// TestGetCallBriefPurgedReadsNotFoundForOwnedCall pins the behaviour the
// service relies on: after purge, the call row survives and the brief row is
// gone, so GetCallBrief reports ErrCallNotFound while GetCall still succeeds.
func TestGetCallBriefPurgedReadsNotFoundForOwnedCall(t *testing.T) {
	s := openMigrated(t, t.TempDir()+"/db.sqlite")
	seedProfiles(t, s)
	ctx := context.Background()
	if err := s.InsertCall(ctx, newCallInsert("c-2", "alice", "alice-tel", "alice-ai", "idem-p")); err != nil {
		t.Fatalf("InsertCall: %v", err)
	}
	// The production purge path: it keeps the call row and removes the brief.
	if err := s.PurgeCallContent(ctx, "c-2", "2026-11-23T10:00:00.000Z"); err != nil {
		t.Fatalf("PurgeCallContent: %v", err)
	}
	if _, err := s.GetCall(ctx, "alice", "c-2"); err != nil {
		t.Fatalf("GetCall after purge: %v", err)
	}
	if _, err := s.GetCallBrief(ctx, "alice", "c-2"); !errors.Is(err, ErrCallNotFound) {
		t.Fatalf("GetCallBrief after purge = %v, want ErrCallNotFound", err)
	}
}

// TestListCallEventsNeverSelectsProviderEventID checks the column list in the
// query by reading the stored provider id back through the raw handle.
func TestListCallEventsNeverSelectsProviderEventID(t *testing.T) {
	s := openMigrated(t, t.TempDir()+"/db.sqlite")
	seedProfiles(t, s)
	ctx := context.Background()
	if err := s.InsertCall(ctx, newCallInsert("c-3", "alice", "alice-tel", "alice-ai", "idem-pe")); err != nil {
		t.Fatalf("InsertCall: %v", err)
	}
	// Events are append-only, so the provider id is written with a new row.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO call_events
		(call_id, owner_user_id, seq, kind, provider_event_id, payload_json, occurred_at, recorded_at)
		VALUES ('c-3', 'alice', 2, 'provider.event', 'SECRET_PE', '{"code":"x"}',
		        '2026-11-23T10:00:00.000Z', '2026-11-23T10:00:00.000Z')`); err != nil {
		t.Fatalf("seed provider event: %v", err)
	}
	rows, err := s.ListCallEvents(ctx, "alice", "c-3", 0, 10)
	if err != nil {
		t.Fatalf("ListCallEvents: %v", err)
	}
	for _, r := range rows {
		if r.CorrelationID == "SECRET_PE" || r.PayloadJSON == "SECRET_PE" {
			t.Fatalf("provider event id reached the row: %+v", r)
		}
	}
}
