package chatgptconn

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// AccessToken returns a usable access token for owner, refreshing it first when
// it expires within refreshSkew. Refreshes for one owner are serialized, and the
// state is read again after the lock is taken, so a second caller reuses the
// token the first refresh stored instead of spending the rotated refresh token
// again.
//
// It returns voicecall's ChatGPT sentinels, so the resolver can classify a
// failure without importing this package.
func (s *Service) AccessToken(ctx context.Context, owner string) (string, error) {
	now := s.now()
	if tok, ok, err := s.usableToken(ctx, owner, now, false); err != nil || ok {
		return tok, err
	}
	unlock := s.locks.lock(owner)
	defer unlock()
	// Re-read under the lock: another caller may have refreshed while this one
	// waited.
	now = s.now()
	if tok, ok, err := s.usableToken(ctx, owner, now, true); err != nil || ok {
		return tok, err
	}
	return s.refreshLocked(ctx, owner)
}

// usableToken returns the stored access token when the connection is connected
// and the token is not near expiry. ok is false when a refresh is needed. A
// connection that is not connected returns the matching sentinel.
//
// Every state transition (to reauth_required) is written only when locked is
// true, i.e. while the caller holds the owner lock. When locked is false and a
// transition is needed, usableToken returns ok=false with no error, so the
// caller takes the lock and repeats the check. A refresh in flight can then
// never interleave with the transition.
func (s *Service) usableToken(ctx context.Context, owner string, now time.Time, locked bool) (string, bool, error) {
	c, err := s.store.GetChatGPTConnection(ctx, owner)
	if errors.Is(err, storage.ErrNotFound) {
		return "", false, voicecall.ErrChatGPTNotConnected
	}
	if err != nil {
		return "", false, err
	}
	switch c.Status {
	case storage.ChatGPTStatusConnected:
	case storage.ChatGPTStatusReauthRequired, storage.ChatGPTStatusPlanUsageDisabled:
		// Both need the owner to sign in again (plan usage must be approved).
		// The contract maps them to chatgpt_reauth_required, not not_connected.
		return "", false, voicecall.ErrChatGPTReauthRequired
	default:
		return "", false, voicecall.ErrChatGPTNotConnected
	}
	if !chatgpt.HasPlanUsage(splitScopes(c.Scopes)) {
		if !locked {
			return "", false, nil
		}
		return "", false, s.reauthRequired(ctx, owner, c)
	}
	if !expiry(c.AccessExpiresAt, now) {
		return "", false, nil
	}
	cred, err := s.readCredentials(ctx, owner, c.CredentialsSecretID)
	switch {
	case errors.Is(err, secrets.ErrNoMasterKey):
		// A local key-configuration fault. The saved sign-in may be fine, so the
		// status is left as it is and the call is retried once the key is set.
		return "", false, voicecall.ErrChatGPTUnavailable
	case err != nil, cred.AccessToken == "":
		// The credential is missing, undecodable or not decryptable. It cannot
		// be used, so the owner must sign in again.
		if !locked {
			return "", false, nil
		}
		return "", false, s.reauthRequired(ctx, owner, c)
	}
	return cred.AccessToken, true, nil
}

// refreshLocked performs one refresh. The caller holds the owner lock.
func (s *Service) refreshLocked(ctx context.Context, owner string) (string, error) {
	c, err := s.store.GetChatGPTConnection(ctx, owner)
	if err != nil {
		return "", voicecall.ErrChatGPTNotConnected
	}
	cred, err := s.readCredentials(ctx, owner, c.CredentialsSecretID)
	if errors.Is(err, secrets.ErrNoMasterKey) {
		// A local key-configuration fault. Nothing is refreshed, the status is
		// left as it is, and the call is retried once the key is set.
		return "", voicecall.ErrChatGPTUnavailable
	}
	if err != nil || cred.RefreshToken == "" {
		return "", s.reauthRequired(ctx, owner, c)
	}
	toks, err := s.provider.Refresh(ctx, c.ClientID, cred.RefreshToken)
	switch {
	case errors.Is(err, chatgpt.ErrReauthRequired):
		return "", s.reauthRequired(ctx, owner, c)
	case errors.Is(err, chatgpt.ErrInvalidClient):
		// A configuration fault. The credentials are kept, because they may be
		// fine once the client is corrected. The resolver sees the transient
		// sentinel, since the owner cannot fix it, and the log names the fault.
		if s.logger != nil {
			s.logger.Error("chatgpt token refresh rejected the installation's client; check the ChatGPT sign-in configuration", "owner", owner)
		}
		return "", voicecall.ErrChatGPTUnavailable
	case err != nil:
		// Transient. The rotated token was not issued, so the saved one stays.
		return "", voicecall.ErrChatGPTUnavailable
	}
	if err := s.storeRefreshed(ctx, owner, c, toks); err != nil {
		return "", voicecall.ErrChatGPTUnavailable
	}
	return toks.AccessToken, nil
}

// storeRefreshed replaces the access token, refresh token and expiry together.
// The rotated refresh token is written in place, so the connection keeps the
// same secret id and the foreign key is unaffected.
func (s *Service) storeRefreshed(ctx context.Context, owner string, c storage.ChatGPTConnection, toks chatgpt.Tokens) error {
	plain, err := encodeCredentials(toks)
	if err != nil {
		return err
	}
	if err := s.sec.Replace(ctx, owner, c.CredentialsSecretID, secrets.PurposeChatGPTCredentials, plain); err != nil {
		return err
	}
	c.AccessExpiresAt = s.stamp(toks.ExpiresAt)
	c.UpdatedAt = s.stamp(s.now())
	return s.store.UpsertChatGPTConnection(ctx, c, nil)
}

// reauthRequired marks the connection as needing sign-in again. The row drops its
// reference to the credential first, and only then is the secret deleted, so no
// stale refresh token is kept and the foreign key is never violated.
func (s *Service) reauthRequired(ctx context.Context, owner string, c storage.ChatGPTConnection) error {
	oldSecret := c.CredentialsSecretID
	c.Status = storage.ChatGPTStatusReauthRequired
	c.CredentialsSecretID = ""
	c.AccessExpiresAt = ""
	c.UpdatedAt = s.stamp(s.now())
	if err := s.store.UpsertChatGPTConnection(ctx, c, nil); err != nil {
		return voicecall.ErrChatGPTUnavailable
	}
	if oldSecret != "" {
		_ = s.sec.Delete(ctx, owner, oldSecret)
	}
	// The transition is audited with a fixed detail. No token, provider text
	// or identity is written. The actor is the system, because the change is
	// made by a token use, not by an owner request.
	s.audit(ctx, owner, "system", "chatgpt_connection.reauth_required", "success", "{}")
	return voicecall.ErrChatGPTReauthRequired
}

// splitScopes returns the stored space-separated scope list.
func splitScopes(s string) []string {
	return strings.Fields(s)
}

// encodeCredentials is the plaintext of a credential secret for toks.
func encodeCredentials(t chatgpt.Tokens) ([]byte, error) {
	return json.Marshal(credentials{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, IDToken: t.IDToken}) // #nosec G117 -- plaintext sealed by secrets.Service (AES-GCM); never logged or returned
}
