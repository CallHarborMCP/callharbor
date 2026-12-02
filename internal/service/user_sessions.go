package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Audit vocabulary for administrator session revocation.
const (
	auditUserSessionsRevoked = "user.sessions_revoked"
	auditResourceUser        = "user"
)

// UserSessionStore is the repository the administrator session revocation needs.
type UserSessionStore interface {
	RevokeUserSessions(ctx context.Context, userID, now string, auditFor func(storage.SessionRevocation) storage.AuditEvent) (storage.SessionRevocation, error)
	GetUserByID(ctx context.Context, id string) (storage.User, error)
	InsertAudit(ctx context.Context, e storage.AuditEvent) error
}

// WithUserSessions attaches the session revocation store. The app sets it at
// startup; without it the revoke route refuses with internal.
func (s *Service) WithUserSessions(store UserSessionStore) *Service {
	s.userSessions = store
	return s
}

// SessionsRevokedResult is the response of RevokeUserSessions.
type SessionsRevokedResult struct {
	SessionsRevoked    int `json:"sessions_revoked"`
	OAuthGrantsRevoked int `json:"oauth_grants_revoked"`
}

// RevokeUserSessions ends every live web session and live OAuth grant family
// of targetUserID in one transaction with its audit event. Administrator only.
// The audit row records counts, never session or token values. The caller's
// own id is refused: that user signs out instead.
func (s *Service) RevokeUserSessions(ctx context.Context, actor Actor, targetUserID string) (SessionsRevokedResult, error) {
	if err := actor.Require(ScopeRead); err != nil {
		return SessionsRevokedResult{}, err
	}
	if s.userSessions == nil {
		return SessionsRevokedResult{}, internal(errors.New("user session store not configured"))
	}
	if !actor.Admin {
		s.auditUserSessions(ctx, actor, targetUserID, "denied", "{}")
		return SessionsRevokedResult{}, newError(CodeForbidden, "administrator role required")
	}
	if targetUserID == actor.UserID {
		return SessionsRevokedResult{}, invalidInput("use sign out to end your own session")
	}
	n, err := s.userSessions.RevokeUserSessions(ctx, targetUserID, s.now().UTC().Format(storageTimeLayout),
		func(c storage.SessionRevocation) storage.AuditEvent {
			detail := fmt.Sprintf(`{"sessions":%d,"oauth_grants":%d}`, c.Sessions, c.OAuthGrants)
			return s.userSessionAudit(actor, targetUserID, "success", detail)
		})
	if errors.Is(err, storage.ErrNotFound) {
		return SessionsRevokedResult{}, newError(CodeNotFound, "user not found")
	}
	if err != nil {
		return SessionsRevokedResult{}, internal(fmt.Errorf("revoke user sessions: %w", err))
	}
	return SessionsRevokedResult{SessionsRevoked: n.Sessions, OAuthGrantsRevoked: n.OAuthGrants}, nil
}

// userSessionAudit builds the audit event for a session revocation or refusal.
func (s *Service) userSessionAudit(actor Actor, targetUserID, outcome, detail string) storage.AuditEvent {
	return storage.AuditEvent{
		OccurredAt:   s.now().UTC().Format(storageTimeLayout),
		ActorUserID:  actor.UserID,
		ActorRole:    roleOf(actor),
		TargetUserID: targetUserID,
		Action:       auditUserSessionsRevoked,
		ResourceType: auditResourceUser,
		ResourceID:   targetUserID,
		Outcome:      outcome,
		DetailJSON:   detail,
	}
}

// auditUserSessions records a refused revocation. The target user is set only
// when that user exists, because audit_events.target_user_id references users;
// an unknown id is kept in resource_id and the target stays empty. A failed
// audit write does not change the refusal the caller gets.
func (s *Service) auditUserSessions(ctx context.Context, actor Actor, targetUserID, outcome, detail string) {
	if s.userSessions == nil {
		return
	}
	e := s.userSessionAudit(actor, targetUserID, outcome, detail)
	if _, err := s.userSessions.GetUserByID(ctx, targetUserID); err != nil {
		e.TargetUserID = ""
	}
	_ = s.userSessions.InsertAudit(ctx, e)
}
