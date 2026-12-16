package storage

import (
	"context"
	"database/sql"
	"fmt"
)

// RunInTx runs fn inside one SQLite transaction and commits it only when fn
// returns nil. Key rotation uses it so a batch of re-sealed rows and the final
// key-state change either all land or none do.
func (s *Store) RunInTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin transaction: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit transaction: %w", err)
	}
	return nil
}

// CountNonTerminalCalls returns the calls that have not reached a terminal
// status. Their stream tokens derive from the master key, so key rotation
// refuses to run while any exists.
func (s *Store) CountNonTerminalCalls(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM calls
		WHERE status IN `+nonTerminalStatuses).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: count non-terminal calls: %w", err)
	}
	return n, nil
}

// CountRecordingsByStatus returns how many recording rows have the given status.
func (s *Store) CountRecordingsByStatus(ctx context.Context, status string) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recordings WHERE status = ?`, status).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: count recordings: %w", err)
	}
	return n, nil
}

// ResealSecretTx replaces one secret's ciphertext and nonce, sets its key
// version and rotated_at, inside tx. The row's id, owner and purpose, which
// form the AAD, are unchanged.
func ResealSecretTx(ctx context.Context, tx *sql.Tx, id string, ciphertext, nonce []byte, keyVersion int, rotatedAt string) error {
	res, err := tx.ExecContext(ctx, `UPDATE secrets
		SET ciphertext = ?, nonce = ?, key_version = ?, rotated_at = ?
		WHERE id = ?`, ciphertext, nonce, keyVersion, rotatedAt, id)
	if err != nil {
		return fmt.Errorf("storage: reseal secret: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storage: reseal secret: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("storage: reseal secret %s: row not found", id)
	}
	return nil
}

// CountRowsBelowVersion returns how many secret rows and how many complete or
// partial recording rows have a key_version below version. A finished rotation
// has zero of both.
func CountRowsBelowVersion(ctx context.Context, tx *sql.Tx, version int) (secretRows, recordingRows int, err error) {
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM secrets WHERE key_version < ?`, version).Scan(&secretRows); err != nil {
		return 0, 0, fmt.Errorf("storage: count secrets below version: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM recordings
		WHERE status IN ('complete', 'partial') AND key_version < ?`, version).Scan(&recordingRows); err != nil {
		return 0, 0, fmt.Errorf("storage: count recordings below version: %w", err)
	}
	return secretRows, recordingRows, nil
}

// SetRecordingKeyVersionTx updates one recording row's key_version inside tx.
// It changes nothing else, so byte_count, duration_ms and status are kept.
func SetRecordingKeyVersionTx(ctx context.Context, tx *sql.Tx, id string, keyVersion int) error {
	res, err := tx.ExecContext(ctx, `UPDATE recordings SET key_version = ? WHERE id = ?`, keyVersion, id)
	if err != nil {
		return fmt.Errorf("storage: set recording key version: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storage: set recording key version: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("storage: set recording key version %s: row not found", id)
	}
	return nil
}
