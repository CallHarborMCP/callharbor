package storage

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// DiagnosticsReasonLimit caps the failure reasons the diagnostics view lists.
const DiagnosticsReasonLimit = 10

// DiagnosticsUsers counts accounts. Active counts accounts that can sign in,
// and AdminsActive counts the administrators among them.
type DiagnosticsUsers struct {
	Total        int
	Active       int
	AdminsActive int
}

// DiagnosticsReason is one failure reason and how many failed calls in the
// window carried it.
type DiagnosticsReason struct {
	Reason string
	Count  int
}

// DiagnosticsRecentCalls covers calls created inside the diagnostics window.
// Failed counts calls whose technical status is failed. FailureReasons lists
// the reasons on those failed calls, most frequent first, at most
// DiagnosticsReasonLimit.
type DiagnosticsRecentCalls struct {
	Total          int
	Failed         int
	FailureReasons []DiagnosticsReason
}

// DiagnosticsConnectivity counts profiles by their last read-only validation
// result. Every key is present, with zero for a result no profile has.
type DiagnosticsConnectivity struct {
	Verified int
	Failed   int
	Unknown  int
}

// DiagnosticsSnapshot is the installation aggregate the admin diagnostics view
// reads. Every figure comes from one read-only transaction, so they describe
// the same database state.
type DiagnosticsSnapshot struct {
	Users             DiagnosticsUsers
	CallsByStatus     map[string]int
	CallsActive       int
	RecentCalls       DiagnosticsRecentCalls
	TelephonyProfiles DiagnosticsConnectivity
	AIProfiles        DiagnosticsConnectivity
}

// DiagnosticsSnapshot reads the installation aggregates. The window is
// [since, until] on calls.created_at. Only counts and reason codes are read, so
// no content, secret or path reaches the caller.
func (s *Store) DiagnosticsSnapshot(ctx context.Context, since, until time.Time) (DiagnosticsSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DiagnosticsSnapshot{}, fmt.Errorf("storage: diagnostics: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var out DiagnosticsSnapshot
	if out.Users, err = diagnosticsUsers(ctx, tx); err != nil {
		return DiagnosticsSnapshot{}, fmt.Errorf("storage: diagnostics users: %w", err)
	}
	if out.CallsByStatus, out.CallsActive, err = diagnosticsCallStatuses(ctx, tx); err != nil {
		return DiagnosticsSnapshot{}, fmt.Errorf("storage: diagnostics call status: %w", err)
	}
	lo, hi := since.UTC().Format(storageTime), until.UTC().Format(storageTime)
	if out.RecentCalls, err = diagnosticsRecentCalls(ctx, tx, lo, hi); err != nil {
		return DiagnosticsSnapshot{}, fmt.Errorf("storage: diagnostics recent calls: %w", err)
	}
	if out.TelephonyProfiles, err = diagnosticsConnectivity(ctx, tx,
		`SELECT connectivity_status, COUNT(*) FROM telephony_profiles GROUP BY connectivity_status`); err != nil {
		return DiagnosticsSnapshot{}, fmt.Errorf("storage: diagnostics telephony: %w", err)
	}
	if out.AIProfiles, err = diagnosticsConnectivity(ctx, tx,
		`SELECT connectivity_status, COUNT(*) FROM ai_profiles GROUP BY connectivity_status`); err != nil {
		return DiagnosticsSnapshot{}, fmt.Errorf("storage: diagnostics ai: %w", err)
	}
	return out, nil
}

func diagnosticsUsers(ctx context.Context, tx *sql.Tx) (DiagnosticsUsers, error) {
	var u DiagnosticsUsers
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*),
			COALESCE(SUM(active), 0),
			COALESCE(SUM(CASE WHEN role = 'admin' AND active = 1 THEN 1 ELSE 0 END), 0)
		FROM users`).Scan(&u.Total, &u.Active, &u.AdminsActive)
	return u, err
}

// diagnosticsCallStatuses counts calls by technical status over all time. The
// active figure is every call that has not reached a terminal status.
func diagnosticsCallStatuses(ctx context.Context, tx *sql.Tx) (map[string]int, int, error) {
	out := map[string]int{}
	for _, st := range []string{"queued", "initiating", "ringing", "active", "ending", "ended", "failed"} {
		out[st] = 0
	}
	rows, err := tx.QueryContext(ctx, `SELECT status, COUNT(*) FROM calls GROUP BY status`)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	active := 0
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, 0, err
		}
		out[st] = n
		if st != "ended" && st != "failed" {
			active += n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, active, nil
}

func diagnosticsRecentCalls(ctx context.Context, tx *sql.Tx, lo, hi string) (DiagnosticsRecentCalls, error) {
	var out DiagnosticsRecentCalls
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),
			COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0)
		FROM calls WHERE created_at >= ? AND created_at <= ?`, lo, hi).Scan(&out.Total, &out.Failed); err != nil {
		return DiagnosticsRecentCalls{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT outcome_reason_code, COUNT(*) AS n
		FROM calls
		WHERE status = 'failed' AND created_at >= ? AND created_at <= ?
			AND outcome_reason_code IS NOT NULL AND outcome_reason_code != ''
		GROUP BY outcome_reason_code
		ORDER BY n DESC, outcome_reason_code ASC
		LIMIT ?`, lo, hi, DiagnosticsReasonLimit)
	if err != nil {
		return DiagnosticsRecentCalls{}, err
	}
	defer func() { _ = rows.Close() }()
	out.FailureReasons = []DiagnosticsReason{}
	for rows.Next() {
		var r DiagnosticsReason
		if err := rows.Scan(&r.Reason, &r.Count); err != nil {
			return DiagnosticsRecentCalls{}, err
		}
		out.FailureReasons = append(out.FailureReasons, r)
	}
	if err := rows.Err(); err != nil {
		return DiagnosticsRecentCalls{}, err
	}
	return out, nil
}

// diagnosticsConnectivity runs one literal grouped count. The query is passed
// in whole, so no table name is ever built at runtime.
func diagnosticsConnectivity(ctx context.Context, tx *sql.Tx, query string) (DiagnosticsConnectivity, error) {
	var out DiagnosticsConnectivity
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return DiagnosticsConnectivity{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return DiagnosticsConnectivity{}, err
		}
		switch st {
		case ConnectivityVerified:
			out.Verified = n
		case ConnectivityFailed:
			out.Failed = n
		default:
			out.Unknown += n
		}
	}
	if err := rows.Err(); err != nil {
		return DiagnosticsConnectivity{}, err
	}
	return out, nil
}
