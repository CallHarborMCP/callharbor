package storage

import (
	"context"
	"strings"
)

// AuditRow is one audit event as the administrator read returns it. The actor
// and target usernames are joined in; a deleted or absent user leaves them "".
type AuditRow struct {
	ID             int64
	OccurredAt     string
	ActorUserID    string
	ActorUsername  string
	ActorRole      string
	TargetUserID   string
	TargetUsername string
	Action         string
	ResourceType   string
	ResourceID     string
	Outcome        string
	DetailJSON     string
}

// AuditFilter narrows ListAuditEvents. Each empty field matches everything.
// Since and Until are inclusive UTC instants in the storage layout.
type AuditFilter struct {
	ActorUserID  string
	TargetUserID string
	Action       string
	Outcome      string
	Since        string
	Until        string
}

// ListAuditEvents returns up to limit audit rows matching f, newest first by
// id. afterID, when positive, selects only rows with a smaller id, which is the
// keyset position of the previous page. The caller passes limit+1 to learn
// whether another page exists.
func (s *Store) ListAuditEvents(ctx context.Context, f AuditFilter, afterID int64, limit int) ([]AuditRow, error) {
	var (
		where []string
		args  []any
	)
	add := func(cond string, v any) {
		where = append(where, cond)
		args = append(args, v)
	}
	if f.ActorUserID != "" {
		add("e.actor_user_id = ?", f.ActorUserID)
	}
	if f.TargetUserID != "" {
		add("e.target_user_id = ?", f.TargetUserID)
	}
	if f.Action != "" {
		add("e.action = ?", f.Action)
	}
	if f.Outcome != "" {
		add("e.outcome = ?", f.Outcome)
	}
	if f.Since != "" {
		add("e.occurred_at >= ?", f.Since)
	}
	if f.Until != "" {
		add("e.occurred_at <= ?", f.Until)
	}
	if afterID > 0 {
		add("e.id < ?", afterID)
	}
	query := `SELECT e.id, e.occurred_at, COALESCE(e.actor_user_id, ''), COALESCE(a.username, ''),
		COALESCE(e.actor_role, ''), COALESCE(e.target_user_id, ''), COALESCE(t.username, ''),
		e.action, e.resource_type, COALESCE(e.resource_id, ''), e.outcome, e.detail_json
		FROM audit_events e
		LEFT JOIN users a ON a.id = e.actor_user_id
		LEFT JOIN users t ON t.id = e.target_user_id`
	if len(where) > 0 {
		// #nosec G202 -- every where fragment is a fixed SQL string with a ? placeholder; user values travel only in args.
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY e.id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AuditRow
	for rows.Next() {
		var r AuditRow
		if err := rows.Scan(&r.ID, &r.OccurredAt, &r.ActorUserID, &r.ActorUsername, &r.ActorRole,
			&r.TargetUserID, &r.TargetUsername, &r.Action, &r.ResourceType, &r.ResourceID,
			&r.Outcome, &r.DetailJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
