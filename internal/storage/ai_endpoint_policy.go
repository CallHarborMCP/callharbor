package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// AIPrivateEndpointAccessKey is the settings key for who may point an AI profile
// at a private network address from the operator's CALLHARBOR_AI_PRIVATE_NETWORKS
// allowlist. The value is one of the AIPrivateAccess constants.
const AIPrivateEndpointAccessKey = "ai_private_endpoint_access"

// AIPrivateEndpointUpdatedByKey holds the user id of the administrator who last
// changed AIPrivateEndpointAccessKey. It is a companion row, written in the same
// transaction, because settings has no actor column.
const AIPrivateEndpointUpdatedByKey = "ai_private_endpoint_access.updated_by"

// Values of ai_private_endpoint_access.
const (
	// AIPrivateAccessAdministrators allows the allowlist only for profiles
	// owned by an active administrator.
	AIPrivateAccessAdministrators = "administrators"
	// AIPrivateAccessAllUsers allows the allowlist for every owner. Migration
	// 0016 stores it for an installation that already had users, so an upgrade
	// keeps its behavior.
	AIPrivateAccessAllUsers = "all_users"
)

// AIEndpointPolicy is the stored private endpoint setting. Access is the
// effective value. UpdatedAt is empty when no row exists. A non-empty UpdatedAt
// with an empty UpdatedBy means the row was set by migration 0016 and no
// administrator has changed it since.
type AIEndpointPolicy struct {
	Access    string
	UpdatedAt string
	UpdatedBy string
}

// GetAIEndpointPolicy returns the private endpoint setting. Migration 0016
// writes the row on every installation, so a missing row is unexpected. It
// falls back to administrators, the narrower value, so a missing row never
// widens access. UpdatedAt and UpdatedBy are empty in that case.
func (s *Store) GetAIEndpointPolicy(ctx context.Context) (AIEndpointPolicy, error) {
	var out AIEndpointPolicy
	err := s.db.QueryRowContext(ctx, `SELECT value, updated_at FROM settings WHERE key = ?`,
		AIPrivateEndpointAccessKey).Scan(&out.Access, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AIEndpointPolicy{Access: AIPrivateAccessAdministrators}, nil
	}
	if err != nil {
		return AIEndpointPolicy{}, fmt.Errorf("storage: read ai endpoint policy: %w", err)
	}
	if out.Access != AIPrivateAccessAdministrators && out.Access != AIPrivateAccessAllUsers {
		return AIEndpointPolicy{}, fmt.Errorf("storage: unknown ai private endpoint access %q", out.Access)
	}
	err = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`,
		AIPrivateEndpointUpdatedByKey).Scan(&out.UpdatedBy)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AIEndpointPolicy{}, fmt.Errorf("storage: read ai endpoint policy actor: %w", err)
	}
	return out, nil
}

// SetAIEndpointPolicy stores the private endpoint setting and writes the audit
// event in one transaction. access must be one of the AIPrivateAccess values.
func (s *Store) SetAIEndpointPolicy(ctx context.Context, access, updatedAt string, audit AuditEvent) error {
	if access != AIPrivateAccessAdministrators && access != AIPrivateAccessAllUsers {
		return fmt.Errorf("storage: unknown ai private endpoint access %q", access)
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			AIPrivateEndpointAccessKey, access, updatedAt); err != nil {
			return fmt.Errorf("storage: set ai endpoint policy: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			AIPrivateEndpointUpdatedByKey, audit.ActorUserID, updatedAt); err != nil {
			return fmt.Errorf("storage: set ai endpoint policy actor: %w", err)
		}
		if err := insertAudit(ctx, tx, audit); err != nil {
			return fmt.Errorf("storage: audit ai endpoint policy: %w", err)
		}
		return nil
	})
}
