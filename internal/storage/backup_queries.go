package storage

import (
	"context"
	"fmt"
)

// LatestSchemaVersion returns the newest schema version this binary supports,
// the version of the last embedded migration. Restore refuses a backup whose
// schema is newer than this.
func LatestSchemaVersion() (int, error) {
	migrations, err := loadMigrations()
	if err != nil {
		return 0, err
	}
	return migrations[len(migrations)-1].version, nil
}

// ListAllSecretRows returns every encrypted secret row across all owners,
// including ciphertext and nonce, ordered by id. Only restore verification uses
// it: each row is opened with the master key to prove the key matches. The
// plaintext never reaches this layer.
func (s *Store) ListAllSecretRows(ctx context.Context) ([]Secret, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at
		FROM secrets ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("storage: list secret rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Secret
	for rows.Next() {
		var sec Secret
		if err := rows.Scan(&sec.ID, &sec.OwnerUserID, &sec.Name, &sec.Purpose, &sec.Ciphertext, &sec.Nonce, &sec.KeyVersion, &sec.CreatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan secret row: %w", err)
		}
		out = append(out, sec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list secret rows: %w", err)
	}
	return out, nil
}

// ListRecordingFileRows returns every recording row that still points at a file,
// that is every status except 'deleted', ordered by id. Backup copies each file
// it names. Only the fields needed to locate and verify a file are filled.
func (s *Store) ListRecordingFileRows(ctx context.Context) ([]Recording, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, call_id, owner_user_id, status, storage_path, key_version
		FROM recordings WHERE status != 'deleted' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("storage: list recording file rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Recording
	for rows.Next() {
		var r Recording
		if err := rows.Scan(&r.ID, &r.CallID, &r.OwnerUserID, &r.Status, &r.StoragePath, &r.KeyVersion); err != nil {
			return nil, fmt.Errorf("storage: scan recording file row: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list recording file rows: %w", err)
	}
	return out, nil
}
