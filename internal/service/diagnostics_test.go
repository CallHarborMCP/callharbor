package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// fakeDiagnostics records the window it was asked for and returns a fixed
// snapshot. Audit rows go to the rows slice.
type fakeDiagnostics struct {
	since, until time.Time
	err          error
	rows         []storage.AuditEvent
}

func (f *fakeDiagnostics) DiagnosticsSnapshot(_ context.Context, since, until time.Time) (storage.DiagnosticsSnapshot, error) {
	f.since, f.until = since, until
	if f.err != nil {
		return storage.DiagnosticsSnapshot{}, f.err
	}
	return storage.DiagnosticsSnapshot{CallsByStatus: map[string]int{"queued": 1}}, nil
}

func (f *fakeDiagnostics) InsertAudit(_ context.Context, e storage.AuditEvent) error {
	f.rows = append(f.rows, e)
	return nil
}

// TestDiagnosticsSnapshotUsesTheLast24Hours: the window ends at the service
// clock and starts 24 hours earlier.
func TestDiagnosticsSnapshotUsesTheLast24Hours(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	store := &fakeDiagnostics{}
	svc := New(nil).WithClock(func() time.Time { return now }).WithDiagnostics(store)

	if _, err := svc.DiagnosticsSnapshot(context.Background(), Actor{UserID: "root", Admin: true}); err != nil {
		t.Fatalf("admin read: %v", err)
	}
	if !store.until.Equal(now) || !store.since.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("window = [%v, %v], want the 24 hours ending %v", store.since, store.until, now)
	}
	if len(store.rows) != 0 {
		t.Fatalf("a successful read wrote %d audit rows, want none", len(store.rows))
	}
}

// TestDiagnosticsSnapshotRefusesNonAdminWithDeniedRow: a non-admin is refused
// before any read, and the refusal is audited with no target.
func TestDiagnosticsSnapshotRefusesNonAdminWithDeniedRow(t *testing.T) {
	store := &fakeDiagnostics{}
	svc := New(nil).WithClock(func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }).WithDiagnostics(store)

	_, err := svc.DiagnosticsSnapshot(context.Background(), Actor{UserID: "alice"})
	if AsError(err).Code != CodeForbidden {
		t.Fatalf("non-admin err = %v, want forbidden", err)
	}
	if !store.until.IsZero() {
		t.Fatalf("a refused read still ran the snapshot")
	}
	if len(store.rows) != 1 {
		t.Fatalf("audit rows = %d, want 1 denied row", len(store.rows))
	}
	row := store.rows[0]
	if row.Action != auditDiagnosticsRead || row.Outcome != auditOutcomeDenied || row.TargetUserID != "" || row.ActorRole != "user" {
		t.Fatalf("denied row = %+v", row)
	}
}

// TestDiagnosticsSnapshotUnavailableWithoutStore: an unconfigured service
// refuses as unavailable, never reads.
func TestDiagnosticsSnapshotUnavailableWithoutStore(t *testing.T) {
	svc := New(nil)
	_, err := svc.DiagnosticsSnapshot(context.Background(), Actor{UserID: "root", Admin: true})
	if AsError(err).Code != CodeUnavailable {
		t.Fatalf("err = %v, want unavailable", err)
	}
}

// TestDiagnosticsSnapshotStoreFailureIsInternal: a storage failure maps to
// internal and carries no partial snapshot.
func TestDiagnosticsSnapshotStoreFailureIsInternal(t *testing.T) {
	store := &fakeDiagnostics{err: errors.New("disk")}
	svc := New(nil).WithDiagnostics(store)
	_, err := svc.DiagnosticsSnapshot(context.Background(), Actor{UserID: "root", Admin: true})
	if AsError(err).Code != CodeInternal {
		t.Fatalf("err = %v, want internal", err)
	}
}
