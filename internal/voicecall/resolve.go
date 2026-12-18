// Package voicecall wires one AI call path end to end: an owner's AI profile,
// its encrypted API key, the protocol dialer, the voice engine and the Telnyx
// media bridge. It is the only place these layers meet; each stays independent
// of the others.
package voicecall

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// ErrNoAPIKey reports an AI profile that has no ai_api_key secret bound. A
// call is never started without a key, and a key is never sent in clear.
var ErrNoAPIKey = errors.New("voicecall: ai profile has no api key")

// ChatGPT failure classes. A chatgpt profile has no key to fall back to, so
// each of these fails the call setup the way a missing key does.
var (
	// ErrChatGPTNotConnected reports an owner with no ChatGPT sign-in at all:
	// never connected, or disconnected.
	ErrChatGPTNotConnected = errors.New("voicecall: chatgpt is not connected")
	// ErrChatGPTReauthRequired reports a ChatGPT sign-in that can no longer be
	// used: saved credentials that failed, or a sign-in without plan usage
	// (plan_usage_disabled). The owner must sign in again.
	ErrChatGPTReauthRequired = errors.New("voicecall: chatgpt sign-in must be repeated")
	// ErrChatGPTUnavailable reports a token refresh that failed for a reason
	// other than the credentials. The credentials are kept.
	ErrChatGPTUnavailable = errors.New("voicecall: chatgpt is unavailable")
)

// ChatGPTTokens returns a usable ChatGPT access token for the owner, refreshing
// it first when it is near expiry. It returns one of the ErrChatGPT sentinels
// when no token can be used.
type ChatGPTTokens interface {
	AccessToken(ctx context.Context, owner string) (string, error)
}

// ProfileStore loads an AI profile for its owner, and resolves a profile the
// user may use through a grant. The grant path returns only a profile whose
// owner is an active admin and whose grantee is active, right now.
type ProfileStore interface {
	GetAIProfile(ctx context.Context, ownerUserID, id string) (storage.AIProfile, error)
	ResolveUsableAIProfile(ctx context.Context, userID, profileID string) (storage.UsableAIProfile, error)
}

// SecretResolver returns the plaintext of an owner's secret for one purpose.
type SecretResolver interface {
	Resolve(ctx context.Context, owner, id, purpose string) ([]byte, error)
}

// PrivateEndpointStore reads the private endpoint setting and the user records
// that decide whether the operator's private-network allowlist applies. Both
// reads happen on every resolve, so a change takes effect for the next call.
type PrivateEndpointStore interface {
	GetAIEndpointPolicy(ctx context.Context) (storage.AIEndpointPolicy, error)
	GetUserByID(ctx context.Context, id string) (storage.User, error)
}

// Resolver maps (call owner, profile id) to a realtime.Profile. The API key is
// taken from the profile owner's ai_api_key secret, never from the caller's.
// Protocol is carried through unchanged; the resolver never picks a protocol
// itself.
type Resolver struct {
	profiles ProfileStore
	secrets  SecretResolver
	format   audio.Format
	policy   realtime.EndpointPolicy
	// private is nil when no setting store is wired. The configured policy then
	// applies unchanged, as it did before per-owner rules existed.
	private PrivateEndpointStore
	// chatgpt supplies the owner's ChatGPT access token for chatgpt profiles.
	// nil means ChatGPT is not configured, so every chatgpt profile is refused.
	chatgpt ChatGPTTokens
}

// NewResolver builds a resolver. format is the provider wire format. policy
// governs which resolved addresses provider dials may reach; the default
// policy refuses private and link-local addresses, so an owner cannot point a
// profile at an internal host. The HTTP client is built here from the policy,
// so an unchecked client cannot be injected. policy.AllowPrivate and
// policy.AllowPrefixes are the operator's outer bound. The per-profile rule in
// Resolve can narrow them but never widen them.
func NewResolver(profiles ProfileStore, sec SecretResolver, format audio.Format, policy realtime.EndpointPolicy) (*Resolver, error) {
	if profiles == nil || sec == nil {
		return nil, errors.New("voicecall: resolver requires profile and secret stores")
	}
	if err := format.Validate(); err != nil {
		return nil, err
	}
	return &Resolver{profiles: profiles, secrets: sec, format: format, policy: policy}, nil
}

// WithPrivateEndpointStore sets the store that decides, per profile owner,
// whether the private allowlist applies. Without it the allowlist never applies.
func (r *Resolver) WithPrivateEndpointStore(p PrivateEndpointStore) *Resolver {
	r.private = p
	return r
}

// WithChatGPT sets the source of ChatGPT access tokens for chatgpt profiles.
func (r *Resolver) WithChatGPT(t ChatGPTTokens) *Resolver {
	r.chatgpt = t
	return r
}

// Resolve returns the provider profile for callerID's use of AI profile
// profileID. The caller may use the owner's own profile, or a profile granted to
// them. A profile the caller cannot use is storage.ErrAIProfileNotFound. The key
// is the profile owner's, so a grantee never receives a key of their own or a
// key of an unrelated owner. ErrNoAPIKey is returned when no key is bound.
//
// A chatgpt profile is the owner's alone. Its bearer is the owner's ChatGPT
// access token, and a caller other than the owner gets not found. There is no
// API key fallback and no model substitution.
func (r *Resolver) Resolve(ctx context.Context, callerID, profileID string) (realtime.Profile, error) {
	p, ownerID, err := r.lookup(ctx, callerID, profileID)
	if err != nil {
		return realtime.Profile{}, err
	}
	var key []byte
	if p.CredentialSource == storage.AICredentialChatGPT {
		if callerID != ownerID {
			return realtime.Profile{}, storage.ErrAIProfileNotFound
		}
		key, err = r.chatGPTToken(ctx, ownerID)
		if err != nil {
			return realtime.Profile{}, err
		}
	} else {
		key, err = r.apiKey(ctx, ownerID, p)
		if err != nil {
			return realtime.Profile{}, err
		}
	}
	policy, err := r.endpointPolicy(ctx, ownerID)
	if err != nil {
		return realtime.Profile{}, err
	}
	// The handshake bound is the profile's own. The client gets the same bound,
	// so the dial, the upgrade and the socket all stop at one deadline.
	timeout := time.Duration(p.HandshakeTimeoutSeconds) * time.Second
	if p.HandshakeTimeoutSeconds == 0 {
		timeout = realtime.HandshakeTimeout
	}
	return realtime.Profile{
		Protocol:         realtime.Protocol(p.Protocol),
		Endpoint:         p.EndpointURL,
		APIKey:           string(key),
		Model:            p.Model,
		Voice:            p.Voice,
		Instructions:     p.Instructions,
		Headers:          p.Headers,
		Format:           r.format,
		HTTPClient:       policy.HTTPClientWithTimeout(timeout),
		HandshakeTimeout: timeout,
	}, nil
}

// apiKey returns the owner's API key for an api_key profile. A profile with no
// key bound, or with a key that no longer exists, reports ErrNoAPIKey.
func (r *Resolver) apiKey(ctx context.Context, ownerID string, p storage.AIProfile) ([]byte, error) {
	if p.APISecretID == "" {
		return nil, ErrNoAPIKey
	}
	key, err := r.secrets.Resolve(ctx, ownerID, p.APISecretID, secrets.PurposeAIAPIKey)
	if err != nil {
		if errors.Is(err, secrets.ErrNotFound) {
			return nil, ErrNoAPIKey
		}
		return nil, fmt.Errorf("voicecall: resolve api key: %w", err)
	}
	return key, nil
}

// chatGPTToken returns the owner's ChatGPT access token. Without a token source
// the profile cannot be used, so the call fails setup with the same class as
// any other missing credential.
func (r *Resolver) chatGPTToken(ctx context.Context, ownerID string) ([]byte, error) {
	if r.chatgpt == nil {
		return nil, ErrChatGPTNotConnected
	}
	tok, err := r.chatgpt.AccessToken(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if tok == "" {
		return nil, ErrChatGPTNotConnected
	}
	return []byte(tok), nil
}

// lookup finds the profile the caller may use. The caller's own profile is
// tried first, so an owner resolves exactly as before. A grant is the fallback.
// It returns the profile and its owner id.
func (r *Resolver) lookup(ctx context.Context, callerID, profileID string) (storage.AIProfile, string, error) {
	own, err := r.profiles.GetAIProfile(ctx, callerID, profileID)
	if err == nil {
		return own, callerID, nil
	}
	if !errors.Is(err, storage.ErrAIProfileNotFound) {
		return storage.AIProfile{}, "", err
	}
	granted, err := r.profiles.ResolveUsableAIProfile(ctx, callerID, profileID)
	if errors.Is(err, storage.ErrAIProfileUnusable) {
		return storage.AIProfile{}, "", storage.ErrAIProfileNotFound
	}
	if err != nil {
		return storage.AIProfile{}, "", err
	}
	return granted.AIProfile, granted.OwnerUserID, nil
}

// endpointPolicy returns the dial policy for a profile owned by ownerID. The
// operator's private allowlist applies only when the owner is an active admin,
// or the installation setting is all_users. Otherwise the policy is public-only:
// the zero EndpointPolicy, which refuses every private range. The setting and the
// owner's role are read fresh on each call. With no setting store wired, the
// configured policy applies unchanged.
func (r *Resolver) endpointPolicy(ctx context.Context, ownerID string) (realtime.EndpointPolicy, error) {
	if r.private == nil {
		return r.policy, nil
	}
	setting, err := r.private.GetAIEndpointPolicy(ctx)
	if err != nil {
		return realtime.EndpointPolicy{}, fmt.Errorf("voicecall: read endpoint policy: %w", err)
	}
	if setting.Access == storage.AIPrivateAccessAllUsers {
		return r.policy, nil
	}
	owner, err := r.private.GetUserByID(ctx, ownerID)
	if err != nil {
		return realtime.EndpointPolicy{}, fmt.Errorf("voicecall: read profile owner: %w", err)
	}
	if owner.Role == "admin" && owner.Active {
		return r.policy, nil
	}
	return realtime.EndpointPolicy{}, nil
}
