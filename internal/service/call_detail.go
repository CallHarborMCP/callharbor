package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Audit vocabulary for the call detail reads.
const (
	auditCallBriefRead  = "call.brief_read"
	auditCallEventsRead = "call.events_read"
)

// Bounds on the sanitized event detail. A value over a bound is dropped, never
// truncated, so a client never sees a partial value presented as whole.
const (
	maxDetailStringRunes = 128
	maxDetailFlagRunes   = 64
	maxDetailFlags       = 20
	// eventCursorKind tags event cursors so a transcript cursor is rejected here.
	eventCursorKind = "events"
)

// causedByProviderSpeech is the fixed cause shown for a barge-in that the
// provider's speech start triggered, with no local caller turn. The stored
// cause for that case is a provider event id, which is never exposed.
const causedByProviderSpeech = "provider_speech_start"

// callerTurnCausePrefix starts a local caller-turn cause, as the transcript
// recorder writes it: "caller_turn:" followed by a positive decimal number.
const callerTurnCausePrefix = "caller_turn:"

// CallDetailStore is the read and audit repository of the call brief and the
// call event timeline. It is kept apart from Store so the call paths do not
// change when these reads are added.
type CallDetailStore interface {
	GetCallBrief(ctx context.Context, ownerUserID, callID string) (storage.CallBrief, error)
	ListCallEvents(ctx context.Context, ownerUserID, callID string, afterSeq, limit int) ([]storage.CallEventRow, error)
	InsertAudit(ctx context.Context, e storage.AuditEvent) error
}

// WithCallDetails attaches the brief and event read path. Until it is set,
// those reads return unavailable without touching the store.
func (s *Service) WithCallDetails(ds CallDetailStore) *Service {
	s.details = ds
	return s
}

// CallBriefResult is the brief read. Available is false for a call whose brief
// was purged; the call itself still exists. Version, SHA256 and Brief are null
// when no brief is available.
type CallBriefResult struct {
	CallID    string     `json:"call_id"`
	Available bool       `json:"available"`
	Version   *int       `json:"version"`
	SHA256    *string    `json:"sha256"`
	Brief     *BriefView `json:"brief"`
}

// BriefView is the stored brief as the API exposes it. Every field is present:
// an absent text field is "" and an absent list is []. Nothing is truncated.
type BriefView struct {
	Recipient       string   `json:"recipient"`
	Language        string   `json:"language"`
	Objective       string   `json:"objective"`
	Context         string   `json:"context"`
	Instructions    string   `json:"instructions"`
	Constraints     []string `json:"constraints"`
	Fallbacks       []string `json:"fallbacks"`
	SuccessCriteria []string `json:"success_criteria"`
}

// GetCallBrief returns the brief of a call the actor owns. A foreign or missing
// call is not_found with the same message. A call whose brief was purged is a
// success with available false. Every read writes a call.brief_read audit event,
// and a failed audit write fails the request.
func (s *Service) GetCallBrief(ctx context.Context, actor Actor, callID string) (CallBriefResult, error) {
	return s.callBrief(ctx, ownerScope(actor), callID)
}

// callBrief serves the brief for the scope's owner. Owner and administrator
// reads share it; the scope decides the storage owner and the audit fields.
func (s *Service) callBrief(ctx context.Context, scope contentScope, callID string) (CallBriefResult, error) {
	actor := scope.actor
	if err := actor.Require(ScopeRead); err != nil {
		return CallBriefResult{}, err
	}
	if s.details == nil {
		return CallBriefResult{}, AsErrorWith(CodeUnavailable, "call details are not available")
	}
	if callID == "" || len(callID) > MaxIDLength {
		return CallBriefResult{}, invalidInput("call_id must be 1 to %d characters", MaxIDLength)
	}
	if _, err := s.store.GetCall(ctx, scope.ownerUserID, callID); errors.Is(err, storage.ErrCallNotFound) {
		if err := s.auditCallDetail(ctx, scope, callID, auditCallBriefRead, auditOutcomeDenied, `{"reason":"not_found"}`); err != nil {
			return CallBriefResult{}, err
		}
		return CallBriefResult{}, newError(CodeNotFound, "call not found")
	} else if err != nil {
		return CallBriefResult{}, internal(fmt.Errorf("get call: %w", err))
	}
	res := CallBriefResult{CallID: callID}
	b, err := s.details.GetCallBrief(ctx, scope.ownerUserID, callID)
	switch {
	case errors.Is(err, storage.ErrCallNotFound):
		// The call exists and its brief row does not: the brief was purged.
	case err != nil:
		return CallBriefResult{}, internal(fmt.Errorf("get call brief: %w", err))
	default:
		view, err := decodeBriefView(b.ContentJSON)
		if err != nil {
			return CallBriefResult{}, err
		}
		version, sum := b.Version, b.SHA256
		res.Available, res.Version, res.SHA256, res.Brief = true, &version, &sum, &view
	}
	detail := `{"available":false}`
	if res.Available {
		detail = `{"available":true}`
	}
	if err := s.auditCallDetail(ctx, scope, callID, auditCallBriefRead, auditOutcomeSuccess, detail); err != nil {
		return CallBriefResult{}, err
	}
	return res, nil
}

// decodeBriefView maps the stored canonical brief JSON to the API view. A stored
// brief that does not decode is an internal fault, never a partial answer.
func decodeBriefView(content string) (BriefView, error) {
	var b Brief
	if err := json.Unmarshal([]byte(content), &b); err != nil {
		return BriefView{}, internal(fmt.Errorf("decode call brief: %w", err))
	}
	return BriefView{
		Recipient:       b.Recipient,
		Language:        b.Language,
		Objective:       b.Objective,
		Context:         b.Context,
		Instructions:    b.Instructions,
		Constraints:     nonNilStrings(b.Constraints),
		Fallbacks:       nonNilStrings(b.Fallbacks),
		SuccessCriteria: nonNilStrings(b.SuccessCriteria),
	}, nil
}

// GetCallEventsInput names one call and an optional page cursor.
type GetCallEventsInput struct {
	CallID string
	Cursor string
}

// CallEventsPage is one page of a call's event timeline in seq order.
// NextCursor is empty on the last page.
type CallEventsPage struct {
	CallID     string          `json:"call_id"`
	Events     []CallEventView `json:"events"`
	NextCursor string          `json:"next_cursor"`
}

// CallEventView is one timeline event. It never carries provider_event_id or
// the raw payload. Detail is the sanitized allowlist of the payload.
type CallEventView struct {
	Seq           int             `json:"seq"`
	Kind          string          `json:"kind"`
	State         *string         `json:"state"`
	ReasonCode    *string         `json:"reason_code"`
	Provider      *string         `json:"provider"`
	CorrelationID *string         `json:"correlation_id"`
	OccurredAt    string          `json:"occurred_at"`
	Detail        CallEventDetail `json:"detail"`
}

// CallEventDetail is the allowlist of payload values an event exposes. Every
// field is a non-content scalar. Absent values are omitted. For
// assessment.reported only Invalid is ever set.
type CallEventDetail struct {
	Code         *string  `json:"code,omitempty"`
	Reason       *string  `json:"reason,omitempty"`
	Status       *string  `json:"status,omitempty"`
	Audible      *bool    `json:"audible,omitempty"`
	PlayedMS     *int64   `json:"played_ms,omitempty"`
	SentMS       *int64   `json:"sent_ms,omitempty"`
	CausedBy     *string  `json:"caused_by,omitempty"`
	TurnSeq      *int     `json:"turn_seq,omitempty"`
	QualityFlags []string `json:"quality_flags,omitempty"`
	Invalid      *bool    `json:"invalid,omitempty"`
}

// eventCursorPayload is the decoded form of an event cursor. S is the seq of the
// last event on the previous page. K tags the cursor kind.
type eventCursorPayload struct {
	V int    `json:"v"`
	S int    `json:"s"`
	K string `json:"k"`
}

// GetCallEvents returns one page of a call's event timeline owned by the actor.
// A foreign or missing call is not_found with the same message. Every read,
// served or refused, writes a call.events_read audit event.
func (s *Service) GetCallEvents(ctx context.Context, actor Actor, in GetCallEventsInput) (CallEventsPage, error) {
	return s.callEvents(ctx, ownerScope(actor), in)
}

// callEvents serves one page of the scope owner's event timeline.
func (s *Service) callEvents(ctx context.Context, scope contentScope, in GetCallEventsInput) (CallEventsPage, error) {
	if err := scope.actor.Require(ScopeRead); err != nil {
		return CallEventsPage{}, err
	}
	if s.details == nil {
		return CallEventsPage{}, AsErrorWith(CodeUnavailable, "call details are not available")
	}
	if in.CallID == "" || len(in.CallID) > MaxIDLength {
		return CallEventsPage{}, invalidInput("call_id must be 1 to %d characters", MaxIDLength)
	}
	afterSeq, err := decodeEventCursor(in.Cursor)
	if err != nil {
		return CallEventsPage{}, err
	}
	if _, err := s.store.GetCall(ctx, scope.ownerUserID, in.CallID); errors.Is(err, storage.ErrCallNotFound) {
		if err := s.auditCallDetail(ctx, scope, in.CallID, auditCallEventsRead, auditOutcomeDenied, `{"reason":"not_found"}`); err != nil {
			return CallEventsPage{}, err
		}
		return CallEventsPage{}, newError(CodeNotFound, "call not found")
	} else if err != nil {
		return CallEventsPage{}, internal(fmt.Errorf("get call: %w", err))
	}
	// Fetch one extra event to learn whether another page exists.
	rows, err := s.details.ListCallEvents(ctx, scope.ownerUserID, in.CallID, afterSeq, MaxLimit+1)
	if err != nil {
		return CallEventsPage{}, internal(fmt.Errorf("list call events: %w", err))
	}
	page := CallEventsPage{CallID: in.CallID, Events: []CallEventView{}}
	hasMore := len(rows) > MaxLimit
	if hasMore {
		rows = rows[:MaxLimit]
	}
	for _, r := range rows {
		v, err := toCallEventView(r)
		if err != nil {
			return CallEventsPage{}, err
		}
		page.Events = append(page.Events, v)
	}
	if hasMore {
		page.NextCursor = encodeEventCursor(rows[len(rows)-1].Seq)
	}
	if err := s.auditCallDetail(ctx, scope, in.CallID, auditCallEventsRead, auditOutcomeSuccess, fmt.Sprintf(`{"events":%d}`, len(page.Events))); err != nil {
		return CallEventsPage{}, err
	}
	return page, nil
}

func toCallEventView(r storage.CallEventRow) (CallEventView, error) {
	occurred, err := formatTimestamp(r.OccurredAt)
	if err != nil {
		return CallEventView{}, internal(err)
	}
	return CallEventView{
		Seq:           r.Seq,
		Kind:          r.Kind,
		State:         optionalString(r.State),
		ReasonCode:    optionalString(r.ReasonCode),
		Provider:      optionalString(r.Provider),
		CorrelationID: optionalString(r.CorrelationID),
		OccurredAt:    occurred,
		Detail:        sanitizeEventDetail(r.Kind, r.PayloadJSON),
	}, nil
}

// sanitizeEventDetail builds the detail from the stored payload through an
// explicit allowlist. Unknown keys, objects and oversized values are dropped.
// assessment.reported exposes only whether the report was invalid; the canonical
// valid payload is never copied.
func sanitizeEventDetail(kind, payload string) CallEventDetail {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &raw); err != nil {
		raw = map[string]json.RawMessage{}
	}
	if kind == storage.AssessmentReportedKind {
		invalid := false
		if v := decodeAs[bool](raw["invalid"]); v != nil {
			invalid = *v
		}
		return CallEventDetail{Invalid: &invalid}
	}
	return CallEventDetail{
		Code:         providerToken(raw["code"]),
		Reason:       providerToken(raw["reason"]),
		Status:       providerToken(raw["status"]),
		Audible:      decodeAs[bool](raw["audible"]),
		PlayedMS:     decodeAs[int64](raw["played_ms"]),
		SentMS:       decodeAs[int64](raw["sent_ms"]),
		CausedBy:     causeOf(raw["caused_by"]),
		TurnSeq:      decodeAs[int](raw["turn_seq"]),
		QualityFlags: boundedFlags(raw["quality_flags"]),
	}
}

// decodeAs decodes one JSON value of type T, or returns nil when it is absent
// or of another type.
func decodeAs[T any](raw json.RawMessage) *T {
	if len(raw) == 0 {
		return nil
	}
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return &v
}

// providerToken returns a provider string when it is a safe token: 1 to
// maxDetailStringRunes of [A-Za-z0-9_.-]. Anything else, including free text
// with spaces or quotes, is dropped rather than sanitised. The rule matches the
// providerCode bound in internal/realtime/realtimews.
func providerToken(raw json.RawMessage) *string {
	s := decodeAs[string](raw)
	if s == nil || *s == "" || utf8.RuneCountInString(*s) > maxDetailStringRunes {
		return nil
	}
	for i := 0; i < len(*s); i++ {
		c := (*s)[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '.', c == '-':
		default:
			return nil
		}
	}
	return s
}

// causeOf keeps only a local caller-turn cause, "caller_turn:N" with N a
// positive decimal number. The recorder also stores a provider event id here
// when no caller turn exists. Any other value becomes the fixed
// causedByProviderSpeech, so no provider id is ever returned.
func causeOf(raw json.RawMessage) *string {
	s := decodeAs[string](raw)
	if s == nil || *s == "" {
		return nil
	}
	if n, ok := strings.CutPrefix(*s, callerTurnCausePrefix); ok && isPositiveDecimal(n) {
		return s
	}
	fixed := causedByProviderSpeech
	return &fixed
}

// isPositiveDecimal reports whether s is one or more digits with no leading zero
// and a value above zero.
func isPositiveDecimal(s string) bool {
	if s == "" || s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// boundedFlags returns the string flags that fit the bounds, or nil when none
// do. Each flag is at most maxDetailFlagRunes and at most maxDetailFlags are kept.
func boundedFlags(raw json.RawMessage) []string {
	list := decodeAs[[]string](raw)
	if list == nil {
		return nil
	}
	var out []string
	for _, f := range *list {
		if f == "" || utf8.RuneCountInString(f) > maxDetailFlagRunes {
			continue
		}
		out = append(out, f)
		if len(out) == maxDetailFlags {
			break
		}
	}
	return out
}

// auditCallDetail records one call detail read. A failed write returns internal
// so the read never passes unrecorded.
func (s *Service) auditCallDetail(ctx context.Context, scope contentScope, callID, action, outcome, detail string) error {
	role, target := scope.auditFields()
	err := s.details.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt:   s.now().UTC().Format(storageTimeLayout),
		ActorUserID:  scope.actor.UserID,
		ActorRole:    role,
		TargetUserID: target,
		Action:       action,
		ResourceType: auditResourceCall,
		ResourceID:   callID,
		Outcome:      outcome,
		DetailJSON:   detail,
	})
	if err != nil {
		return internal(fmt.Errorf("audit %s: %w", action, err))
	}
	return nil
}

// encodeEventCursor returns the opaque token for the position after seq.
func encodeEventCursor(seq int) string {
	raw, _ := json.Marshal(eventCursorPayload{V: cursorV1, S: seq, K: eventCursorKind})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeEventCursor returns the seq to read after. An empty token is the first
// page and returns 0. A malformed or foreign token, including a transcript
// cursor, is invalid input.
func decodeEventCursor(token string) (int, error) {
	if token == "" {
		return 0, nil
	}
	var p eventCursorPayload
	if err := decodeOpaque(token, &p); err != nil {
		return 0, err
	}
	if p.V != cursorV1 || p.K != eventCursorKind || p.S < 1 {
		return 0, invalidInput("cursor is malformed")
	}
	return p.S, nil
}
