package chatgptconn

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Fixed audit reasons. Detail JSON is built only from these constants.
const (
	reasonInvalidCallback = "invalid_callback"
	reasonConflict        = "conflict"
	reasonUnavailable     = "unavailable"
)

// Authorization is the started sign-in. The browser opens URL. The user pastes
// the resulting callback URL back into CallHarbor before ExpiresAt.
type Authorization struct {
	URL         string
	RedirectURI string
	ExpiresAt   string
}

// Authorize starts a sign-in for owner. A first sign-in registers a new client.
// A user with a saved client id reauthorizes against it, and the hints carry the
// saved account email. Each start stores one pending attempt. The server keeps
// the nonce and PKCE verifier. Only the hash of the state is stored.
func (s *Service) Authorize(ctx context.Context, owner, actor string) (Authorization, error) {
	unlock, ok := s.locks.lock(ctx, owner)
	if !ok {
		return Authorization{}, ErrUnavailable
	}
	defer unlock()

	now := s.now()
	clientID := chatgpt.DynamicClientID
	var hints chatgpt.AuthOptions
	conn, err := s.store.GetChatGPTConnection(ctx, owner)
	switch {
	case err == nil && conn.ClientID != "":
		clientID = conn.ClientID
		hints.LoginHint = conn.Email
	case err != nil && !errors.Is(err, storage.ErrNotFound):
		return Authorization{}, err
	}

	hostID, err := s.store.ChatGPTHostID(ctx, chatgpt.NewHostID, s.stamp(now))
	if err != nil {
		return Authorization{}, err
	}
	hints.HostID = hostID

	att, err := chatgpt.NewAttempt(clientID)
	if err != nil {
		return Authorization{}, err
	}
	if _, err := s.store.PurgeChatGPTAuthAttempts(ctx, s.stamp(now)); err != nil {
		return Authorization{}, err
	}
	expires := now.Add(attemptTTL)
	if err := s.store.CreateChatGPTAuthAttempt(ctx, storage.ChatGPTAuthAttempt{
		StateHash:    stateHash(att.State),
		OwnerUserID:  owner,
		Nonce:        att.Nonce,
		CodeVerifier: att.CodeVerifier,
		ClientID:     att.ClientID,
		CreatedAt:    s.stamp(now),
		ExpiresAt:    s.stamp(expires),
	}, maxPendingAttempts); err != nil {
		if errors.Is(err, storage.ErrChatGPTAttemptLimit) {
			return Authorization{}, ErrRateLimited
		}
		return Authorization{}, err
	}
	u, err := s.provider.AuthURL(ctx, att, hints)
	if err != nil {
		return Authorization{}, providerError(err)
	}
	s.audit(ctx, owner, actor, "chatgpt_connection.authorize", "success", "{}")
	return Authorization{URL: u, RedirectURI: s.redirectURI, ExpiresAt: s.stamp(expires)}, nil
}

// Callback completes a sign-in from the pasted callback URL. The attempt is
// consumed atomically before the provider is contacted, so a replay or a retry
// after any failure needs a new sign-in. On success the connection is stored
// with the verified account and the credentials in one encrypted secret.
func (s *Service) Callback(ctx context.Context, owner, actor, raw string) (Connection, error) {
	cb, err := chatgpt.ParseCallbackURL(raw, s.redirectURI)
	if errors.Is(err, chatgpt.ErrAccessDenied) {
		// The user refused. Spend the attempt for this state, if any, so it
		// cannot be used later, then stop.
		// A cancelled waiter skips the spend. The attempt then expires on its
		// own TTL, and nothing else is changed.
		if unlock, ok := s.locks.lock(ctx, owner); ok {
			if cb.State != "" {
				_, _ = s.store.ConsumeChatGPTAuthAttempt(ctx, stateHash(cb.State), owner, s.stamp(s.now()))
			}
			unlock()
		}
		s.auditFailed(ctx, owner, actor, reasonInvalidCallback)
		return Connection{}, ErrInvalidCallback
	}
	if errors.Is(err, chatgpt.ErrInvalidCallback) {
		s.auditFailed(ctx, owner, actor, reasonInvalidCallback)
		return Connection{}, ErrInvalidCallback
	}
	if err != nil {
		return Connection{}, err
	}

	unlock, ok := s.locks.lock(ctx, owner)
	if !ok {
		return Connection{}, ErrUnavailable
	}
	defer unlock()
	conn, reason, err := s.completeSignIn(ctx, owner, actor, cb)
	if err != nil {
		if reason != "" {
			s.auditFailed(ctx, owner, actor, reason)
		}
		return Connection{}, err
	}
	return conn, nil
}

// completeSignIn runs under the owner lock. It returns a reason code for the
// audit trail when the sign-in fails.
func (s *Service) completeSignIn(ctx context.Context, owner, actor string, cb chatgpt.Callback) (Connection, string, error) {
	now := s.now()
	att, err := s.store.ConsumeChatGPTAuthAttempt(ctx, stateHash(cb.State), owner, s.stamp(now))
	if errors.Is(err, storage.ErrNotFound) {
		return Connection{}, reasonInvalidCallback, ErrInvalidCallback
	}
	if err != nil {
		return Connection{}, "", err
	}

	saved, err := s.store.GetChatGPTConnection(ctx, owner)
	hasSaved := err == nil
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return Connection{}, "", err
	}

	// The client that must answer. A first registration takes it from the
	// callback, which is required. A reauthorization uses the saved client, and
	// a callback that names a different one is refused before any exchange.
	issued := att.ClientID
	if att.ClientID == chatgpt.DynamicClientID {
		if cb.ClientID == "" {
			return Connection{}, reasonInvalidCallback, ErrInvalidCallback
		}
		issued = cb.ClientID
	} else if cb.ClientID != "" && cb.ClientID != att.ClientID {
		return Connection{}, reasonInvalidCallback, ErrInvalidCallback
	}

	toks, ident, err := s.provider.Exchange(ctx, chatgpt.Attempt{
		State: cb.State, Nonce: att.Nonce, CodeVerifier: att.CodeVerifier, ClientID: att.ClientID,
	}, issued, cb.Code)
	if err != nil {
		mapped := providerError(err)
		if errors.Is(mapped, ErrInvalidCallback) {
			return Connection{}, reasonInvalidCallback, mapped
		}
		if errors.Is(mapped, ErrMisconfigured) && s.logger != nil {
			// Logged once per sign-in attempt, with no provider text or code.
			s.logger.Error("chatgpt sign-in rejected the installation's client; check the ChatGPT sign-in configuration", "owner", owner)
		}
		return Connection{}, reasonUnavailable, mapped
	}

	// A returning account must be the same account. A different one is refused
	// and the saved credentials are left as they are.
	if hasSaved && saved.Subject != "" && saved.Subject != ident.Subject {
		// The grant just issued for the other account is revoked, best effort,
		// so a refused sign-in leaves nothing live at the provider.
		_ = s.provider.Revoke(ctx, issued, toks.RefreshToken)
		return Connection{}, reasonConflict, ErrConflict
	}

	row := storage.ChatGPTConnection{
		OwnerUserID: owner, ClientID: issued, Subject: ident.Subject, Email: ident.Email,
		Scopes: strings.Join(toks.Scopes, " "), ConnectedAt: s.stamp(now), UpdatedAt: s.stamp(now),
	}
	if !chatgpt.HasPlanUsage(toks.Scopes) {
		// Plan usage needs the granted scope. The account is identified, but no
		// credential is kept. The unused grant is revoked at the provider.
		_ = s.provider.Revoke(ctx, issued, toks.RefreshToken)
		row.Status = storage.ChatGPTStatusPlanUsageDisabled
		if err := s.replaceRow(ctx, saved, hasSaved, row, actor, "success", `{"plan_usage":"disabled"}`); err != nil {
			return Connection{}, "", err
		}
		return viewOf(row), "", nil
	}

	credID, err := s.putCredentials(ctx, owner, toks)
	if err != nil {
		return Connection{}, reasonUnavailable, providerStorageError(err)
	}
	row.Status = storage.ChatGPTStatusConnected
	row.CredentialsSecretID = credID
	row.AccessExpiresAt = s.stamp(toks.ExpiresAt)
	if err := s.replaceRow(ctx, saved, hasSaved, row, actor, "success", "{}"); err != nil {
		// The row did not change, so the new credential is unreferenced.
		_ = s.sec.Delete(ctx, owner, credID)
		return Connection{}, "", err
	}
	return viewOf(row), "", nil
}

// replaceRow stores the new connection row with its audit event and then drops
// the superseded credential secret. The secret is removed after the row no
// longer references it, so the foreign key is never violated.
func (s *Service) replaceRow(ctx context.Context, saved storage.ChatGPTConnection, hasSaved bool, row storage.ChatGPTConnection, actor, outcome, detail string) error {
	audit := storage.AuditEvent{
		OccurredAt: row.UpdatedAt, ActorUserID: row.OwnerUserID, ActorRole: actor, TargetUserID: row.OwnerUserID,
		Action: "chatgpt_connection.connect", ResourceType: "chatgpt_connection", ResourceID: row.OwnerUserID,
		Outcome: outcome, DetailJSON: detail,
	}
	if err := s.store.UpsertChatGPTConnection(ctx, row, &audit); err != nil {
		return err
	}
	if hasSaved && saved.CredentialsSecretID != "" && saved.CredentialsSecretID != row.CredentialsSecretID {
		if err := s.sec.Delete(ctx, row.OwnerUserID, saved.CredentialsSecretID); err != nil && s.logger != nil {
			s.logger.Warn("superseded chatgpt credential could not be removed", "owner", row.OwnerUserID)
		}
	}
	return nil
}

// auditFailed records a failed sign-in with a fixed reason.
func (s *Service) auditFailed(ctx context.Context, owner, actor, reason string) {
	s.audit(ctx, owner, actor, "chatgpt_connection.connect", "failed", fmt.Sprintf(`{"reason":%q}`, reason))
}

// providerError maps a protocol error to the service's sentinels. Provider text
// is never carried through.
func providerError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, chatgpt.ErrInvalidGrant), errors.Is(err, chatgpt.ErrTokenInvalid),
		errors.Is(err, chatgpt.ErrInvalidCallback), errors.Is(err, chatgpt.ErrAccessDenied):
		return ErrInvalidCallback
	case errors.Is(err, chatgpt.ErrInvalidClient):
		// The provider rejected this installation's client. A server fault.
		return ErrMisconfigured
	case errors.Is(err, chatgpt.ErrUnavailable):
		return ErrUnavailable
	}
	return ErrUnavailable
}

// providerStorageError maps a credential store failure. The store is local, so
// the message names the server's key setup, not ChatGPT. A missing master key or
// an unreadable store both land here.
func providerStorageError(err error) error {
	return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
}

// expiry reports whether an access token expiring at raw is still usable with
// the refresh skew applied at now.
func expiry(raw string, now time.Time) bool {
	t, err := time.Parse(storage.TimeLayout, raw)
	if err != nil {
		return false
	}
	return t.After(now.Add(refreshSkew))
}
