package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// AI profile access values describe how a user may use an AI profile.
const (
	AIAccessOwner   = "owner"
	AIAccessGranted = "granted"
)

// AIProfileGrant is one owner-granted use of an AI profile. The grantee places
// calls with the profile; the grant never exposes the profile's endpoint,
// headers, instructions or secret references.
type AIProfileGrant struct {
	ProfileID       string
	GranteeUserID   string
	GrantedByUserID string
	CreatedAt       string
}

// ErrAIProfileGrantNotFound reports a grant that does not exist.
var ErrAIProfileGrantNotFound = errors.New("storage: ai profile grant not found")

// usableAIPredicate is the single rule for whether a user may use an AI
// profile. It mirrors usablePredicate for telephony profiles. The owner path
// needs the user to be active. The grant path needs the grantee to be active
// and the owner to be an active admin right now, so a demoted or deactivated
// owner silences their grants without deleting them. It has four placeholders,
// all bound to userID.
const usableAIPredicate = `(
	(p.owner_user_id = ? AND EXISTS (SELECT 1 FROM users u WHERE u.id = ? AND u.active = 1))
	OR (
		p.credential_source = 'api_key'
		AND EXISTS (SELECT 1 FROM ai_profile_grants g
			WHERE g.profile_id = p.id AND g.grantee_user_id = ?)
		AND EXISTS (SELECT 1 FROM users me WHERE me.id = ? AND me.active = 1)
		AND EXISTS (SELECT 1 FROM users owner
			WHERE owner.id = p.owner_user_id AND owner.role = 'admin' AND owner.active = 1)
	)
)`

// usableAISelect is the profile column list plus the access value. The access
// value is owner only when the user owns the profile, and granted otherwise.
// It binds one userID placeholder.
const usableAISelect = `SELECT ` + aiProfileColumnsP + `,
		CASE WHEN p.owner_user_id = ? THEN 'owner' ELSE 'granted' END AS access
	FROM ai_profiles p`

// aiProfileColumnsP qualifies aiProfileColumns for queries that alias ai_profiles as p.
const aiProfileColumnsP = `p.id, p.owner_user_id, p.name, p.protocol, p.endpoint_url, p.model, p.voice, p.instructions,
	p.headers_json, p.api_secret_id, p.created_at, p.updated_at, p.is_default, p.connectivity_status,
	p.connectivity_reason, COALESCE(p.connectivity_checked_at, ''), p.handshake_timeout_seconds, p.api_key_owned,
	p.credential_source, p.model_source`

// UsableAIProfile is an AI profile the user may place calls with, with how the
// user holds it. The embedded profile carries secret references, so callers
// must not return it through any API. Use the view types for responses.
type UsableAIProfile struct {
	AIProfile
	Access string
}

func scanUsableAI(r rowScanner) (UsableAIProfile, error) {
	var proto, hdr string
	var secret sql.NullString
	var isDefault, keyOwned int
	var u UsableAIProfile
	err := r.Scan(&u.ID, &u.OwnerUserID, &u.Name, &proto, &u.EndpointURL, &u.Model, &u.Voice, &u.Instructions,
		&hdr, &secret, &u.CreatedAt, &u.UpdatedAt, &isDefault, &u.ConnectivityStatus, &u.ConnectivityReason,
		&u.ConnectivityCheckedAt, &u.HandshakeTimeoutSeconds, &keyOwned, &u.CredentialSource, &u.ModelSource, &u.Access)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return UsableAIProfile{}, err
		}
		return UsableAIProfile{}, fmt.Errorf("storage: scan usable ai profile: %w", err)
	}
	u.Protocol = AIProtocol(proto)
	u.APISecretID = secret.String
	u.IsDefault = isDefault == 1
	u.APIKeyOwned = keyOwned == 1
	if err := json.Unmarshal([]byte(hdr), &u.Headers); err != nil {
		return UsableAIProfile{}, fmt.Errorf("storage: decode headers: %w", err)
	}
	return u, nil
}

// ListUsableAIProfiles returns the profiles the user owns or holds a valid
// grant on, oldest first. A profile reached both ways is reported as owner.
func (s *Store) ListUsableAIProfiles(ctx context.Context, userID string) ([]UsableAIProfile, error) {
	rows, err := s.db.QueryContext(ctx, usableAISelect+` WHERE `+usableAIPredicate+`
		ORDER BY p.created_at, p.id`,
		userID, userID, userID, userID, userID)
	if err != nil {
		return nil, fmt.Errorf("storage: list usable ai profiles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []UsableAIProfile{}
	for rows.Next() {
		u, err := scanUsableAI(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list usable ai profiles: %w", err)
	}
	return out, nil
}

// ErrAIProfileUnusable reports that a profile is missing or is not usable by
// the user. The cases are not distinguished.
var ErrAIProfileUnusable = errors.New("storage: ai profile is not usable")

// ResolveUsableAIProfile returns one profile when userID may use it. It is a
// single lookup by profile id. The call path uses it to check that the call
// owner may place calls with the profile, at resolve time.
func (s *Store) ResolveUsableAIProfile(ctx context.Context, userID, profileID string) (UsableAIProfile, error) {
	row := s.db.QueryRowContext(ctx, usableAISelect+` WHERE p.id = ? AND `+usableAIPredicate,
		userID, profileID, userID, userID, userID, userID)
	u, err := scanUsableAI(row)
	if errors.Is(err, sql.ErrNoRows) {
		return UsableAIProfile{}, ErrAIProfileUnusable
	}
	if err != nil {
		return UsableAIProfile{}, err
	}
	return u, nil
}

// UpsertAIProfileGrant grants granteeUserID use of an AI profile. The caller
// has already checked that the grantor is the owner and an admin.
func (s *Store) UpsertAIProfileGrant(ctx context.Context, g AIProfileGrant) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var source string
		if err := tx.QueryRowContext(ctx, "SELECT credential_source FROM ai_profiles WHERE id = ?", g.ProfileID).Scan(&source); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrAIProfileNotFound
			}
			return fmt.Errorf("storage: read ai profile for grant: %w", err)
		}
		if source != AICredentialAPIKey {
			return ErrAIProfileNotShareable
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO ai_profile_grants
			(profile_id, grantee_user_id, granted_by_user_id, created_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (profile_id, grantee_user_id) DO NOTHING`,
			g.ProfileID, g.GranteeUserID, g.GrantedByUserID, g.CreatedAt)
		if err != nil {
			return fmt.Errorf("storage: grant ai profile: %w", err)
		}
		return nil
	})
}

// DeleteAIProfileGrant removes one grant. A missing grant returns
// ErrAIProfileGrantNotFound.
func (s *Store) DeleteAIProfileGrant(ctx context.Context, profileID, granteeUserID string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM ai_profile_grants WHERE profile_id = ? AND grantee_user_id = ?", profileID, granteeUserID)
	if err != nil {
		return fmt.Errorf("storage: revoke ai profile: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storage: revoke ai profile: %w", err)
	}
	if n == 0 {
		return ErrAIProfileGrantNotFound
	}
	return nil
}

// ListAIProfileGrants returns the grants on one profile, oldest first.
func (s *Store) ListAIProfileGrants(ctx context.Context, profileID string) ([]AIProfileGrant, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT profile_id, grantee_user_id, granted_by_user_id, created_at
		FROM ai_profile_grants WHERE profile_id = ? ORDER BY created_at, grantee_user_id`, profileID)
	if err != nil {
		return nil, fmt.Errorf("storage: list ai profile grants: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []AIProfileGrant{}
	for rows.Next() {
		var g AIProfileGrant
		if err := rows.Scan(&g.ProfileID, &g.GranteeUserID, &g.GrantedByUserID, &g.CreatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan ai profile grant: %w", err)
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list ai profile grants: %w", err)
	}
	return out, nil
}

// AIProfileInstallationDefaultKey is the settings key that holds the profile id
// of the installation default AI profile. The value is a bare profile id.
const AIProfileInstallationDefaultKey = "ai_profile.installation_default"

// ErrAIDefaultNotAdminOwned reports an installation default whose profile is not
// owned by an active administrator.
var ErrAIDefaultNotAdminOwned = errors.New("storage: installation default ai profile must be owned by an active admin")

// InstallationAIDefault is the installation default AI profile setting. An
// empty ProfileID means no default is set.
type InstallationAIDefault struct {
	ProfileID string
	UpdatedAt string
}

// GetInstallationAIDefault returns the installation default setting.
func (s *Store) GetInstallationAIDefault(ctx context.Context) (InstallationAIDefault, error) {
	var out InstallationAIDefault
	err := s.db.QueryRowContext(ctx,
		"SELECT value, updated_at FROM settings WHERE key = ?", AIProfileInstallationDefaultKey).Scan(&out.ProfileID, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return InstallationAIDefault{}, nil
	}
	if err != nil {
		return InstallationAIDefault{}, fmt.Errorf("storage: read installation ai default: %w", err)
	}
	return out, nil
}

// SetInstallationAIDefault sets or clears (profileID nil) the installation
// default and writes the audit event in one transaction. A profile must exist
// and be owned by an active admin. Setting the default never grants the profile
// to anyone: grants stay separate.
func (s *Store) SetInstallationAIDefault(ctx context.Context, profileID *string, updatedAt string, audit AuditEvent) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if profileID == nil {
			if _, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", AIProfileInstallationDefaultKey); err != nil {
				return fmt.Errorf("storage: clear installation ai default: %w", err)
			}
		} else {
			var ok int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM ai_profiles p
				JOIN users u ON u.id = p.owner_user_id
				WHERE p.id = ? AND u.role = 'admin' AND u.active = 1`, *profileID).Scan(&ok)
			if errors.Is(err, sql.ErrNoRows) {
				// Distinguish an unknown profile from one owned by a non-admin for the caller.
				var exists int
				if err := tx.QueryRowContext(ctx, "SELECT 1 FROM ai_profiles WHERE id = ?", *profileID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
					return ErrAIProfileNotFound
				} else if err != nil {
					return fmt.Errorf("storage: read ai profile: %w", err)
				}
				return ErrAIDefaultNotAdminOwned
			}
			if err != nil {
				return fmt.Errorf("storage: read ai profile: %w", err)
			}
			var source string
			if err := tx.QueryRowContext(ctx, "SELECT credential_source FROM ai_profiles WHERE id = ?", *profileID).Scan(&source); err != nil {
				return fmt.Errorf("storage: read ai profile source: %w", err)
			}
			if source != AICredentialAPIKey {
				return ErrAIProfileNotShareable
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
				ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
				AIProfileInstallationDefaultKey, *profileID, updatedAt); err != nil {
				return fmt.Errorf("storage: set installation ai default: %w", err)
			}
		}
		if err := insertAudit(ctx, tx, audit); err != nil {
			return fmt.Errorf("storage: audit installation ai default: %w", err)
		}
		return nil
	})
}
