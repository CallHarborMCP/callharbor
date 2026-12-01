package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/CallHarborMCP/callharbor/internal/outcome"
)

// ErrCallNotFound reports a missing call or one owned by another user.
var ErrCallNotFound = errors.New("storage: call not found")

// Call is the owner-scoped read model for one call. Idempotency keys and
// provider control identifiers are deliberately omitted.
type Call struct {
	ID                 string
	OwnerUserID        string
	TelephonyProfileID string
	AIProfileID        string
	ToNumber           string
	Status             string
	Outcome            string
	OutcomeReasonCode  string
	RecordRequested    bool
	RecordEffective    bool
	MaxDurationSeconds int
	CreatedAt          string
	UpdatedAt          string
	EndedAt            string
	// HasTranscript reports whether at least one final transcript turn exists.
	// Partial-only transcripts do not count.
	HasTranscript bool
	// RecordingStatus is the stored recording status, or "" when none exists.
	RecordingStatus string
	// RecordingBytes is the stored audio byte count of the recording row, 0 when
	// none exists or no audio was written.
	RecordingBytes int64
	// Estimate is the pre-dial cost, as recorded at make_call. Its status is
	// estimated or unavailable; a zero value means none was recorded.
	Estimate CostFigure
	// Provider is the cost the provider reported through call.cost. Its status
	// is success or error; amount is set only for a known success.
	Provider CostFigure
	// OutcomeReasonCodes, OutcomeEvidence, OutcomeSource and OutcomeAssessedAt
	// are set together with Outcome, or all empty while it is unset.
	OutcomeReasonCodes []string
	OutcomeEvidence    []outcome.Evidence
	OutcomeSource      string
	OutcomeAssessedAt  string
	// Recipient is the brief's recipient, or "" when there is no brief (after a
	// retention content purge) or the brief has none.
	Recipient string
	// AnsweredAt is the earliest answered event's time, or "" when the call was
	// never answered.
	AnsweredAt string
}

// CallFilter narrows ListCalls. Each empty field matches everything.
//   - Status matches calls.status exactly.
//   - Outcome matches calls.outcome exactly; OutcomePending matches calls with no
//     outcome recorded yet.
//   - Query is a case-insensitive literal substring match against the call's
//     to_number and brief recipient. It matches the query as given and, for
//     to_number, also with spaces, dashes and parentheses removed from the query,
//     so "+1 415 555" finds "+1415555...". The caller trims it.
type CallFilter struct {
	Status  string
	Outcome string
	Query   string
}

// OutcomePending is the CallFilter.Outcome value that selects calls whose task
// outcome is not yet recorded.
const OutcomePending = "pending"

// phoneQueryStrip removes the separators users type into phone numbers.
var phoneQueryStrip = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "")

// CostFigure is one stored cost figure. Amount is nil when none is known.
type CostFigure struct {
	Status       string
	AmountMicros *int64
	Currency     string
}

// CallCursor is the keyset position after the last call of a page. Calls are
// ordered by (CreatedAt DESC, ID DESC).
type CallCursor struct {
	CreatedAt string
	ID        string
}

const callReadColumns = `c.id, c.owner_user_id, c.telephony_profile_id, c.ai_profile_id, c.to_number,
	c.status, c.outcome, c.outcome_reason_code, c.record_requested, c.record_effective,
	c.max_duration_seconds, c.created_at, c.updated_at, c.ended_at,
	EXISTS (SELECT 1 FROM transcript_turns t WHERE t.call_id = c.id AND t.owner_user_id = c.owner_user_id AND t.finality = 'final'),
	(SELECT r.status FROM recordings r WHERE r.call_id = c.id AND r.owner_user_id = c.owner_user_id),
	(SELECT r.byte_count FROM recordings r WHERE r.call_id = c.id AND r.owner_user_id = c.owner_user_id),
	c.cost_status, c.cost_amount_micros, c.cost_currency,
	c.provider_cost_status, c.provider_cost_amount_micros, c.provider_cost_currency,
	c.outcome_reason_codes, c.outcome_evidence, c.outcome_source, c.outcome_assessed_at,
	(SELECT NULLIF(json_extract(b.content_json, '$.recipient'), '') FROM call_briefs b WHERE b.call_id = c.id AND b.owner_user_id = c.owner_user_id),
	(SELECT MIN(e.occurred_at) FROM call_events e WHERE e.call_id = c.id AND e.owner_user_id = c.owner_user_id AND e.kind = 'answered')`

// ListCalls returns up to limit of the owner's calls, newest first, that match
// filter. The caller must have validated the filter values. When after is
// non-nil, only calls strictly after that keyset position are returned.
func (s *Store) ListCalls(ctx context.Context, ownerUserID string, filter CallFilter, after *CallCursor, limit int) ([]Call, error) {
	if limit < 1 {
		return nil, fmt.Errorf("storage: list calls: limit must be positive")
	}
	query := `SELECT ` + callReadColumns + ` FROM calls c WHERE c.owner_user_id = ?`
	args := []any{ownerUserID}
	if filter.Status != "" {
		query += ` AND c.status = ?`
		args = append(args, filter.Status)
	}
	switch filter.Outcome {
	case "":
	case OutcomePending:
		query += ` AND c.outcome IS NULL`
	default:
		query += ` AND c.outcome = ?`
		args = append(args, filter.Outcome)
	}
	if filter.Query != "" {
		// instr over lower() is a literal, case-insensitive substring test, so
		// % and _ in the query are ordinary characters, unlike LIKE. A query
		// that is only separators strips to "", which would match everything,
		// so the stripped form is used only when it is non-empty.
		digits := phoneQueryStrip.Replace(filter.Query)
		if digits != "" && digits != filter.Query {
			query += ` AND (instr(lower(c.to_number), lower(?)) > 0
				OR instr(lower(COALESCE((SELECT json_extract(b.content_json, '$.recipient') FROM call_briefs b
				WHERE b.call_id = c.id AND b.owner_user_id = c.owner_user_id), '')), lower(?)) > 0
				OR instr(lower(c.to_number), lower(?)) > 0)`
			args = append(args, filter.Query, filter.Query, digits)
		} else {
			query += ` AND (instr(lower(c.to_number), lower(?)) > 0
				OR instr(lower(COALESCE((SELECT json_extract(b.content_json, '$.recipient') FROM call_briefs b
				WHERE b.call_id = c.id AND b.owner_user_id = c.owner_user_id), '')), lower(?)) > 0)`
			args = append(args, filter.Query, filter.Query)
		}
	}
	if after != nil {
		query += ` AND (c.created_at < ? OR (c.created_at = ? AND c.id < ?))`
		args = append(args, after.CreatedAt, after.CreatedAt, after.ID)
	}
	query += ` ORDER BY c.created_at DESC, c.id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list calls: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Call{}
	for rows.Next() {
		c, err := scanCall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list calls: %w", err)
	}
	return out, nil
}

// GetCall returns a call only when it belongs to ownerUserID.
func (s *Store) GetCall(ctx context.Context, ownerUserID, id string) (Call, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+callReadColumns+` FROM calls c
		WHERE c.id = ? AND c.owner_user_id = ?`, id, ownerUserID)
	c, err := scanCall(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Call{}, ErrCallNotFound
	}
	return c, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanCall(r rowScanner) (Call, error) {
	var (
		c                                       Call
		outcomeCol, reason, endedAt, recStatus  sql.NullString
		recBytes                                sql.NullInt64
		recordRequested, recordEffective        int
		hasTranscript                           int
		estStatus, estCur, provStatus, provCur  sql.NullString
		estAmt, provAmt                         sql.NullInt64
		reasonCodes, evidence, source, assessed sql.NullString
		recipient, answeredAt                   sql.NullString
	)
	err := r.Scan(&c.ID, &c.OwnerUserID, &c.TelephonyProfileID, &c.AIProfileID, &c.ToNumber,
		&c.Status, &outcomeCol, &reason, &recordRequested, &recordEffective,
		&c.MaxDurationSeconds, &c.CreatedAt, &c.UpdatedAt, &endedAt,
		&hasTranscript, &recStatus, &recBytes,
		&estStatus, &estAmt, &estCur, &provStatus, &provAmt, &provCur,
		&reasonCodes, &evidence, &source, &assessed, &recipient, &answeredAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Call{}, err
		}
		return Call{}, fmt.Errorf("storage: scan call: %w", err)
	}
	if err := decodeOutcomeFields(&c, reasonCodes, evidence, source, assessed); err != nil {
		return Call{}, err
	}
	c.Outcome = outcomeCol.String
	c.OutcomeReasonCode = reason.String
	c.EndedAt = endedAt.String
	c.Recipient = recipient.String
	c.AnsweredAt = answeredAt.String
	c.RecordingStatus = recStatus.String
	c.RecordingBytes = recBytes.Int64
	c.RecordRequested = recordRequested == 1
	c.RecordEffective = recordEffective == 1
	c.HasTranscript = hasTranscript == 1
	c.Estimate = costFigure(estStatus, estAmt, estCur)
	c.Provider = costFigure(provStatus, provAmt, provCur)
	return c, nil
}

// costFigure builds a stored cost figure from its nullable columns.
func costFigure(status sql.NullString, amount sql.NullInt64, currency sql.NullString) CostFigure {
	f := CostFigure{Status: status.String, Currency: currency.String}
	if amount.Valid {
		v := amount.Int64
		f.AmountMicros = &v
	}
	return f
}
