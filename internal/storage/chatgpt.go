package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ChatGPT connection status values, matching the chatgpt_connections CHECK.
// A user with no row is reported as not connected by the service layer.
const (
	ChatGPTStatusConnected         = "connected"
	ChatGPTStatusReauthRequired    = "reauth_required"
	ChatGPTStatusPlanUsageDisabled = "plan_usage_disabled"
	ChatGPTStatusDisconnected      = "disconnected"
)

// ChatGPTHostIDKey is the settings key holding this installation's stable
// ext_agent_host_id, in the form urn:uuid:<uuid4>. It is written once.
const ChatGPTHostIDKey = "chatgpt.ext_agent_host_id"

// ErrChatGPTAttemptLimit reports that the owner already holds the maximum
// number of pending authorization attempts.
var ErrChatGPTAttemptLimit = errors.New("storage: too many pending chatgpt authorizations")

// ChatGPTConnection is one user's ChatGPT sign-in. It holds no token. The
// tokens live in the secret named by CredentialsSecretID. Timestamps use
// TimeLayout. Empty strings mean NULL.
type ChatGPTConnection struct {
	OwnerUserID         string
	ClientID            string
	Subject             string
	Email               string
	Status              string
	CredentialsSecretID string
	Scopes              string
	AccessExpiresAt     string
	ConnectedAt         string
	UpdatedAt           string
}

// GetChatGPTConnection returns the owner's connection, or ErrNotFound when the
// owner has never connected.
func (s *Store) GetChatGPTConnection(ctx context.Context, owner string) (ChatGPTConnection, error) {
	var c ChatGPTConnection
	var clientID, subject, email, secretID, expires, connected sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT owner_user_id, client_id, subject, email, status,
			credentials_secret_id, scopes, access_expires_at, connected_at, updated_at
		FROM chatgpt_connections WHERE owner_user_id = ?`, owner).
		Scan(&c.OwnerUserID, &clientID, &subject, &email, &c.Status, &secretID, &c.Scopes, &expires, &connected, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ChatGPTConnection{}, ErrNotFound
	}
	if err != nil {
		return ChatGPTConnection{}, fmt.Errorf("storage: get chatgpt connection: %w", err)
	}
	c.ClientID = clientID.String
	c.Subject = subject.String
	c.Email = email.String
	c.CredentialsSecretID = secretID.String
	c.AccessExpiresAt = expires.String
	c.ConnectedAt = connected.String
	return c, nil
}

// UpsertChatGPTConnection writes the owner's connection in one transaction,
// with an optional audit event. The owner's row is replaced as a whole. The
// caller decides the fields, including the subject and client id, and checks
// them first. When the credentials secret changes, the previous one is the
// caller's to delete after this commits.
func (s *Store) UpsertChatGPTConnection(ctx context.Context, c ChatGPTConnection, audit *AuditEvent) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO chatgpt_connections
			(owner_user_id, client_id, subject, email, status, credentials_secret_id, scopes,
			 access_expires_at, connected_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (owner_user_id) DO UPDATE SET
				client_id = excluded.client_id,
				subject = excluded.subject,
				email = excluded.email,
				status = excluded.status,
				credentials_secret_id = excluded.credentials_secret_id,
				scopes = excluded.scopes,
				access_expires_at = excluded.access_expires_at,
				connected_at = excluded.connected_at,
				updated_at = excluded.updated_at`,
			c.OwnerUserID, nullable(c.ClientID), nullable(c.Subject), nullable(c.Email), c.Status,
			nullable(c.CredentialsSecretID), c.Scopes, nullable(c.AccessExpiresAt), nullable(c.ConnectedAt), c.UpdatedAt)
		if err != nil {
			return fmt.Errorf("storage: upsert chatgpt connection: %w", err)
		}
		if audit != nil {
			if err := insertAudit(ctx, tx, *audit); err != nil {
				return fmt.Errorf("storage: audit chatgpt connection: %w", err)
			}
		}
		return nil
	})
}

// SetChatGPTConnectionStatus changes only the status and updated_at of the
// owner's connection. It returns ErrNotFound when the owner has no connection.
func (s *Store) SetChatGPTConnectionStatus(ctx context.Context, owner, status, updatedAt string) error {
	res, err := s.db.ExecContext(ctx,
		"UPDATE chatgpt_connections SET status = ?, updated_at = ? WHERE owner_user_id = ?",
		status, updatedAt, owner)
	if err != nil {
		return fmt.Errorf("storage: set chatgpt connection status: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storage: set chatgpt connection status: %w", err)
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}

// ChatGPTAuthAttempt is one pending ChatGPT authorization. Only the hash of the
// state is stored. nonce and code_verifier are needed for the token exchange
// and are cleared when the attempt is consumed.
type ChatGPTAuthAttempt struct {
	StateHash    string
	OwnerUserID  string
	Nonce        string
	CodeVerifier string
	ClientID     string
	CreatedAt    string
	ExpiresAt    string
	ConsumedAt   string
}

// CreateChatGPTAuthAttempt stores a pending attempt. The count and insert share
// one immediate transaction, so concurrent starts cannot exceed
// maxPendingPerUser for one owner. It returns ErrChatGPTAttemptLimit when the
// owner already has that many pending attempts.
func (s *Store) CreateChatGPTAuthAttempt(ctx context.Context, a ChatGPTAuthAttempt, maxPendingPerUser int) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var pending int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM chatgpt_auth_attempts
			 WHERE owner_user_id = ? AND consumed_at IS NULL AND expires_at > ?`,
			a.OwnerUserID, a.CreatedAt).Scan(&pending); err != nil {
			return fmt.Errorf("storage: count chatgpt auth attempts: %w", err)
		}
		if pending >= maxPendingPerUser {
			return ErrChatGPTAttemptLimit
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chatgpt_auth_attempts
			(state_hash, owner_user_id, nonce, code_verifier, client_id, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			a.StateHash, a.OwnerUserID, a.Nonce, a.CodeVerifier, a.ClientID, a.CreatedAt, a.ExpiresAt); err != nil {
			return fmt.Errorf("storage: create chatgpt auth attempt: %w", err)
		}
		return nil
	})
}

// ConsumeChatGPTAuthAttempt marks the attempt used and returns it. The row must
// belong to owner, be unconsumed and be unexpired. Unknown, another owner's,
// expired and already consumed attempts all return ErrNotFound, so a caller
// cannot tell them apart. The nonce and verifier are cleared in the same
// transaction.
func (s *Store) ConsumeChatGPTAuthAttempt(ctx context.Context, stateHash, owner, now string) (ChatGPTAuthAttempt, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ChatGPTAuthAttempt{}, fmt.Errorf("storage: consume chatgpt auth attempt: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var a ChatGPTAuthAttempt
	err = tx.QueryRowContext(ctx, `SELECT state_hash, owner_user_id, nonce, code_verifier, client_id, created_at, expires_at
		FROM chatgpt_auth_attempts
		WHERE state_hash = ? AND owner_user_id = ? AND consumed_at IS NULL AND expires_at > ?`,
		stateHash, owner, now).
		Scan(&a.StateHash, &a.OwnerUserID, &a.Nonce, &a.CodeVerifier, &a.ClientID, &a.CreatedAt, &a.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ChatGPTAuthAttempt{}, ErrNotFound
	}
	if err != nil {
		return ChatGPTAuthAttempt{}, fmt.Errorf("storage: consume chatgpt auth attempt: %w", err)
	}
	res, err := tx.ExecContext(ctx, `UPDATE chatgpt_auth_attempts
		SET consumed_at = ?, nonce = NULL, code_verifier = NULL
		WHERE state_hash = ? AND owner_user_id = ? AND consumed_at IS NULL AND expires_at > ?`,
		now, stateHash, owner, now)
	if err != nil {
		return ChatGPTAuthAttempt{}, fmt.Errorf("storage: consume chatgpt auth attempt: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ChatGPTAuthAttempt{}, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return ChatGPTAuthAttempt{}, fmt.Errorf("storage: consume chatgpt auth attempt: %w", err)
	}
	a.ConsumedAt = now
	return a, nil
}

// PurgeChatGPTAuthAttempts deletes attempts whose expiry has passed. Consumed
// attempts are kept until then, so a replay inside the window still fails
// cleanly.
func (s *Store) PurgeChatGPTAuthAttempts(ctx context.Context, now string) (int64, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM chatgpt_auth_attempts WHERE expires_at <= ?", now)
	if err != nil {
		return 0, fmt.Errorf("storage: purge chatgpt auth attempts: %w", err)
	}
	return res.RowsAffected()
}

// ChatGPTHostID returns this installation's ext_agent_host_id, creating it with
// newID the first time. Concurrent creators race on an INSERT that ignores
// conflicts, then both read the stored value, so every caller gets the same id.
func (s *Store) ChatGPTHostID(ctx context.Context, newID func() (string, error), now string) (string, error) {
	if id, ok, err := s.readSetting(ctx, ChatGPTHostIDKey); err != nil || ok {
		return id, err
	}
	candidate, err := newID()
	if err != nil {
		return "", fmt.Errorf("storage: new chatgpt host id: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		"INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT (key) DO NOTHING",
		ChatGPTHostIDKey, candidate, now); err != nil {
		return "", fmt.Errorf("storage: store chatgpt host id: %w", err)
	}
	id, ok, err := s.readSetting(ctx, ChatGPTHostIDKey)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("storage: chatgpt host id missing after insert")
	}
	return id, nil
}

func (s *Store) readSetting(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("storage: read setting: %w", err)
	}
	return v, true, nil
}
