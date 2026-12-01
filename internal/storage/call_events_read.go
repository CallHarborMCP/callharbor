package storage

import (
	"context"
	"database/sql"
	"fmt"
)

// CallEventRow is one stored call event as the read path needs it. PayloadJSON
// is the raw stored payload. It never leaves the service layer unsanitized.
type CallEventRow struct {
	Seq           int
	Kind          string
	State         string
	ReasonCode    string
	Provider      string
	CorrelationID string
	PayloadJSON   string
	OccurredAt    string
}

// ListCallEvents returns up to limit of the owner's events for one call with
// seq greater than afterSeq, in seq order. Another owner's call yields no rows;
// callers check call ownership first. provider_event_id is deliberately not
// selected: it is never exposed.
func (s *Store) ListCallEvents(ctx context.Context, ownerUserID, callID string, afterSeq, limit int) ([]CallEventRow, error) {
	if limit < 1 {
		return nil, fmt.Errorf("storage: list call events: limit must be positive")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT seq, kind, state, reason_code, provider,
		correlation_id, payload_json, occurred_at
		FROM call_events
		WHERE owner_user_id = ? AND call_id = ? AND seq > ?
		ORDER BY seq LIMIT ?`, ownerUserID, callID, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list call events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []CallEventRow{}
	for rows.Next() {
		var (
			e                                             CallEventRow
			state, reason, provider, correlation, payload sql.NullString
		)
		if err := rows.Scan(&e.Seq, &e.Kind, &state, &reason, &provider, &correlation, &payload, &e.OccurredAt); err != nil {
			return nil, fmt.Errorf("storage: scan call event: %w", err)
		}
		e.State, e.ReasonCode, e.Provider = state.String, reason.String, provider.String
		e.CorrelationID, e.PayloadJSON = correlation.String, payload.String
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list call events: %w", err)
	}
	return out, nil
}
