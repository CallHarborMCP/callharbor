// Package chatgptsim is an independent loopback fake of the ChatGPT sign-in
// endpoints (auth.openai.com) and the models endpoint (api.openai.com/v1). It
// is test tooling only. It deliberately does not import CallHarbor's chatgpt
// client, so a client bug cannot hide itself in the fake. It is not a
// production identity provider.
package chatgptsim

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Fault selects one deliberate defect for subsequent requests. FaultNone is a
// correct provider.
type Fault string

const (
	FaultNone                Fault = ""
	FaultAccessDenied        Fault = "access_denied"
	FaultMissingClientID     Fault = "missing_client_id"
	FaultWrongNonce          Fault = "wrong_nonce"
	FaultWrongAud            Fault = "wrong_aud"
	FaultBadSignature        Fault = "bad_signature"
	FaultExpiredIDToken      Fault = "expired_id_token"
	FaultNoPlanScope         Fault = "no_plan_scope"
	FaultDifferentSubject    Fault = "different_subject"
	FaultToken5xx            Fault = "token_5xx"
	FaultRefreshInvalidGrant Fault = "refresh_invalid_grant"
	FaultModels5xx           Fault = "models_5xx"
	FaultModels401           Fault = "models_401"
	FaultJWKS5xx             Fault = "jwks_5xx"
)

// ResourceURI is the only OAuth resource the fake accepts. It is a literal.
const ResourceURI = "https://api.openai.com/v1"

// DynamicClientID is the registration client id of a first sign-in.
const DynamicClientID = "dynamic_agent_client"

// PlanUsageScope must be granted for plan usage to be enabled.
const PlanUsageScope = "chatgpt.tokens.use.direct"

// Scopes is the complete scope set the fake requires on authorization.
var Scopes = []string{"openid", "profile", "email", "offline_access", "resource.invoke", PlanUsageScope}

const (
	redirectPath    = "/auth/callback"
	codeTTL         = time.Minute
	idTokenTTL      = 5 * time.Minute
	maxForm         = 16 << 10
	maxCodes        = 1024
	defaultAccessTT = time.Hour
	defaultSubject  = "sim-user-1"
	defaultEmail    = "sim-user@example.test"
)

// Model is one entry of the /v1/models catalog.
type Model struct {
	Slug        string
	DisplayName string
	Visibility  string
}

// DefaultModels is the catalog used until SetModels is called. It contains a
// hidden model and a duplicate slug, so clients must filter and dedupe.
func DefaultModels() []Model {
	return []Model{
		{Slug: "gpt-live-preview", DisplayName: "GPT Live Preview", Visibility: "list"},
		{Slug: "internal-eval", DisplayName: "Internal eval", Visibility: "hide"},
		{Slug: "gpt-realtime-mini", DisplayName: "Realtime Mini", Visibility: "list"},
		{Slug: "gpt-live-preview", DisplayName: "GPT Live Preview (duplicate)", Visibility: "list"},
		{Slug: "gpt-legacy", DisplayName: "Legacy", Visibility: "hide"},
		{Slug: "gpt-audio", DisplayName: "Audio", Visibility: "list"},
	}
}

// Counts are request observations for tests. Each field counts requests that
// reached the endpoint, including requests answered with an injected fault.
type Counts struct {
	Authorize      int
	Registrations  int
	AuthCodeGrants int
	RefreshGrants  int
	Revocations    int
	Models         int
}

// Sim is one running fake provider.
type Sim struct {
	mu     sync.Mutex
	issuer string
	key    *rsa.PrivateKey
	kid    string
	server *httptest.Server
	fault  Fault
	now    func() time.Time
	// discoveryIssuer overrides the advertised issuer when non-empty.
	discoveryIssuer string
	// discoveryOmit names discovery fields to drop from the document.
	discoveryOmit []string
	// refreshIDToken makes refresh responses carry an ID token.
	refreshIDToken bool
	// refreshIDTokenNonce, when set with refreshIDToken, is echoed in the
	// refresh ID token. Otherwise the refresh ID token has no nonce.
	refreshIDTokenNonce bool
	subject             string
	email               string
	models              []Model
	accessTTL           time.Duration
	access              map[string]time.Time
	refresh             map[string]*refreshToken
	codes               map[string]*authCode
	issued              map[string]string // issued client_id -> ext_agent_host_id
	counts              Counts
	lastAuth            url.Values
}

type refreshState int

const (
	refreshActive refreshState = iota
	refreshRotated
	refreshRevoked
)

type refreshToken struct {
	clientID string
	subject  string
	email    string
	scope    string
	state    refreshState
}

type authCode struct {
	clientID    string
	redirectURI string
	nonce       string
	challenge   string
	subject     string
	email       string
	scope       string
	expires     time.Time
	used        bool
}

// New creates a fake with a fresh RSA signing key. Call Start to serve it.
func New() (*Sim, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("chatgptsim: key: %w", err)
	}
	kid, err := randomToken(8)
	if err != nil {
		return nil, err
	}
	return &Sim{
		key:       key,
		kid:       kid,
		now:       time.Now,
		subject:   defaultSubject,
		email:     defaultEmail,
		models:    DefaultModels(),
		accessTTL: defaultAccessTT,
		access:    map[string]time.Time{},
		refresh:   map[string]*refreshToken{},
		codes:     map[string]*authCode{},
		issued:    map[string]string{},
	}, nil
}

// Start serves the fake on a loopback port and returns its base URL. The
// issuer is this base URL, and the API base is base + "/v1".
func (s *Sim) Start() string {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", s.discovery)
	mux.HandleFunc("GET /.well-known/jwks.json", s.jwks)
	mux.HandleFunc("GET /api/accounts/authorize", s.authorize)
	mux.HandleFunc("POST /api/accounts/oauth/token", s.token)
	mux.HandleFunc("POST /api/accounts/oauth/revoke", s.revoke)
	mux.HandleFunc("GET /v1/models", s.modelsHandler)
	s.server = httptest.NewServer(mux)
	s.mu.Lock()
	s.issuer = s.server.URL
	s.mu.Unlock()
	return s.server.URL
}

// Base returns the simulator's base URL after Start. It is the issuer, and the
// API base is Base() + "/v1".
func (s *Sim) Base() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.issuer
}

// Close stops the loopback server.
func (s *Sim) Close() {
	if s.server != nil {
		s.server.Close()
	}
}

// SetFault changes the defect applied to later requests. Unknown faults are
// rejected so a typo cannot silently mean "no fault".
func (s *Sim) SetFault(f Fault) error {
	switch f {
	case FaultNone, FaultAccessDenied, FaultMissingClientID, FaultWrongNonce, FaultWrongAud,
		FaultBadSignature, FaultExpiredIDToken, FaultNoPlanScope, FaultDifferentSubject,
		FaultToken5xx, FaultRefreshInvalidGrant, FaultModels5xx, FaultModels401, FaultJWKS5xx:
	default:
		return fmt.Errorf("chatgptsim: unknown fault %q", f)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fault = f
	return nil
}

// SetSubject sets the account the fake approves on authorization.
func (s *Sim) SetSubject(subject, email string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subject = subject
	s.email = email
}

// SetModels replaces the /v1/models catalog, in server order.
func (s *Sim) SetModels(models []Model) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.models = append([]Model(nil), models...)
}

// SetAccessTTL sets the lifetime of access tokens issued from now on.
func (s *Sim) SetAccessTTL(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accessTTL = d
}

// SetRefreshIDToken makes refresh responses include an ID token. With nonce
// false the token has no nonce, as the spec recommends. With nonce true it
// carries a nonce, which the client accepts, since refresh does not check it.
func (s *Sim) SetRefreshIDToken(enabled, nonce bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshIDToken = enabled
	s.refreshIDTokenNonce = nonce
}

// ExpireAccessTokens makes every issued access token invalid now, by the
// simulator's clock.
func (s *Sim) ExpireAccessTokens() {
	s.mu.Lock()
	defer s.mu.Unlock()
	past := s.now().Add(-time.Second)
	for k := range s.access {
		s.access[k] = past
	}
}

// ValidAccessToken reports whether tok is an unexpired access token issued by
// this fake, by the simulator's clock. Other tests can use it as a bearer
// checker.
func (s *Sim) ValidAccessToken(tok string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.validLocked(tok)
}

func (s *Sim) validLocked(tok string) bool {
	exp, ok := s.access[tok]
	return ok && s.now().Before(exp)
}

// Counts returns a copy of the request observations.
func (s *Sim) Counts() Counts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts
}

// LastAuthorizeParams returns the most recent authorization request's query,
// without state, nonce, the PKCE challenge or id_token_hint.
func (s *Sim) LastAuthorizeParams() url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := url.Values{}
	for k, v := range s.lastAuth {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func (s *Sim) discovery(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	base := s.issuer
	issuerOverride := s.discoveryIssuer
	omit := s.discoveryOmit
	s.mu.Unlock()
	if issuerOverride != "" {
		base = issuerOverride
	}
	doc := map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                s.issuerEndpoint("/api/accounts/authorize"),
		"token_endpoint":                        s.issuerEndpoint("/api/accounts/oauth/token"),
		"revocation_endpoint":                   s.issuerEndpoint("/api/accounts/oauth/revoke"),
		"jwks_uri":                              s.issuerEndpoint("/.well-known/jwks.json"),
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      Scopes,
	}
	for _, name := range omit {
		delete(doc, name)
	}
	writeJSON(w, http.StatusOK, doc)
}

// issuerEndpoint returns path under the real loopback base, regardless of an
// issuer override, so endpoints stay reachable even when the advertised issuer
// is wrong.
func (s *Sim) issuerEndpoint(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.issuer + path
}

// SetDiscoveryIssuer makes discovery advertise a different issuer string. The
// empty string restores the real issuer. Endpoints still point at the loopback
// server, so only the issuer check can fail.
func (s *Sim) SetDiscoveryIssuer(issuer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discoveryIssuer = issuer
}

// SetDiscoveryOmit removes the named discovery fields (for example
// "token_endpoint"). Calling it with no names restores the full document.
func (s *Sim) SetDiscoveryOmit(fields ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discoveryOmit = append([]string(nil), fields...)
}

func (s *Sim) jwks(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	fault := s.fault
	s.mu.Unlock()
	if fault == FaultJWKS5xx {
		writeOAuthError(w, http.StatusInternalServerError, "server_error")
		return
	}
	pub := &s.key.PublicKey
	writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "RSA",
		"kid": s.kid,
		"alg": "RS256",
		"use": "sig",
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(bigEndianInt(pub.E)),
	}}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOAuthError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("chatgptsim: random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func bigEndianInt(e int) []byte {
	var out []byte
	for v := e; v > 0; v >>= 8 {
		out = append([]byte{byte(v & 0xff)}, out...)
	}
	return out
}

// containsWord reports whether the space-separated list contains word.
func containsWord(list, word string) bool {
	for _, w := range strings.Fields(list) {
		if w == word {
			return true
		}
	}
	return false
}
