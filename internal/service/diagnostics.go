package service

import (
	"context"
	"fmt"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// auditDiagnosticsRead is the action for a refused diagnostics read. Successful
// reads are not audited.
const auditDiagnosticsRead = "diagnostics.read"

// DiagnosticsStore reads the installation aggregates and writes the audit row
// for a refused read. The storage store satisfies it.
type DiagnosticsStore interface {
	DiagnosticsSnapshot(ctx context.Context, since, until time.Time) (storage.DiagnosticsSnapshot, error)
	InsertAudit(ctx context.Context, e storage.AuditEvent) error
}

// WithDiagnostics attaches the diagnostics store. Without it the diagnostics
// read answers unavailable.
func (s *Service) WithDiagnostics(store DiagnosticsStore) *Service {
	s.diagnostics = store
	return s
}

// DiagnosticsSnapshot returns the installation aggregates for the 24 hours ending
// now. Only an administrator may read it. A refusal writes a denied
// diagnostics.read row. A successful read writes nothing.
func (s *Service) DiagnosticsSnapshot(ctx context.Context, actor Actor) (storage.DiagnosticsSnapshot, error) {
	if s.diagnostics == nil {
		return storage.DiagnosticsSnapshot{}, AsErrorWith(CodeUnavailable, "diagnostics are not available")
	}
	if !actor.Admin {
		s.auditDiagnosticsDenied(ctx, actor)
		return storage.DiagnosticsSnapshot{}, newError(CodeForbidden, "administrator role required")
	}
	now := s.now().UTC()
	snap, err := s.diagnostics.DiagnosticsSnapshot(ctx, now.Add(-24*time.Hour), now)
	if err != nil {
		return storage.DiagnosticsSnapshot{}, internal(fmt.Errorf("diagnostics snapshot: %w", err))
	}
	return snap, nil
}

// auditDiagnosticsDenied records a refused diagnostics read. The target is
// empty: the read names no user.
func (s *Service) auditDiagnosticsDenied(ctx context.Context, actor Actor) {
	if s.diagnostics == nil {
		return
	}
	_ = s.diagnostics.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt:   s.now().UTC().Format(storageTimeLayout),
		ActorUserID:  actor.UserID,
		ActorRole:    roleOf(actor),
		Action:       auditDiagnosticsRead,
		ResourceType: "diagnostics",
		Outcome:      auditOutcomeDenied,
		DetailJSON:   "{}",
	})
}
