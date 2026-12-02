package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Administrator content access. An administrator reads another user's call
// content only by naming the owner (for a user list) or the call, with a stated
// reason. Nothing is browsed implicitly. The access is recorded as
// admin.content_access before the read, and the read writes its own per-resource
// row with the administrator as the actor and the owner as the target.

// auditContentAccess is the audit action of an administrator content read.
const auditContentAccess = "admin.content_access"

// Reason bounds. The reason is free text an administrator writes for the audit
// trail, so it is bounded and must not carry control characters.
const (
	minReasonRunes = 3
	maxReasonRunes = 200
)

// Resource names written to the access row detail. They are fixed codes.
const (
	contentResourceCalls          = "calls"
	contentResourceCall           = "call"
	contentResourceBrief          = "brief"
	contentResourceEvents         = "events"
	contentResourceTranscript     = "transcript"
	contentResourceRecording      = "recording"
	contentResourceRecordingAudio = "recording_audio"
)

// Target kinds of an administrator content read.
const (
	contentKindCall = "call"
	contentKindUser = "user"
)

// AdminContentStore resolves the owner of a call or user for an administrator
// read, and writes the access rows. The storage store satisfies it. The owner
// lookups are the only reads here that are not owner-scoped.
type AdminContentStore interface {
	CallOwner(ctx context.Context, callID string) (string, error)
	GetUserByID(ctx context.Context, id string) (storage.User, error)
	InsertAudit(ctx context.Context, e storage.AuditEvent) error
}

// WithAdminContent attaches the owner lookup and the audit writer for the
// administrator content reads. Until it is set, those reads return unavailable
// without touching the store.
func (s *Service) WithAdminContent(store AdminContentStore) *Service {
	s.adminContent = store
	return s
}

// AdminListUserCalls pages the calls of one user for an administrator. The user
// must exist. The access is recorded before the page is read.
func (s *Service) AdminListUserCalls(ctx context.Context, actor Actor, userID, reason string, in ListCallsInput) (CallsResult, error) {
	owner, trimmed, err := s.requireAdminContent(ctx, actor, reason, contentResourceCalls, contentKindUser, userID)
	if err != nil {
		return CallsResult{}, err
	}
	scope := adminScope(actor, owner, trimmed)
	if err := s.recordAdminAccess(ctx, scope, contentKindUser, owner, contentResourceCalls); err != nil {
		return CallsResult{}, err
	}
	return s.listCalls(ctx, scope, in)
}

// AdminGetCall returns one call for an administrator. The call's owner is
// resolved first, and the access is recorded before the call is read.
func (s *Service) AdminGetCall(ctx context.Context, actor Actor, callID, reason string) (CallView, error) {
	scope, err := s.adminCallScope(ctx, actor, callID, reason, contentResourceCall)
	if err != nil {
		return CallView{}, err
	}
	return s.call(ctx, scope, callID)
}

// AdminGetCallBrief returns a call's brief for an administrator.
func (s *Service) AdminGetCallBrief(ctx context.Context, actor Actor, callID, reason string) (CallBriefResult, error) {
	scope, err := s.adminCallScope(ctx, actor, callID, reason, contentResourceBrief)
	if err != nil {
		return CallBriefResult{}, err
	}
	return s.callBrief(ctx, scope, callID)
}

// AdminGetCallEvents returns one page of a call's event timeline for an
// administrator.
func (s *Service) AdminGetCallEvents(ctx context.Context, actor Actor, callID, reason string, in GetCallEventsInput) (CallEventsPage, error) {
	scope, err := s.adminCallScope(ctx, actor, callID, reason, contentResourceEvents)
	if err != nil {
		return CallEventsPage{}, err
	}
	in.CallID = callID
	return s.callEvents(ctx, scope, in)
}

// AdminGetTranscript returns one page of a call's transcript for an
// administrator.
func (s *Service) AdminGetTranscript(ctx context.Context, actor Actor, callID, reason string, in GetTranscriptInput) (TranscriptPage, error) {
	scope, err := s.adminCallScope(ctx, actor, callID, reason, contentResourceTranscript)
	if err != nil {
		return TranscriptPage{}, err
	}
	in.CallID = callID
	return s.transcript(ctx, scope, in)
}

// AdminGetRecording returns a call's recording metadata for an administrator.
func (s *Service) AdminGetRecording(ctx context.Context, actor Actor, callID, reason string) (RecordingView, error) {
	scope, err := s.adminCallScope(ctx, actor, callID, reason, contentResourceRecording)
	if err != nil {
		return RecordingView{}, err
	}
	return s.recording(ctx, scope, callID)
}

// AdminOpenRecordingAudio opens a call's recording audio for an administrator.
// The range and status rules are the owner's. The caller closes the audio.
func (s *Service) AdminOpenRecordingAudio(ctx context.Context, actor Actor, callID, reason, rangeHeader string) (RecordingAudio, error) {
	scope, err := s.adminCallScope(ctx, actor, callID, reason, contentResourceRecordingAudio)
	if err != nil {
		return RecordingAudio{}, err
	}
	return s.openRecordingAudio(ctx, scope, callID, rangeHeader)
}

// adminCallScope is the shared preamble of the per-call admin reads. It checks
// the role and reason, resolves the call's owner, and records the access.
func (s *Service) adminCallScope(ctx context.Context, actor Actor, callID, reason, resource string) (contentScope, error) {
	if callID == "" || len(callID) > MaxIDLength {
		// The id is validated before anything is recorded, so a malformed id is
		// refused with nothing written.
		return contentScope{}, invalidInput("call_id must be 1 to %d characters", MaxIDLength)
	}
	owner, trimmed, err := s.requireAdminContent(ctx, actor, reason, resource, contentKindCall, callID)
	if err != nil {
		return contentScope{}, err
	}
	scope := adminScope(actor, owner, trimmed)
	if err := s.recordAdminAccess(ctx, scope, contentKindCall, callID, resource); err != nil {
		return contentScope{}, err
	}
	return scope, nil
}

// requireAdminContent runs the checks every administrator content read makes
// before it reads anything: the scope, the role, the reason, and the target. It
// returns the owner the read is about and the trimmed reason.
//
// Order matters. The scope and role come first, so a non-administrator learns
// nothing about the reason rules. A bad reason is refused before the owner is
// resolved, so an invalid read touches no data and writes no row.
//
// A refusal for an unknown target or a non-administrator is audited as denied.
// Its target_user_id stays NULL: the owner is not known on those paths, and an
// unknown id must never reach the foreign key. The id is kept in resource_id.
func (s *Service) requireAdminContent(ctx context.Context, actor Actor, reason, resource, kind, targetID string) (owner, trimmed string, err error) {
	if err := actor.Require(ScopeRead); err != nil {
		return "", "", err
	}
	if s.adminContent == nil {
		return "", "", AsErrorWith(CodeUnavailable, "administrator content access is not available")
	}
	if !actor.Admin {
		s.auditAdminContentDenied(ctx, actor, kind, targetID, resource, "not_admin")
		return "", "", newError(CodeForbidden, "administrator role required")
	}
	trimmed, err = validateAdminReason(reason)
	if err != nil {
		// A malformed reason writes no row: nothing was accessed and the request
		// is not an access attempt. The refusal is returned to the caller alone.
		return "", "", err
	}
	owner, err = s.resolveContentOwner(ctx, kind, targetID)
	if errors.Is(err, storage.ErrCallNotFound) || errors.Is(err, storage.ErrNotFound) {
		s.auditAdminContentDenied(ctx, actor, kind, targetID, resource, "not_found")
		if kind == contentKindCall {
			return "", "", newError(CodeNotFound, "call not found")
		}
		return "", "", newError(CodeNotFound, "user not found")
	}
	if err != nil {
		return "", "", internal(fmt.Errorf("resolve %s owner: %w", kind, err))
	}
	return owner, trimmed, nil
}

// resolveContentOwner returns the user a read is about. For a call it is the
// call's owner. For a user it is the user, which must exist.
func (s *Service) resolveContentOwner(ctx context.Context, kind, targetID string) (string, error) {
	if kind == contentKindCall {
		return s.adminContent.CallOwner(ctx, targetID)
	}
	u, err := s.adminContent.GetUserByID(ctx, targetID)
	if err != nil {
		return "", err
	}
	return u.ID, nil
}

// recordAdminAccess writes the admin.content_access success row. It runs before
// the read, so a read the audit cannot record never returns data. A failed write
// is internal.
func (s *Service) recordAdminAccess(ctx context.Context, scope contentScope, kind, resourceID, resource string) error {
	detail, err := json.Marshal(map[string]string{"resource": resource, "reason": scope.adminReason})
	if err != nil {
		return internal(fmt.Errorf("encode content access detail: %w", err))
	}
	if err := s.adminContent.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt:   s.now().UTC().Format(storageTimeLayout),
		ActorUserID:  scope.actor.UserID,
		ActorRole:    auditRoleAdmin,
		TargetUserID: scope.ownerUserID,
		Action:       auditContentAccess,
		ResourceType: kind,
		ResourceID:   resourceID,
		Outcome:      auditOutcomeSuccess,
		DetailJSON:   string(detail),
	}); err != nil {
		return internal(fmt.Errorf("audit %s: %w", auditContentAccess, err))
	}
	return nil
}

// auditAdminContentDenied records a refused administrator content read. The
// target is always NULL: no refusal path has a verified owner. The call or user
// id is kept in resource_id.
func (s *Service) auditAdminContentDenied(ctx context.Context, actor Actor, kind, targetID, resource, reason string) {
	if s.adminContent == nil {
		return
	}
	detail, _ := json.Marshal(map[string]string{"resource": resource, "reason": reason})
	_ = s.adminContent.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt:   s.now().UTC().Format(storageTimeLayout),
		ActorUserID:  actor.UserID,
		ActorRole:    roleOf(actor),
		Action:       auditContentAccess,
		ResourceType: kind,
		ResourceID:   targetID,
		Outcome:      auditOutcomeDenied,
		DetailJSON:   string(detail),
	})
}

// validateAdminReason checks the stated reason: trimmed, 3 to 200 characters,
// and no control characters. It returns the trimmed value, which is the one
// that is audited.
func validateAdminReason(reason string) (string, error) {
	r := strings.TrimSpace(reason)
	n := utf8.RuneCountInString(r)
	if n < minReasonRunes || n > maxReasonRunes {
		return "", invalidInput("reason must be %d to %d characters", minReasonRunes, maxReasonRunes)
	}
	for _, c := range r {
		if unicode.IsControl(c) {
			return "", invalidInput("reason must not contain control characters")
		}
	}
	return r, nil
}
