package storage

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// ExpiredRecording is a finalized recording the retention sweep must remove.
type ExpiredRecording struct {
	ID          string
	OwnerUserID string
	StoragePath string
}

// ListExpiredRecordings returns up to limit finalized recordings (complete,
// partial or failed) whose expires_at has passed or whose created_at is older
// than maxDays. The caller computes the admin maximum cutoff, so a recording
// is never kept longer than the installation allows, whatever its expires_at.
func (s *Store) ListExpiredRecordings(ctx context.Context, now string, maxDays, limit int) ([]ExpiredRecording, error) {
	cutoff, err := daysBefore(now, maxDays)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, owner_user_id, storage_path FROM recordings
		WHERE status IN ('complete', 'partial', 'failed')
		  AND (expires_at <= ? OR created_at <= ?)
		ORDER BY created_at, id LIMIT ?`, now, cutoff, limit)
	if err != nil {
		return nil, fmt.Errorf("list expired recordings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ExpiredRecording
	for rows.Next() {
		var r ExpiredRecording
		if err := rows.Scan(&r.ID, &r.OwnerUserID, &r.StoragePath); err != nil {
			return nil, fmt.Errorf("scan expired recording: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkRecordingDeleted sets a finalized recording to 'deleted'. Its row stays,
// with byte_count, duration_ms and sha256 kept as historical metadata. A row
// in any other status is left alone.
func (s *Store) MarkRecordingDeleted(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE recordings SET status = 'deleted'
		WHERE id = ? AND status IN ('complete', 'partial', 'failed')`, id)
	if err != nil {
		return fmt.Errorf("mark recording deleted: %w", err)
	}
	return nil
}

// CallPastTranscriptRetention is a terminal call whose transcript window has
// passed. RecordingRetained reports whether a non-deleted recording row still
// exists, which decides between a full purge and a content-only purge.
type CallPastTranscriptRetention struct {
	CallID            string
	RecordingRetained bool
}

// ListCallsPastTranscriptRetention returns up to limit terminal calls whose
// owner's effective transcript window has passed. The window is the owner's
// transcript_retention_days clamped to maxDays, computed in SQLite in the same
// storage format as every other timestamp. A call is listed only while it still
// holds content or has no live recording, so a settled call is not re-listed on
// every pass, and the limit applies to qualifying calls.
func (s *Store) ListCallsPastTranscriptRetention(ctx context.Context, now string, maxDays, limit int) ([]CallPastTranscriptRetention, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id,
		EXISTS (SELECT 1 FROM recordings r WHERE r.call_id = c.id AND r.status <> 'deleted')
		FROM calls c JOIN users u ON u.id = c.owner_user_id
		WHERE c.ended_at IS NOT NULL
		  AND c.ended_at <= strftime('%Y-%m-%dT%H:%M:%fZ', ?, '-' || MIN(u.transcript_retention_days, ?) || ' days')
		  AND (EXISTS (SELECT 1 FROM transcript_turns t WHERE t.call_id = c.id)
		    OR EXISTS (SELECT 1 FROM call_events e WHERE e.call_id = c.id)
		    OR EXISTS (SELECT 1 FROM call_briefs b WHERE b.call_id = c.id)
		    OR NOT EXISTS (SELECT 1 FROM recordings r2 WHERE r2.call_id = c.id AND r2.status <> 'deleted'))
		ORDER BY c.ended_at, c.id LIMIT ?`, now, maxDays, limit)
	if err != nil {
		return nil, fmt.Errorf("list calls past transcript retention: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []CallPastTranscriptRetention
	for rows.Next() {
		var c CallPastTranscriptRetention
		var retained int
		if err := rows.Scan(&c.CallID, &retained); err != nil {
			return nil, fmt.Errorf("scan call past retention: %w", err)
		}
		c.RecordingRetained = retained == 1
		out = append(out, c)
	}
	return out, rows.Err()
}

// PurgeExpiredSessions deletes sessions that expired or were revoked before
// cutoff. No table references sessions, so no child row needs handling.
func (s *Store) PurgeExpiredSessions(ctx context.Context, cutoff string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions
		WHERE expires_at < ? OR (revoked_at IS NOT NULL AND revoked_at < ?)`, cutoff, cutoff)
	return rowsAffected(res, err, "purge sessions")
}

// PurgeWebhookReceipts deletes provider webhook receipts received before cutoff.
// Receipts carry no foreign key to calls, so the call purge does not reach them.
func (s *Store) PurgeWebhookReceipts(ctx context.Context, cutoff string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM provider_webhook_receipts WHERE received_at < ?`, cutoff)
	return rowsAffected(res, err, "purge webhook receipts")
}

// PurgeStaleThrottles deletes login throttle rows that have not changed since
// cutoff and are not locked at or after cutoff. Both the failure window and the
// lockout are 15 minutes, so a row this old carries no active decision.
func (s *Store) PurgeStaleThrottles(ctx context.Context, cutoff string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM login_throttle
		WHERE updated_at < ? AND (locked_until IS NULL OR locked_until < ?)`, cutoff, cutoff)
	return rowsAffected(res, err, "purge login throttles")
}

// RecordingRowExists reports whether a non-deleted recording row names id. The
// orphan sweep uses it so a file with a live row is never removed.
func (s *Store) RecordingRowExists(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recordings WHERE id = ? AND status <> 'deleted'`, id).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("recording row exists: %w", err)
	}
	return n > 0, nil
}

// EffectiveRecordingRetentionDays returns the owner's recording retention
// clamped to maxDays, the installation maximum. It is what expires_at follows.
func (s *Store) EffectiveRecordingRetentionDays(ctx context.Context, ownerUserID string, maxDays int) (int, error) {
	days, err := s.OwnerRecordingRetentionDays(ctx, ownerUserID)
	if err != nil {
		return 0, err
	}
	return min(days, maxDays), nil
}

func daysBefore(now string, days int) (string, error) {
	t, err := time.Parse(storageTime, now)
	if err != nil {
		return "", fmt.Errorf("retention now: %w", err)
	}
	return t.Add(-time.Duration(days) * 24 * time.Hour).UTC().Format(storageTime), nil
}

func rowsAffected(res sql.Result, err error, what string) (int64, error) {
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s rows: %w", what, err)
	}
	return n, nil
}
