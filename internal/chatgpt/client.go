// Package chatgpt is the protocol client for "Sign in with ChatGPT" (plan
// usage). It builds authorization requests, parses pasted callback URLs,
// exchanges and refreshes tokens, revokes refresh tokens and lists models. It
// stores nothing and serves no HTTP handlers; persistence belongs to the
// caller.
package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zitadel/oidc/v3/pkg/client/rp"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

const (
	// DynamicClientID is the registration client of a first sign-in. Its
	// authorization request carries agent_name_hint and receives an issued
	// client_id back.
	DynamicClientID = "dynamic_agent_client"
	// Resource is the OAuth resource. It is always this literal, even in tests.
	Resource = "https://api.openai.com/v1"
	// PlanUsageScope must be granted for plan usage to be enabled.
	PlanUsageScope = "chatgpt.tokens.use.direct"

	// DefaultIssuer is the production OpenAI auth issuer. New uses it when
	// Config.Issuer is empty.
	DefaultIssuer = "https://auth.openai.com"
	// DefaultAPIBaseURL is the production ChatGPT API base. New uses it when
	// Config.APIBaseURL is empty. A chatgpt profile endpoint must name this host.
	DefaultAPIBaseURL = "https://api.openai.com/v1"
	// DefaultRedirectURI is the loopback redirect the sign-in is pasted back
	// from. New uses it when Config.RedirectURI is empty.
	DefaultRedirectURI = "http://127.0.0.1:1455/auth/callback"

	defaultAgentName = "CallHarbor"
	defaultTimeout   = 15 * time.Second

	maxTokenBody     = 64 << 10
	maxDiscoveryBody = 64 << 10
	maxModelsBody    = 1 << 20
	maxModels        = 500
)

// Scopes is the complete scope set requested on every authorization.
var Scopes = []string{"openid", "profile", "email", "offline_access", "resource.invoke", PlanUsageScope}

// Config configures a Client. Zero fields take the production defaults.
type Config struct {
	Issuer      string
	APIBaseURL  string
	RedirectURI string
	AgentName   string
	// HTTPClient must have a bounded timeout. Nil selects a client with a 15s
	// timeout.
	HTTPClient *http.Client
}

// Client talks to the sign-in provider and the models API. It is safe for
// concurrent use.
type Client struct {
	issuer      string
	apiBase     string
	redirectURI string
	agentName   string
	http        *http.Client

	discMu sync.Mutex
	disc   *discovery
	keys   oidc.KeySet
}

// discovery is the subset of the provider's discovery document the client
// uses.
type discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	RevocationEndpoint    string `json:"revocation_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// New returns a Client. Defaults are applied to empty fields. The issuer and
// API base must be absolute https URLs, except loopback http which tests use.
func New(cfg Config) (*Client, error) {
	if cfg.Issuer == "" {
		cfg.Issuer = DefaultIssuer
	}
	if cfg.APIBaseURL == "" {
		cfg.APIBaseURL = DefaultAPIBaseURL
	}
	if cfg.RedirectURI == "" {
		cfg.RedirectURI = DefaultRedirectURI
	}
	if cfg.AgentName == "" {
		cfg.AgentName = defaultAgentName
	}
	if err := requireURL(cfg.Issuer); err != nil {
		return nil, fmt.Errorf("chatgpt: issuer: %w", err)
	}
	if err := requireURL(cfg.APIBaseURL); err != nil {
		return nil, fmt.Errorf("chatgpt: api base: %w", err)
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: defaultTimeout}
	}
	if cfg.HTTPClient.Timeout <= 0 {
		return nil, errors.New("chatgpt: HTTP client must have a timeout")
	}
	return &Client{
		issuer:      strings.TrimSuffix(cfg.Issuer, "/"),
		apiBase:     strings.TrimSuffix(cfg.APIBaseURL, "/"),
		redirectURI: cfg.RedirectURI,
		agentName:   cfg.AgentName,
		http:        cfg.HTTPClient,
	}, nil
}

func requireURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("not an absolute URL")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !isLoopbackHost(u.Hostname())) {
		return errors.New("must be https")
	}
	return nil
}

func isLoopbackHost(h string) bool { return h == "127.0.0.1" || h == "localhost" || h == "::1" }

// loadDiscovery fetches the discovery document once per success. The document
// must name the configured issuer exactly.
func (c *Client) loadDiscovery(ctx context.Context) (*discovery, error) {
	c.discMu.Lock()
	defer c.discMu.Unlock()
	if c.disc != nil {
		return c.disc, nil
	}
	var d discovery
	if err := c.getJSON(ctx, c.issuer+"/.well-known/openid-configuration", maxDiscoveryBody, &d); err != nil {
		return nil, err
	}
	if d.Issuer != c.issuer || d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" ||
		d.RevocationEndpoint == "" || d.JWKSURI == "" {
		return nil, unavailable("discovery document is incomplete")
	}
	c.disc = &d
	c.keys = rp.NewRemoteKeySet(c.http, d.JWKSURI)
	return c.disc, nil
}

// getJSON performs a bounded GET and decodes a 200 JSON body into v.
func (c *Client) getJSON(ctx context.Context, target string, limit int64, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return unavailable("request")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return statusError(resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return unavailable("read body")
	}
	if int64(len(body)) > limit {
		return unavailable("document too large")
	}
	if err := json.Unmarshal(body, v); err != nil {
		return unavailable("malformed document")
	}
	return nil
}

// transportError names a network failure without echoing its text.
func transportError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return unavailable("timeout")
	}
	return unavailable("network error")
}
