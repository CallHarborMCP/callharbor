package storage

import (
	"context"
	"database/sql"
)

// SessionRevocation counts what RevokeUserSessions ended for one user: the
// web sessions that were live and the OAuth grant families that were live.
type SessionRevocation struct {
	Sessions    int
	OAuthGrants int
}

// RevokeUserSessions ends every live web session and every live OAuth grant
// family of userID in one immediate transaction. auditFor receives the counts
// and returns the audit event, so the event reports exactly what was revoked
// and is written in the same transaction. An unknown user is ErrNotFound and
// nothing changes.
func (s *Store) RevokeUserSessions(ctx context.Context, userID, now string, auditFor func(SessionRevocation) AuditEvent) (SessionRevocation, error) {
	var out SessionRevocation
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := scanUser(tx.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", userID)); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM sessions WHERE user_id = ? AND revoked_at IS NULL", userID).Scan(&out.Sessions); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM oauth_grants WHERE user_id = ? AND revoked_at IS NULL", userID).Scan(&out.OAuthGrants); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL", now, userID); err != nil {
			return err
		}
		if err := revokeUserOAuthGrants(ctx, tx, userID, now); err != nil {
			return err
		}
		return insertAudit(ctx, tx, auditFor(out))
	})
	if err != nil {
		return SessionRevocation{}, err
	}
	return out, nil
}

// CountActiveSessionsByUser counts, per user, the sessions that would still
// authenticate at now: not revoked, not past the absolute expiry, and last seen
// at or after idleCutoff. The cutoff is now minus the idle TTL, computed by the
// caller. Timestamps share the fixed-width storage layout, so string comparison
// is time order.
func (s *Store) CountActiveSessionsByUser(ctx context.Context, now, idleCutoff string) (map[string]int, error) {
	return s.countByUser(ctx, `SELECT user_id, COUNT(*) FROM sessions
		WHERE revoked_at IS NULL AND expires_at > ? AND last_seen_at >= ? GROUP BY user_id`, now, idleCutoff)
}

// CountLiveOAuthGrantsByUser counts, per user, the OAuth grant families that
// are not revoked. Revoking a family revokes its tokens, so a live family is a
// live connection.
func (s *Store) CountLiveOAuthGrantsByUser(ctx context.Context) (map[string]int, error) {
	return s.countByUser(ctx, `SELECT user_id, COUNT(*) FROM oauth_grants WHERE revoked_at IS NULL GROUP BY user_id`)
}

func (s *Store) countByUser(ctx context.Context, query string, args ...any) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}
