package chatgptconn

import (
	"context"
	"errors"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// ErrNotConnected and ErrReauthRequired are the two states in which the model
// catalog cannot be read. The handler reports both as a conflict.
var (
	ErrNotConnected   = errors.New("chatgptconn: chatgpt is not connected")
	ErrReauthRequired = errors.New("chatgptconn: chatgpt sign-in must be repeated")
)

// Model is one selectable model in the owner's ChatGPT catalog.
type Model struct {
	ID          string
	DisplayName string
}

// ModelList is a fresh fetch of the catalog. Voice support is not reported by
// the provider, so callers must treat it as unverified.
type ModelList struct {
	Models    []Model
	FetchedAt string
}

// refusedToken handles a provider 401 on the token that was just used. It takes
// the owner lock and re-reads the connection. If the credential that produced the
// 401 is still the stored one, the sign-in is dead and moves to reauth_required.
// If a refresh already replaced the credential, the stored token is newer than
// the one refused, so the caller gets a transient error and the next call uses
// the fresh token instead of forcing a sign-in.
func (s *Service) refusedToken(ctx context.Context, owner string, used storage.ChatGPTConnection) error {
	unlock, ok := s.locks.lock(ctx, owner)
	if !ok {
		return ErrUnavailable
	}
	defer unlock()
	c, err := s.store.GetChatGPTConnection(ctx, owner)
	if err != nil {
		return ErrNotConnected
	}
	if c.Status != storage.ChatGPTStatusConnected {
		return ErrReauthRequired
	}
	// A refresh rewrites the expiry (and the secret contents) while the secret id
	// stays the same. If the expiry moved, the token refused here was replaced
	// while this call was in flight, so the newer stored token is used next.
	if c.AccessExpiresAt != used.AccessExpiresAt || c.CredentialsSecretID != used.CredentialsSecretID {
		return ErrUnavailable
	}
	if err := s.reauthRequired(ctx, owner, c); !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		return ErrUnavailable
	}
	return ErrReauthRequired
}

// Models fetches the owner's model catalog. Each call is a fresh provider read,
// and the response size and time are bounded by the protocol client. The token
// is refreshed first when needed.
func (s *Service) Models(ctx context.Context, owner string) (ModelList, error) {
	// The row as it was before the token was obtained. If AccessToken refreshes
	// inside this call, the stored expiry moves, and refusedToken sees that under
	// the lock. Reading it after AccessToken would miss a refresh made there.
	used, err := s.store.GetChatGPTConnection(ctx, owner)
	if errors.Is(err, storage.ErrNotFound) {
		return ModelList{}, ErrNotConnected
	}
	if err != nil {
		return ModelList{}, ErrUnavailable
	}
	tok, err := s.AccessToken(ctx, owner)
	switch {
	case errors.Is(err, voicecall.ErrChatGPTNotConnected):
		return ModelList{}, ErrNotConnected
	case errors.Is(err, voicecall.ErrChatGPTReauthRequired):
		return ModelList{}, ErrReauthRequired
	case err != nil:
		return ModelList{}, ErrUnavailable
	}
	models, err := s.provider.ListModels(ctx, tok)
	switch {
	case errors.Is(err, chatgpt.ErrReauthRequired):
		// The provider refused the access token. The stored token is dead, so
		// the connection moves to reauth_required under the owner lock, and the
		// row is never left showing connected with an unusable token. If a
		// refresh replaced the token in the meantime, the next call uses it.
		return ModelList{}, s.refusedToken(ctx, owner, used)
	case err != nil:
		return ModelList{}, ErrUnavailable
	}
	out := make([]Model, 0, len(models))
	for _, m := range models {
		out = append(out, Model{ID: m.ID, DisplayName: m.DisplayName})
	}
	return ModelList{Models: out, FetchedAt: s.stamp(s.now())}, nil
}
