package oidclogin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/zitadel/oidc/v3/pkg/client/rp"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"golang.org/x/oauth2"
)

// discoveryTimeout bounds every call to an identity provider. A slow or
// hostile provider cannot hold a sign-in request open for longer than this.
const discoveryTimeout = 10 * time.Second

var (
	// ErrUnknownProvider means no provider with that id is configured.
	ErrUnknownProvider = errors.New("unknown identity provider")
	// ErrUnavailable means the provider could not be reached or its discovery
	// document could not be loaded. A later call retries discovery.
	ErrUnavailable = errors.New("identity provider is unavailable")
	// ErrProviderRejected means the token endpoint refused the code.
	ErrProviderRejected = errors.New("identity provider rejected the authorization code")
	// ErrTokenInvalid means the ID token failed verification: signature,
	// issuer, audience, expiry, nonce or subject.
	ErrTokenInvalid = errors.New("identity token is invalid")
)

type nonceKey struct{}

// WithExpectedNonce returns a context whose nonce the ID token must echo. The
// relying party is shared by all requests, so the per-flow nonce travels in the
// context instead of being fixed at construction.
func WithExpectedNonce(ctx context.Context, nonce string) context.Context {
	return context.WithValue(ctx, nonceKey{}, nonce)
}

func expectedNonce(ctx context.Context) string {
	n, _ := ctx.Value(nonceKey{}).(string)
	return n
}

// Attempt is the secret material of one authorization request. The state
// value goes to the browser inside the authorization URL. The server keeps only
// its hash, plus the nonce and PKCE verifier, which never leave the server.
type Attempt struct {
	State        string
	Nonce        string
	CodeVerifier string
}

// NewAttempt draws fresh random state, nonce and PKCE verifier.
func NewAttempt() (Attempt, error) {
	state, err := randomString(32)
	if err != nil {
		return Attempt{}, err
	}
	nonce, err := randomString(32)
	if err != nil {
		return Attempt{}, err
	}
	return Attempt{State: state, Nonce: nonce, CodeVerifier: oauth2.GenerateVerifier()}, nil
}

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Identity is the verified subject of an ID token, with the profile claims
// used only to suggest a username for signup. Only Issuer and Subject identify
// the account.
type Identity struct {
	Issuer            string
	Subject           string
	Email             string
	EmailVerified     bool
	PreferredUsername string
	Name              string
}

// Registry holds the configured providers and a lazily discovered relying
// party for each. Discovery is not done at startup: an unreachable provider
// must not stop local sign-in from starting.
type Registry struct {
	order   []Provider
	entries map[string]*relyingEntry
	client  *http.Client
}

type relyingEntry struct {
	provider Provider
	mu       sync.Mutex
	rp       rp.RelyingParty
}

// NewRegistry builds a registry for providers. A nil client gets the bounded
// default.
func NewRegistry(providers []Provider, client *http.Client) *Registry {
	if client == nil {
		client = &http.Client{Timeout: discoveryTimeout}
	}
	r := &Registry{entries: make(map[string]*relyingEntry, len(providers)), client: client}
	for _, p := range providers {
		r.order = append(r.order, p)
		r.entries[p.ID] = &relyingEntry{provider: p}
	}
	return r
}

// List returns the providers in configuration order. The secret is included
// in the copy, so callers must not expose the struct itself.
func (r *Registry) List() []Provider {
	return append([]Provider(nil), r.order...)
}

// Provider returns the provider with id.
func (r *Registry) Provider(id string) (Provider, bool) {
	e, ok := r.entries[id]
	if !ok {
		return Provider{}, false
	}
	return e.provider, true
}

// relying returns the provider's relying party, discovering it on first use.
// A success is cached. A failure is returned, and the next call tries again.
func (r *Registry) relying(ctx context.Context, id string) (rp.RelyingParty, Provider, error) {
	e, ok := r.entries[id]
	if !ok {
		return nil, Provider{}, ErrUnknownProvider
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rp != nil {
		return e.rp, e.provider, nil
	}
	p := e.provider
	relying, err := rp.NewRelyingPartyOIDC(ctx, p.Issuer, p.ClientID, p.ClientSecret, p.RedirectURI, p.Scopes,
		rp.WithHTTPClient(r.client),
		rp.WithVerifierOpts(rp.WithNonce(expectedNonce)),
	)
	if err != nil {
		return nil, p, fmt.Errorf("%w: discovery for %s: %s", ErrUnavailable, p.ID, classifyTransport(err))
	}
	e.rp = relying
	return relying, p, nil
}

// AuthURL builds the authorization request for provider id. The state, nonce
// and PKCE challenge (S256) are all included.
func (r *Registry) AuthURL(ctx context.Context, id string, a Attempt) (string, error) {
	relying, _, err := r.relying(ctx, id)
	if err != nil {
		return "", err
	}
	nonce := oauth2.SetAuthURLParam("nonce", a.Nonce)
	return rp.AuthURL(a.State, relying,
		rp.WithCodeChallenge(oauth2.S256ChallengeFromVerifier(a.CodeVerifier)),
		func() []oauth2.AuthCodeOption { return []oauth2.AuthCodeOption{nonce} },
	), nil
}

// Exchange trades an authorization code for tokens and verifies the ID token.
// The library checks signature, issuer, audience, authorized party, expiry,
// issued-at and nonce. Exchange also requires the issuer to match the
// configured one and a non-empty subject.
func (r *Registry) Exchange(ctx context.Context, id, code string, a Attempt) (Identity, error) {
	relying, p, err := r.relying(ctx, id)
	if err != nil {
		return Identity{}, err
	}
	ctx = WithExpectedNonce(ctx, a.Nonce)
	tokens, err := rp.CodeExchange[*oidc.IDTokenClaims](ctx, code, relying, rp.WithCodeVerifier(a.CodeVerifier))
	if err != nil {
		return Identity{}, classifyExchangeError(err)
	}
	if tokens == nil || tokens.IDTokenClaims == nil {
		return Identity{}, ErrTokenInvalid
	}
	c := tokens.IDTokenClaims
	if c.Issuer != p.Issuer || c.Subject == "" {
		return Identity{}, ErrTokenInvalid
	}
	return Identity{
		Issuer:            p.Issuer,
		Subject:           c.Subject,
		Email:             c.Email,
		EmailVerified:     bool(c.EmailVerified),
		PreferredUsername: c.PreferredUsername,
		Name:              c.Name,
	}, nil
}

// CallbackIssuerOK checks the RFC 9207 `iss` callback parameter. An absent
// parameter is allowed, because not every provider sends it. A present one must
// equal the configured issuer exactly.
func CallbackIssuerOK(p Provider, presented string) bool {
	return presented == "" || presented == p.Issuer
}

func classifyExchangeError(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		return fmt.Errorf("%w", ErrProviderRejected)
	}
	if errors.Is(err, rp.ErrMissingIDToken) {
		return ErrTokenInvalid
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%w: %s", ErrUnavailable, classifyTransport(err))
	}
	return ErrTokenInvalid
}

// classifyTransport names the failure without echoing the provider's text.
// Provider text can be large or attacker-chosen, and it must not reach logs
// or the browser.
func classifyTransport(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		if errors.Is(err, context.DeadlineExceeded) {
			return "timeout"
		}
		return "network error"
	}
	return "invalid discovery document"
}
