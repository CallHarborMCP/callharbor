package chatgptconn

import (
	"context"
	"errors"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Remote revocation outcomes reported to the caller.
const (
	RevocationConfirmed   = "confirmed"
	RevocationUnconfirmed = "unconfirmed"
	RevocationNotNeeded   = "not_needed"
)

// Disconnect signs the owner out. The refresh token is revoked at the provider
// with one immediate retry on a transient failure. There is no sleep, so the
// retry is deterministic. Local state is always cleared: the credential secret
// is deleted and the row moves to disconnected, keeping the issued client id,
// subject and email so a later sign-in can reauthorize. The id token is dropped,
// since it must not be used as a hint after sign-out.
//
// A connection that holds no refresh token has nothing to revoke, so the result
// is not_needed.
func (s *Service) Disconnect(ctx context.Context, owner, actor string) (Connection, string, error) {
	unlock := s.locks.lock(owner)
	defer unlock()

	c, err := s.store.GetChatGPTConnection(ctx, owner)
	if errors.Is(err, storage.ErrNotFound) {
		return Connection{Status: StatusNotConnected}, RevocationNotNeeded, nil
	}
	if err != nil {
		return Connection{}, "", err
	}

	remote := RevocationNotNeeded
	if c.CredentialsSecretID != "" && c.ClientID != "" {
		if cred, err := s.readCredentials(ctx, owner, c.CredentialsSecretID); err == nil && cred.RefreshToken != "" {
			remote = s.revokeRemote(ctx, c.ClientID, cred.RefreshToken)
		}
	}

	// Clear locally whatever the provider said. The row is written first, so it
	// never points at a deleted secret.
	oldSecret := c.CredentialsSecretID
	c.Status = storage.ChatGPTStatusDisconnected
	c.CredentialsSecretID = ""
	c.AccessExpiresAt = ""
	c.Scopes = ""
	c.UpdatedAt = s.stamp(s.now())
	audit := storage.AuditEvent{
		OccurredAt: c.UpdatedAt, ActorUserID: owner, ActorRole: actor, TargetUserID: owner,
		Action: "chatgpt_connection.disconnect", ResourceType: "chatgpt_connection", ResourceID: owner,
		Outcome: "success", DetailJSON: `{"remote_revocation":"` + remote + `"}`,
	}
	if err := s.store.UpsertChatGPTConnection(ctx, c, &audit); err != nil {
		return Connection{}, "", err
	}
	if oldSecret != "" {
		_ = s.sec.Delete(ctx, owner, oldSecret)
	}
	return viewOf(c), remote, nil
}

// revokeRemote revokes once, retrying a single time on a transient failure. A
// confirmed 200 and an invalid-client rejection are final. Anything else is
// reported as unconfirmed.
func (s *Service) revokeRemote(ctx context.Context, clientID, refresh string) string {
	err := s.provider.Revoke(ctx, clientID, refresh)
	if errors.Is(err, chatgpt.ErrUnavailable) {
		err = s.provider.Revoke(ctx, clientID, refresh)
	}
	if err == nil {
		return RevocationConfirmed
	}
	return RevocationUnconfirmed
}
