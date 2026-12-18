package aiprofile

import (
	"context"
	"errors"

	"github.com/CallHarborMCP/callharbor/internal/aivalidate"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// resolverAdapter maps the call path's resolver errors onto the sentinels the
// validation package understands. The validation package never sees storage or
// secrets types.
type resolverAdapter struct {
	inner interface {
		Resolve(ctx context.Context, ownerUserID, profileID string) (realtime.Profile, error)
	}
}

func (a resolverAdapter) Resolve(ctx context.Context, owner, id string) (realtime.Profile, error) {
	prof, err := a.inner.Resolve(ctx, owner, id)
	switch {
	case err == nil:
		return prof, nil
	case errors.Is(err, storage.ErrAIProfileNotFound):
		return realtime.Profile{}, aivalidate.ErrNotFound
	case errors.Is(err, voicecall.ErrNoAPIKey), errors.Is(err, secrets.ErrNotFound):
		return realtime.Profile{}, aivalidate.ErrNoAPIKey
	case errors.Is(err, voicecall.ErrChatGPTNotConnected):
		return realtime.Profile{}, aivalidate.ErrChatGPTNotConnected
	case errors.Is(err, voicecall.ErrChatGPTReauthRequired):
		return realtime.Profile{}, aivalidate.ErrChatGPTReauthRequired
	case errors.Is(err, voicecall.ErrChatGPTUnavailable):
		return realtime.Profile{}, aivalidate.ErrChatGPTUnavailable
	case errors.Is(err, secrets.ErrNoMasterKey):
		return realtime.Profile{}, aivalidate.ErrSecretsUnavailable
	default:
		return realtime.Profile{}, aivalidate.ErrSecretsUnavailable
	}
}

// ProbeFor builds the connectivity probe over the call path's resolver and the
// production dialers.
func ProbeFor(resolver interface {
	Resolve(ctx context.Context, ownerUserID, profileID string) (realtime.Profile, error)
}, dialers realtime.Dialers) Validator {
	return aivalidate.NewProbe(resolverAdapter{inner: resolver}, dialers)
}
