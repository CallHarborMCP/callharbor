package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Settings keys for the master key state. They are written only by the
// key-rotation transaction, so a database that was never rotated has neither.
const (
	// MasterKeyVersionKey holds the key version new writes use. Absent means 1.
	MasterKeyVersionKey = "master_key_version"
	// MasterKeyCheckKey holds the fingerprint of the master key the data was
	// last rotated to. Absent means the installation has never been rotated.
	MasterKeyCheckKey = "master_key_check"
)

// MasterKeyState is the persisted master key version and, once set, the check
// fingerprint of the key that version was rotated to.
type MasterKeyState struct {
	Version int
	Check   string
}

// GetMasterKeyState returns the persisted key state. A missing version row
// reads as version 1, the version every installation starts with.
func (s *Store) GetMasterKeyState(ctx context.Context) (MasterKeyState, error) {
	out := MasterKeyState{Version: 1}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, MasterKeyVersionKey).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MasterKeyState{}, fmt.Errorf("storage: read master key version: %w", err)
	}
	if err == nil {
		v, convErr := strconv.Atoi(raw)
		if convErr != nil || v < 1 {
			return MasterKeyState{}, fmt.Errorf("storage: invalid master key version %q", raw)
		}
		out.Version = v
	}
	err = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, MasterKeyCheckKey).Scan(&out.Check)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MasterKeyState{}, fmt.Errorf("storage: read master key check: %w", err)
	}
	return out, nil
}

// SetMasterKeyState stores the key version and check fingerprint in one
// statement group. It is called inside the rotation's final transaction, so it
// takes the transaction rather than the store.
func SetMasterKeyState(ctx context.Context, tx *sql.Tx, st MasterKeyState, now time.Time) error {
	updatedAt := now.UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		MasterKeyVersionKey, strconv.Itoa(st.Version), updatedAt); err != nil {
		return fmt.Errorf("storage: set master key version: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		MasterKeyCheckKey, st.Check, updatedAt); err != nil {
		return fmt.Errorf("storage: set master key check: %w", err)
	}
	return nil
}
