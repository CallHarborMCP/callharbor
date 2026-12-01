package storage

import (
	"context"
	"database/sql"
	"errors"
)

var (
	// ErrAlreadyLinked means the account already has a linked external identity.
	ErrAlreadyLinked = errors.New("account already has a linked identity")
	// ErrPasswordRequired means the change would leave an account with no way to sign in.
	ErrPasswordRequired = errors.New("account has no password to sign in with")
	// ErrLoginStateCapacity means too many sign-in flows are pending in total.
	ErrLoginStateCapacity = errors.New("too many pending sign-in flows")
	// ErrLoginStateCapacityIP means one client address already holds its
	// share of pending flows.
	ErrLoginStateCapacityIP = errors.New("too many pending sign-in flows from this client")
	// ErrLoginStateUnusable means the state is unknown, expired or already consumed.
	ErrLoginStateUnusable = errors.New("sign-in state is unknown, expired or already used")
)

// OIDCLoginState is one pending sign-in or link flow. Only hashes are stored
// for the state and the browser binding. The nonce and PKCE verifier are kept
// server side and never returned to the browser.
type OIDCLoginState struct {
	StateHash       string
	ProviderID      string
	Purpose         string
	Nonce           string
	CodeVerifier    string
	ReturnTo        string
	BindingHash     string
	LinkUserID      string
	LinkSessionHash string
	// ClientIP is the address that started the flow, used for the per-client cap.
	ClientIP   string
	CreatedAt  string
	ExpiresAt  string
	ConsumedAt string
}

// GetUserByOIDCIdentity returns the account linked to (issuer, subject).
func (s *Store) GetUserByOIDCIdentity(ctx context.Context, issuer, subject string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx,
		"SELECT "+userColumns+" FROM users WHERE oidc_issuer = ? AND oidc_subject = ?", issuer, subject))
}

// LinkOIDCIdentity attaches (issuer, subject) to a user that has no linked
// identity. It returns ErrConflict when the identity already belongs to any
// user, and ErrAlreadyLinked when this user already has one.
func (s *Store) LinkOIDCIdentity(ctx context.Context, userID, issuer, subject, now string, audit AuditEvent) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	target, err := scanUser(tx.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", userID))
	if err != nil {
		return err
	}
	if target.OIDCIssuer != "" {
		return ErrAlreadyLinked
	}
	if err := mapConflict(execLink(ctx, tx, userID, issuer, subject, now)); err != nil {
		return err
	}
	if err := insertAudit(ctx, tx, audit); err != nil {
		return err
	}
	return tx.Commit()
}

func execLink(ctx context.Context, q execer, userID, issuer, subject, now string) error {
	_, err := q.ExecContext(ctx,
		"UPDATE users SET oidc_issuer = ?, oidc_subject = ?, updated_at = ? WHERE id = ? AND oidc_issuer IS NULL",
		issuer, subject, now, userID)
	return err
}

// UnlinkOIDCIdentity removes the linked identity. It refuses when the account
// has no password, because the account would then have no way to sign in.
func (s *Store) UnlinkOIDCIdentity(ctx context.Context, userID, now string, audit AuditEvent) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	target, err := scanUser(tx.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", userID))
	if err != nil {
		return err
	}
	if target.OIDCIssuer == "" {
		return ErrNotFound
	}
	if target.PasswordHash == "" {
		return ErrPasswordRequired
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE users SET oidc_issuer = NULL, oidc_subject = NULL, updated_at = ? WHERE id = ?", now, userID); err != nil {
		return err
	}
	if err := insertAudit(ctx, tx, audit); err != nil {
		return err
	}
	return tx.Commit()
}

// CountPendingOIDCLoginStates counts flows that are not consumed and not expired.
func (s *Store) CountPendingOIDCLoginStates(ctx context.Context, now string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM oidc_login_states WHERE consumed_at IS NULL AND expires_at > ?", now).Scan(&n)
	return n, err
}

// CreateOIDCLoginState stores a pending flow. The counts and insert share one
// immediate transaction, so concurrent starts cannot exceed either cap:
// maxPending bounds all pending flows, and maxPerIP bounds the flows that one
// client address holds. A zero maxPerIP disables the per-client check.
func (s *Store) CreateOIDCLoginState(ctx context.Context, st OIDCLoginState, maxPending, maxPerIP int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM oidc_login_states WHERE consumed_at IS NULL AND expires_at > ?", st.CreatedAt).Scan(&n); err != nil {
		return err
	}
	if n >= maxPending {
		return ErrLoginStateCapacity
	}
	if maxPerIP > 0 {
		var perIP int
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM oidc_login_states WHERE client_ip = ? AND consumed_at IS NULL AND expires_at > ?",
			st.ClientIP, st.CreatedAt).Scan(&perIP); err != nil {
			return err
		}
		if perIP >= maxPerIP {
			return ErrLoginStateCapacityIP
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO oidc_login_states (state_hash, provider_id, purpose, nonce, code_verifier, return_to, binding_hash,
		   link_user_id, link_session_hash, client_ip, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		st.StateHash, st.ProviderID, st.Purpose, st.Nonce, st.CodeVerifier, st.ReturnTo, st.BindingHash,
		nullable(st.LinkUserID), nullable(st.LinkSessionHash), st.ClientIP, st.CreatedAt, st.ExpiresAt); err != nil {
		return err
	}
	return tx.Commit()
}

// ConsumeOIDCLoginState marks the flow used and returns it. The update only
// matches a row that is unconsumed and unexpired, so a second use, or a use
// after expiry, returns ErrLoginStateUnusable.
func (s *Store) ConsumeOIDCLoginState(ctx context.Context, stateHash, now string) (OIDCLoginState, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return OIDCLoginState{}, err
	}
	defer func() { _ = tx.Rollback() }()
	// Read the row while it is still unconsumed, then consume it and clear the
	// nonce and PKCE verifier in the same transaction. The caller receives the
	// values it needs for the token exchange; the database keeps none of them
	// after use. A row that is not usable reads as ErrLoginStateUnusable.
	var st OIDCLoginState
	var linkUser, linkSession sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT state_hash, provider_id, purpose, nonce, code_verifier, return_to, binding_hash,
		        link_user_id, link_session_hash, created_at, expires_at
		 FROM oidc_login_states WHERE state_hash = ? AND consumed_at IS NULL AND expires_at > ?`,
		stateHash, now).Scan(
		&st.StateHash, &st.ProviderID, &st.Purpose, &st.Nonce, &st.CodeVerifier, &st.ReturnTo, &st.BindingHash,
		&linkUser, &linkSession, &st.CreatedAt, &st.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OIDCLoginState{}, ErrLoginStateUnusable
	}
	if err != nil {
		return OIDCLoginState{}, err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE oidc_login_states SET consumed_at = ?, nonce = NULL, code_verifier = NULL
		 WHERE state_hash = ? AND consumed_at IS NULL AND expires_at > ?`,
		now, stateHash, now)
	if err != nil {
		return OIDCLoginState{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return OIDCLoginState{}, ErrLoginStateUnusable
	}
	st.ConsumedAt = now
	st.LinkUserID = linkUser.String
	st.LinkSessionHash = linkSession.String
	if err := tx.Commit(); err != nil {
		return OIDCLoginState{}, err
	}
	return st, nil
}

// PurgeOIDCLoginStates deletes flows whose expiry has passed. Consumed flows
// are kept until then, so a replay inside the window still fails cleanly.
func (s *Store) PurgeOIDCLoginStates(ctx context.Context, now string) (int64, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM oidc_login_states WHERE expires_at <= ?", now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
