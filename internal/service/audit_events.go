package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// auditReadAction is the action a refused audit-log read is recorded under.
// Successful administrator reads of the audit log are not audited, so reading
// the log does not grow it.
const auditReadAction = "audit.read"

// Limits on audit-list filters. An action name is a fixed vocabulary string.
const (
	maxAuditActionLength = 128
	// maxAuditDetailBytes bounds the detail value. Stored detail is small JSON
	// written by fixed code paths, so anything larger is treated as unreadable.
	maxAuditDetailBytes = 4096
)

// AuditStore is the repository the audit read needs.
type AuditStore interface {
	ListAuditEvents(ctx context.Context, f storage.AuditFilter, afterID int64, limit int) ([]storage.AuditRow, error)
	InsertAudit(ctx context.Context, e storage.AuditEvent) error
}

// WithAuditEvents attaches the audit log read store. Without it the audit route
// refuses with internal.
func (s *Service) WithAuditEvents(store AuditStore) *Service {
	s.audit = store
	return s
}

// ListAuditEventsInput is the administrator's audit query. Zero values mean the
// filter is not set. Since and Until are RFC 3339 instants; the transport
// parses them into this form before the call.
type ListAuditEventsInput struct {
	ActorUserID  string
	TargetUserID string
	Action       string
	Outcome      string
	Since        string
	Until        string
	Cursor       string
	Limit        int
}

// AuditEventView is one audit event as the API exposes it. Detail is the stored
// JSON parsed to an object; a value that does not parse as an object is {}.
type AuditEventView struct {
	ID             int64          `json:"id"`
	OccurredAt     string         `json:"occurred_at"`
	ActorUserID    string         `json:"actor_user_id"`
	ActorUsername  string         `json:"actor_username"`
	ActorRole      string         `json:"actor_role"`
	TargetUserID   string         `json:"target_user_id"`
	TargetUsername string         `json:"target_username"`
	Action         string         `json:"action"`
	ResourceType   string         `json:"resource_type"`
	ResourceID     string         `json:"resource_id"`
	Outcome        string         `json:"outcome"`
	Detail         map[string]any `json:"detail"`
}

// AuditEventsResult is one page of the audit log, newest first.
type AuditEventsResult struct {
	Items      []AuditEventView `json:"items"`
	NextCursor *string          `json:"next_cursor"`
}

// auditCursorPayload is the decoded opaque cursor. V is the version and I the
// id of the last item on the previous page.
type auditCursorPayload struct {
	V int   `json:"v"`
	I int64 `json:"i"`
}

// ListAuditEvents returns one page of the audit log to an administrator. A
// non-administrator is refused and that refusal is audited as audit.read. A
// successful read is not audited.
func (s *Service) ListAuditEvents(ctx context.Context, actor Actor, in ListAuditEventsInput) (AuditEventsResult, error) {
	if err := actor.Require(ScopeRead); err != nil {
		return AuditEventsResult{}, err
	}
	if s.audit == nil {
		return AuditEventsResult{}, internal(errors.New("audit store not configured"))
	}
	if !actor.Admin {
		s.auditRead(ctx, actor, "denied")
		return AuditEventsResult{}, newError(CodeForbidden, "administrator role required")
	}
	limit, err := NormalizeLimit(in.Limit)
	if err != nil {
		return AuditEventsResult{}, err
	}
	f, err := auditFilter(in)
	if err != nil {
		return AuditEventsResult{}, err
	}
	afterID, err := decodeAuditCursor(in.Cursor)
	if err != nil {
		return AuditEventsResult{}, err
	}
	rows, err := s.audit.ListAuditEvents(ctx, f, afterID, limit+1)
	if err != nil {
		return AuditEventsResult{}, internal(fmt.Errorf("list audit events: %w", err))
	}
	out := AuditEventsResult{Items: make([]AuditEventView, 0, len(rows))}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	for _, r := range rows {
		out.Items = append(out.Items, auditEventView(r))
	}
	if hasMore {
		next := encodeAuditCursor(rows[len(rows)-1].ID)
		out.NextCursor = &next
	}
	return out, nil
}

// auditFilter validates the query and converts it to the storage form.
func auditFilter(in ListAuditEventsInput) (storage.AuditFilter, error) {
	if len(in.Action) > maxAuditActionLength {
		return storage.AuditFilter{}, invalidInput("action must be at most %d characters", maxAuditActionLength)
	}
	switch in.Outcome {
	case "", "success", "denied", "failed":
	default:
		return storage.AuditFilter{}, invalidInput("outcome must be success, denied or failed")
	}
	f := storage.AuditFilter{
		ActorUserID:  in.ActorUserID,
		TargetUserID: in.TargetUserID,
		Action:       in.Action,
		Outcome:      in.Outcome,
	}
	if in.Since != "" {
		t, err := time.Parse(time.RFC3339, in.Since)
		if err != nil {
			return storage.AuditFilter{}, invalidInput("since must be an RFC 3339 time")
		}
		f.Since = t.UTC().Format(storageTimeLayout)
	}
	if in.Until != "" {
		t, err := time.Parse(time.RFC3339, in.Until)
		if err != nil {
			return storage.AuditFilter{}, invalidInput("until must be an RFC 3339 time")
		}
		f.Until = t.UTC().Format(storageTimeLayout)
	}
	if f.Since != "" && f.Until != "" && f.Since > f.Until {
		return storage.AuditFilter{}, invalidInput("since must not be after until")
	}
	return f, nil
}

// auditEventView converts a stored row. A detail that does not parse as one JSON
// object is shown as {}, so a bad row never breaks the page.
func auditEventView(r storage.AuditRow) AuditEventView {
	detail := map[string]any{}
	if len(r.DetailJSON) <= maxAuditDetailBytes {
		var m map[string]any
		if err := json.Unmarshal([]byte(r.DetailJSON), &m); err == nil && m != nil {
			detail = m
		}
	}
	occurred := r.OccurredAt
	if t, err := time.Parse(storageTimeLayout, r.OccurredAt); err == nil {
		occurred = t.UTC().Format(time.RFC3339)
	}
	return AuditEventView{
		ID: r.ID, OccurredAt: occurred,
		ActorUserID: r.ActorUserID, ActorUsername: r.ActorUsername, ActorRole: r.ActorRole,
		TargetUserID: r.TargetUserID, TargetUsername: r.TargetUsername,
		Action: r.Action, ResourceType: r.ResourceType, ResourceID: r.ResourceID,
		Outcome: r.Outcome, Detail: detail,
	}
}

// auditRead records a refused audit read. A failed audit write does not change
// the refusal the caller gets.
func (s *Service) auditRead(ctx context.Context, actor Actor, outcome string) {
	if s.audit == nil {
		return
	}
	_ = s.audit.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt:   s.now().UTC().Format(storageTimeLayout),
		ActorUserID:  actor.UserID,
		ActorRole:    roleOf(actor),
		Action:       auditReadAction,
		ResourceType: "audit_events",
		Outcome:      outcome,
		DetailJSON:   "{}",
	})
}

// encodeAuditCursor returns the opaque base64url token for a keyset position.
func encodeAuditCursor(id int64) string {
	raw, _ := json.Marshal(auditCursorPayload{V: cursorV1, I: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeAuditCursor parses the opaque token. An empty token is the first page.
// A tampered, foreign or oversized token is invalid input.
func decodeAuditCursor(token string) (int64, error) {
	if token == "" {
		return 0, nil
	}
	var p auditCursorPayload
	if err := decodeOpaque(token, &p); err != nil {
		return 0, err
	}
	if p.V != cursorV1 || p.I < 1 {
		return 0, invalidInput("cursor is malformed")
	}
	return p.I, nil
}
