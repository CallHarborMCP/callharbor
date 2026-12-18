package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// aiProfileColumns is the column list every AI profile read uses, in the order
// scanAIProfile expects.
const aiProfileColumns = `id, owner_user_id, name, protocol, endpoint_url, model, voice, instructions,
	headers_json, api_secret_id, created_at, updated_at, is_default, connectivity_status,
	connectivity_reason, COALESCE(connectivity_checked_at, ''), handshake_timeout_seconds, api_key_owned,
	credential_source, model_source`

// scanAIProfile reads one row produced with aiProfileColumns.
func scanAIProfile(sc interface{ Scan(...any) error }) (AIProfile, error) {
	var p AIProfile
	var proto, hdr string
	var secret sql.NullString
	var isDefault, keyOwned int
	err := sc.Scan(&p.ID, &p.OwnerUserID, &p.Name, &proto, &p.EndpointURL, &p.Model, &p.Voice, &p.Instructions,
		&hdr, &secret, &p.CreatedAt, &p.UpdatedAt, &isDefault, &p.ConnectivityStatus, &p.ConnectivityReason,
		&p.ConnectivityCheckedAt, &p.HandshakeTimeoutSeconds, &keyOwned, &p.CredentialSource, &p.ModelSource)
	if err != nil {
		return AIProfile{}, err
	}
	if err := json.Unmarshal([]byte(hdr), &p.Headers); err != nil {
		return AIProfile{}, fmt.Errorf("storage: decode headers: %w", err)
	}
	p.Protocol = AIProtocol(proto)
	p.APISecretID = secret.String
	p.IsDefault = isDefault == 1
	p.APIKeyOwned = keyOwned == 1
	return p, nil
}

// normalizeAISettings fills the storage defaults for fields a caller left at
// their zero value. A new profile starts unknown with the 10 second timeout.
func normalizeAISettings(p *AIProfile) {
	if p.ConnectivityStatus == "" {
		p.ConnectivityStatus = AIConnectivityUnknown
	}
	if p.HandshakeTimeoutSeconds == 0 {
		p.HandshakeTimeoutSeconds = 10
	}
	if p.CredentialSource == "" {
		p.CredentialSource = AICredentialAPIKey
	}
	if p.ModelSource == "" {
		p.ModelSource = AIModelManual
	}
	if p.CredentialSource == AICredentialChatGPT {
		// A ChatGPT profile never holds an api key slot.
		p.APISecretID = ""
		p.APIKeyOwned = false
	}
}

// CreateAIProfile inserts a profile for its owner after validation, in one
// transaction with the default decision. See the transaction body for the rule:
// the first profile becomes the default, a sole legacy profile with no default
// is promoted, and otherwise the default changes only when the caller asks.
func (s *Store) CreateAIProfile(ctx context.Context, p AIProfile) error {
	if err := ValidateAIProfile(p); err != nil {
		return err
	}
	normalizeAISettings(&p)
	if err := s.checkAISecret(ctx, p.OwnerUserID, p.APISecretID); err != nil {
		return err
	}
	hdr, err := encodeHeaders(p.Headers)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		// The new profile becomes the default when the owner has none and this
		// is their first profile, or when the caller asked for it. A sole
		// existing profile that has no default is promoted, so an owner who was
		// calling with that profile keeps calling with it. The new profile
		// does not take the default. Among several profiles with no default,
		// nothing is chosen: make_call reports the ambiguity instead.
		var total, defaults int
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*), COALESCE(SUM(is_default), 0) FROM ai_profiles WHERE owner_user_id = ?",
			p.OwnerUserID).Scan(&total, &defaults); err != nil {
			return fmt.Errorf("storage: count ai profiles: %w", err)
		}
		isDefault := 0
		switch {
		case p.IsDefault, total == 0:
			isDefault = 1
		case total == 1 && defaults == 0:
			// total is 1 here, so this promotes the owner's only profile.
			if _, err := tx.ExecContext(ctx,
				"UPDATE ai_profiles SET is_default = 1 WHERE owner_user_id = ?", p.OwnerUserID); err != nil {
				return fmt.Errorf("storage: promote sole ai profile: %w", err)
			}
		}
		if isDefault == 1 {
			if _, err := tx.ExecContext(ctx,
				"UPDATE ai_profiles SET is_default = 0 WHERE owner_user_id = ? AND is_default = 1", p.OwnerUserID); err != nil {
				return fmt.Errorf("storage: clear default ai profile: %w", err)
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO ai_profiles
			(id, owner_user_id, name, protocol, endpoint_url, model, voice, instructions, headers_json, api_secret_id,
			 created_at, updated_at, is_default, connectivity_status, connectivity_reason, connectivity_checked_at,
			 handshake_timeout_seconds, api_key_owned, credential_source, model_source)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, p.OwnerUserID, p.Name, string(p.Protocol), p.EndpointURL, p.Model, p.Voice,
			p.Instructions, hdr, nullableString(p.APISecretID), p.CreatedAt, p.UpdatedAt, isDefault,
			p.ConnectivityStatus, p.ConnectivityReason, nullableString(p.ConnectivityCheckedAt),
			p.HandshakeTimeoutSeconds, boolInt(p.APIKeyOwned), p.CredentialSource, p.ModelSource)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed: ai_profiles.owner_user_id, ai_profiles.name") {
				return ErrAIProfileConflict
			}
			return fmt.Errorf("storage: create ai profile: %w", err)
		}
		return nil
	})
}

// GetAIProfile returns a profile only when it belongs to ownerUserID.
func (s *Store) GetAIProfile(ctx context.Context, ownerUserID, id string) (AIProfile, error) {
	p, err := scanAIProfile(s.db.QueryRowContext(ctx,
		"SELECT "+aiProfileColumns+" FROM ai_profiles WHERE id = ? AND owner_user_id = ?", id, ownerUserID))
	if errors.Is(err, sql.ErrNoRows) {
		return AIProfile{}, ErrAIProfileNotFound
	}
	if err != nil {
		return AIProfile{}, fmt.Errorf("storage: get ai profile: %w", err)
	}
	return p, nil
}

// ListAIProfiles returns the owner's profiles, oldest first.
func (s *Store) ListAIProfiles(ctx context.Context, ownerUserID string) ([]AIProfile, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+aiProfileColumns+" FROM ai_profiles WHERE owner_user_id = ? ORDER BY created_at, id", ownerUserID)
	if err != nil {
		return nil, fmt.Errorf("storage: list ai profiles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []AIProfile
	for rows.Next() {
		p, err := scanAIProfile(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan ai profile: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list ai profiles: %w", err)
	}
	return out, nil
}

// UpdateAIProfile replaces the mutable fields of a profile owned by
// p.OwnerUserID. It returns ErrAIProfileNotFound for another owner's profile.
// The write resets connectivity to unknown; the default flag is not changed
// here. A secret that the update drops is the caller's to delete.
func (s *Store) UpdateAIProfile(ctx context.Context, p AIProfile) error {
	if err := ValidateAIProfile(p); err != nil {
		return err
	}
	normalizeAISettings(&p)
	p.ConnectivityStatus = AIConnectivityUnknown
	p.ConnectivityReason = ""
	p.ConnectivityCheckedAt = ""
	if err := s.checkAISecret(ctx, p.OwnerUserID, p.APISecretID); err != nil {
		return err
	}
	hdr, err := encodeHeaders(p.Headers)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if p.CredentialSource == AICredentialChatGPT {
			// A profile that becomes chatgpt must not be shared or be the
			// installation default. Checked here, in the same transaction as the
			// write, so a concurrent grant cannot slip in between.
			var shared int
			if err := tx.QueryRowContext(ctx, `SELECT
				(SELECT COUNT(*) FROM ai_profile_grants WHERE profile_id = ?)
				+ (SELECT COUNT(*) FROM settings WHERE key = ? AND value = ?)`,
				p.ID, AIProfileInstallationDefaultKey, p.ID).Scan(&shared); err != nil {
				return fmt.Errorf("storage: check ai profile sharing: %w", err)
			}
			if shared > 0 {
				return ErrAIProfileShared
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE ai_profiles SET name = ?, protocol = ?, endpoint_url = ?, model = ?, voice = ?,
			instructions = ?, headers_json = ?, api_secret_id = ?, updated_at = ?,
			connectivity_status = ?, connectivity_reason = '', connectivity_checked_at = NULL,
			handshake_timeout_seconds = ?, api_key_owned = ?, credential_source = ?, model_source = ?
			WHERE id = ? AND owner_user_id = ?`,
			p.Name, string(p.Protocol), p.EndpointURL, p.Model, p.Voice, p.Instructions, hdr,
			nullableString(p.APISecretID), p.UpdatedAt, p.ConnectivityStatus, p.HandshakeTimeoutSeconds,
			boolInt(p.APIKeyOwned), p.CredentialSource, p.ModelSource, p.ID, p.OwnerUserID)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed: ai_profiles.owner_user_id, ai_profiles.name") {
				return ErrAIProfileConflict
			}
			return fmt.Errorf("storage: update ai profile: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storage: update ai profile: %w", err)
		}
		if n == 0 {
			return ErrAIProfileNotFound
		}
		return nil
	})
}

// SetDefaultAIProfile makes id the owner's only default profile in one
// transaction. It does not change updated_at or connectivity: choosing a
// default is not an edit of the profile's settings. A profile that belongs to
// another owner, or does not exist, returns ErrAIProfileNotFound and changes
// nothing.
func (s *Store) SetDefaultAIProfile(ctx context.Context, ownerUserID, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM ai_profiles WHERE id = ? AND owner_user_id = ?", id, ownerUserID).Scan(&exists); err != nil {
			return fmt.Errorf("storage: set default ai profile: %w", err)
		}
		if exists == 0 {
			return ErrAIProfileNotFound
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE ai_profiles SET is_default = 0 WHERE owner_user_id = ? AND is_default = 1 AND id <> ?", ownerUserID, id); err != nil {
			return fmt.Errorf("storage: clear default ai profile: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE ai_profiles SET is_default = 1 WHERE id = ? AND owner_user_id = ?", id, ownerUserID); err != nil {
			return fmt.Errorf("storage: set default ai profile: %w", err)
		}
		return nil
	})
}

// SetAIConnectivity records a validation result. The write only applies when
// the profile's updated_at still equals expectedUpdatedAt, so a validation that
// raced an edit cannot mark the new settings. It returns ErrAIProfileChanged
// when the profile moved on, and ErrAIProfileNotFound when it is gone.
func (s *Store) SetAIConnectivity(ctx context.Context, ownerUserID, id, expectedUpdatedAt, status, reason, checkedAt string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE ai_profiles SET connectivity_status = ?,
		connectivity_reason = ?, connectivity_checked_at = ?
		WHERE id = ? AND owner_user_id = ? AND updated_at = ?`,
		status, reason, checkedAt, id, ownerUserID, expectedUpdatedAt)
	if err != nil {
		return fmt.Errorf("storage: set ai connectivity: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storage: set ai connectivity: %w", err)
	}
	if n == 1 {
		return nil
	}
	var exists int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM ai_profiles WHERE id = ? AND owner_user_id = ?", id, ownerUserID).Scan(&exists); err != nil {
		return fmt.Errorf("storage: set ai connectivity: %w", err)
	}
	if exists == 0 {
		return ErrAIProfileNotFound
	}
	return ErrAIProfileChanged
}

// DeleteAIProfile removes a profile owned by ownerUserID, together with its
// ai_api_key secret, in one transaction. A profile that calls reference is kept
// by the restrict foreign key and returns ErrAIProfileInUse. The secret is
// removed only when nothing else references it.
func (s *Store) DeleteAIProfile(ctx context.Context, ownerUserID, id string) (string, error) {
	var deletedSecret string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		old, err := scanAIProfile(tx.QueryRowContext(ctx,
			"SELECT "+aiProfileColumns+" FROM ai_profiles WHERE id = ? AND owner_user_id = ?", id, ownerUserID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAIProfileNotFound
		}
		if err != nil {
			return fmt.Errorf("storage: read ai profile: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM ai_profiles WHERE id = ? AND owner_user_id = ?", id, ownerUserID); err != nil {
			if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
				return ErrAIProfileInUse
			}
			return fmt.Errorf("storage: delete ai profile: %w", err)
		}
		// Only a key the profile routes sealed is deleted with the profile. A key
		// bound through api_secret_id belongs to the caller and is kept.
		if old.APISecretID != "" && old.APIKeyOwned {
			if _, err := tx.ExecContext(ctx, "DELETE FROM secrets WHERE id = ? AND owner_user_id = ? AND purpose = 'ai_api_key'",
				old.APISecretID, ownerUserID); err != nil {
				if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
					// Another profile still references the key. Keep it.
					return nil
				}
				return fmt.Errorf("storage: delete ai profile secret: %w", err)
			}
			deletedSecret = old.APISecretID
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return deletedSecret, nil
}
