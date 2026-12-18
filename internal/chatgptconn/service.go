// Package chatgptconn owns one user's "Sign in with ChatGPT" connection: the
// paste-back sign-in, the encrypted credential secret, refresh, the model list
// and sign-out. It is the only writer of the chatgpt_connections row and of
// chatgpt_credentials secrets. The protocol itself lives in internal/chatgpt.
//
// Every operation for one owner runs under that owner's lock, so a refresh, a
// sign-in and a sign-out never interleave for the same account.
package chatgptconn

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Timing and capacity bounds.
const (
	// attemptTTL is how long a pasted callback may take to arrive.
	attemptTTL = 10 * time.Minute
	// maxPendingAttempts bounds unconsumed sign-ins per owner.
	maxPendingAttempts = 5
	// refreshSkew refreshes an access token that expires within this window.
	refreshSkew = 5 * time.Minute
	// credentialName prefixes the name of each credential secret. A short random
	// suffix keeps names unique when an older secret is still being removed.
	credentialName = "chatgpt-credentials-" // #nosec G101 -- a secret display-name prefix, not a credential
)

// Service-level failures. The handler maps each to one fixed API response.
var (
	// ErrInvalidCallback is a callback that cannot complete sign-in: malformed,
	// wrong redirect, unknown or spent state, denied, wrong client, or a token
	// that fails verification.
	ErrInvalidCallback = errors.New("chatgptconn: invalid callback")
	// ErrConflict is a sign-in for a different ChatGPT account than the saved one.
	ErrConflict = errors.New("chatgptconn: conflict")
	// ErrRateLimited is too many pending sign-ins for the owner.
	ErrRateLimited = errors.New("chatgptconn: too many pending sign-ins")
	// ErrUnavailable is a provider outage. Nothing is known to be wrong with the
	// user's account, so the owner can retry.
	ErrUnavailable = errors.New("chatgptconn: provider unavailable")
	// ErrMisconfigured is a server-side ChatGPT configuration fault: the provider
	// rejected this installation's client (invalid_client). The owner cannot fix
	// it, and the server log carries the detail. The HTTP layer answers 503 with
	// its own fixed message.
	ErrMisconfigured = errors.New("chatgptconn: chatgpt sign-in is misconfigured")
	// ErrStorageUnavailable is a local credential-store fault, such as no master
	// key. ChatGPT is not at fault, so the message names the server, not the
	// provider. The HTTP layer answers 503 with its own fixed message.
	ErrStorageUnavailable = errors.New("chatgptconn: credentials cannot be stored")
)

// Store is the repository the service needs. *storage.Store satisfies it.
type Store interface {
	GetChatGPTConnection(ctx context.Context, owner string) (storage.ChatGPTConnection, error)
	UpsertChatGPTConnection(ctx context.Context, c storage.ChatGPTConnection, audit *storage.AuditEvent) error
	CreateChatGPTAuthAttempt(ctx context.Context, a storage.ChatGPTAuthAttempt, maxPendingPerUser int) error
	ConsumeChatGPTAuthAttempt(ctx context.Context, stateHash, owner, now string) (storage.ChatGPTAuthAttempt, error)
	PurgeChatGPTAuthAttempts(ctx context.Context, now string) (int64, error)
	ChatGPTHostID(ctx context.Context, newID func() (string, error), now string) (string, error)
	InsertAudit(ctx context.Context, e storage.AuditEvent) error
}

// Secrets stores and resolves the encrypted credential secret. *secrets.Service
// satisfies it.
type Secrets interface {
	Put(ctx context.Context, owner, name, purpose string, plaintext []byte) (string, error)
	Replace(ctx context.Context, owner, id, purpose string, plaintext []byte) error
	Delete(ctx context.Context, owner, id string) error
	Resolve(ctx context.Context, owner, id, purpose string) ([]byte, error)
}

// Provider is the sign-in protocol client. *chatgpt.Client satisfies it.
type Provider interface {
	AuthURL(ctx context.Context, a chatgpt.Attempt, o chatgpt.AuthOptions) (string, error)
	Exchange(ctx context.Context, a chatgpt.Attempt, issuedClientID, code string) (chatgpt.Tokens, chatgpt.Identity, error)
	Refresh(ctx context.Context, issuedClientID, refreshToken string) (chatgpt.Tokens, error)
	Revoke(ctx context.Context, issuedClientID, refreshToken string) error
	ListModels(ctx context.Context, accessToken string) ([]chatgpt.Model, error)
}

// Config wires a Service. Zero Now means time.Now and nil Logger logs nothing.
type Config struct {
	Store       Store
	Secrets     Secrets
	Provider    Provider
	RedirectURI string
	Now         func() time.Time
	Logger      *slog.Logger
}

// Service runs the ChatGPT connection lifecycle. It is safe for concurrent use.
type Service struct {
	store       Store
	sec         Secrets
	provider    Provider
	redirectURI string
	now         func() time.Time
	logger      *slog.Logger
	locks       ownerLocks
}

// New builds a Service. Every dependency is required.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Secrets == nil || cfg.Provider == nil {
		return nil, errors.New("chatgptconn: store, secrets and provider are required")
	}
	if cfg.RedirectURI == "" {
		return nil, errors.New("chatgptconn: redirect uri is required")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		store: cfg.Store, sec: cfg.Secrets, provider: cfg.Provider, redirectURI: cfg.RedirectURI,
		now: now, logger: cfg.Logger, locks: ownerLocks{m: map[string]chan struct{}{}},
	}, nil
}

// Connection is the non-secret view of an owner's ChatGPT connection. Status is
// StatusNotConnected when the owner has never completed a sign-in.
type Connection struct {
	Status           string
	Email            string
	ConnectedAt      string
	AccessExpiresAt  string
	PlanUsageEnabled bool
}

// StatusNotConnected is the reported status when the owner has no connection row.
const StatusNotConnected = "not_connected"

// Status reports the owner's connection. It never contacts the provider.
func (s *Service) Status(ctx context.Context, owner string) (Connection, error) {
	c, err := s.store.GetChatGPTConnection(ctx, owner)
	if errors.Is(err, storage.ErrNotFound) {
		return Connection{Status: StatusNotConnected}, nil
	}
	if err != nil {
		return Connection{}, err
	}
	return viewOf(c), nil
}

// viewOf maps a stored row to the API view. Plan usage is enabled only for a
// connected row whose granted scopes include the plan-usage scope.
func viewOf(c storage.ChatGPTConnection) Connection {
	return Connection{
		Status:           c.Status,
		Email:            c.Email,
		ConnectedAt:      c.ConnectedAt,
		AccessExpiresAt:  c.AccessExpiresAt,
		PlanUsageEnabled: c.Status == storage.ChatGPTStatusConnected && chatgpt.HasPlanUsage(strings.Fields(c.Scopes)),
	}
}

// ownerLocks serializes operations per owner. The map only grows, one small
// mutex per owner who has used ChatGPT, which is bounded by the user count.
type ownerLocks struct {
	mu sync.Mutex
	m  map[string]chan struct{}
}

// lock takes the owner's lock and returns the function that releases it. A
// waiter gives up when ctx ends: a request whose client has gone, or whose
// deadline passed, must not keep its handler alive behind another request's
// provider call. The lock is a one-slot channel, so the wait can select on
// ctx.Done(). ok is false when ctx ended first; the returned function is then
// nil and nothing is held.
func (l *ownerLocks) lock(ctx context.Context, owner string) (func(), bool) {
	l.mu.Lock()
	slot := l.m[owner]
	if slot == nil {
		slot = make(chan struct{}, 1)
		l.m[owner] = slot
	}
	l.mu.Unlock()
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, true
	case <-ctx.Done():
		return nil, false
	}
}

// credentials is the plaintext of a chatgpt_credentials secret. It never leaves
// this package. The ID token is not kept: nothing reads it, since there is no
// id_token_hint, and the subject is stored on the connection row.
type credentials struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

// stamp formats a time in the storage layout.
func (s *Service) stamp(t time.Time) string {
	return t.UTC().Format(storage.TimeLayout)
}

// stateHash is the stored form of an attempt's state. The state itself is
// never stored, so a database read cannot replay a sign-in.
func stateHash(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

// randomName returns a unique secret name for a new credential.
func randomName() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("chatgptconn: random: %w", err)
	}
	return credentialName + hex.EncodeToString(b), nil
}

// putCredentials seals tokens as a new secret and returns its id.
func (s *Service) putCredentials(ctx context.Context, owner string, t chatgpt.Tokens) (string, error) {
	name, err := randomName()
	if err != nil {
		return "", err
	}
	plain, err := encodeCredentials(t)
	if err != nil {
		return "", err
	}
	return s.sec.Put(ctx, owner, name, secrets.PurposeChatGPTCredentials, plain)
}

// readCredentials opens the credential secret named by id.
func (s *Service) readCredentials(ctx context.Context, owner, id string) (credentials, error) {
	plain, err := s.sec.Resolve(ctx, owner, id, secrets.PurposeChatGPTCredentials)
	if err != nil {
		return credentials{}, err
	}
	var c credentials
	if err := json.Unmarshal(plain, &c); err != nil {
		return credentials{}, fmt.Errorf("chatgptconn: decode credentials: %w", err)
	}
	return c, nil
}

// audit records one connection action. Detail is always a fixed JSON constant,
// never provider text, tokens or the callback URL.
func (s *Service) audit(ctx context.Context, owner, actorRole, action, outcome, detail string) {
	_ = s.store.InsertAudit(ctx, storage.AuditEvent{
		OccurredAt: s.stamp(s.now()), ActorUserID: owner, ActorRole: actorRole, TargetUserID: owner,
		Action: action, ResourceType: "chatgpt_connection", ResourceID: owner, Outcome: outcome, DetailJSON: detail,
	})
}
