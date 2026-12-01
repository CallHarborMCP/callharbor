package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// RetentionPreference is one owner's stored retention choice, before the
// installation maximum is applied.
type RetentionPreference struct {
	RecordingRetentionDays  int
	TranscriptRetentionDays int
}

// GetRetentionPreference returns the owner's stored retention values.
func (s *Store) GetRetentionPreference(ctx context.Context, userID string) (RetentionPreference, error) {
	var p RetentionPreference
	err := s.db.QueryRowContext(ctx, `SELECT recording_retention_days, transcript_retention_days
		FROM users WHERE id = ?`, userID).Scan(&p.RecordingRetentionDays, &p.TranscriptRetentionDays)
	if errors.Is(err, sql.ErrNoRows) {
		return RetentionPreference{}, ErrNotFound
	}
	if err != nil {
		return RetentionPreference{}, fmt.Errorf("get retention preference: %w", err)
	}
	return p, nil
}

// SetRetentionPreference writes both retention values for one owner, recomputes
// expires_at on that owner's finalized recordings from created_at and the
// effective recording window, and writes the audit event. It is one transaction.
// Recording opt-in and its acknowledgement are never touched.
//
// effectiveRecordingDays is the value already clamped to the installation
// maximum, so expires_at always follows what the owner actually gets.
func (s *Store) SetRetentionPreference(ctx context.Context, userID string, p RetentionPreference, effectiveRecordingDays int, now string, audit AuditEvent) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin retention preference: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE users SET recording_retention_days = ?,
		transcript_retention_days = ?, updated_at = ? WHERE id = ?`,
		p.RecordingRetentionDays, p.TranscriptRetentionDays, now, userID)
	if err != nil {
		return fmt.Errorf("set retention preference: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE recordings
		SET expires_at = strftime('%Y-%m-%dT%H:%M:%fZ', created_at, '+' || ? || ' days')
		WHERE owner_user_id = ? AND status IN ('complete', 'partial', 'failed')`,
		effectiveRecordingDays, userID); err != nil {
		return fmt.Errorf("recompute recording expiry: %w", err)
	}
	if err := insertAudit(ctx, tx, audit); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit retention preference: %w", err)
	}
	return nil
}

// RecordingStatusCounts returns the number of recording rows per status. Every
// status in the schema is present, with zero where none exist.
func (s *Store) RecordingStatusCounts(ctx context.Context) (map[string]int, error) {
	out := map[string]int{
		RecordingStatusRecording: 0,
		RecordingStatusComplete:  0,
		RecordingStatusPartial:   0,
		RecordingStatusFailed:    0,
		RecordingStatusDeleted:   0,
	}
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM recordings GROUP BY status`)
	if err != nil {
		return nil, fmt.Errorf("count recordings by status: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, fmt.Errorf("scan recording count: %w", err)
		}
		out[status] = n
	}
	return out, rows.Err()
}
