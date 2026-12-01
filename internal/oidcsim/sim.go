// Package oidcsim is a small, independent OpenID Connect identity provider used
// only by tests and the local end-to-end environment. It deliberately does not
// import CallHarbor's OIDC client code, so a bug in the relying party cannot
// hide itself by also being present here. It is not a production identity
// provider: it accepts any subject typed into its form, and it exists to
// exercise the relying party against real HTTP, real discovery and real
// signatures.
package oidcsim

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Fault selects one deliberate defect in the next issued tokens or callback.
// The default, FaultNone, produces a correct provider.
type Fault string

const (
	FaultNone                 Fault = ""
	FaultWrongNonce           Fault = "wrong_nonce"
	FaultWrongIssuer          Fault = "wrong_iss"
	FaultWrongAudience        Fault = "wrong_aud"
	FaultExpired              Fault = "expired"
	FaultBadSignature         Fault = "bad_signature"
	FaultMissingIDToken       Fault = "missing_id_token"
	FaultAlternateIssuerClaim Fault = "alt_issuer_claim"
	// FaultCallbackIssuer sends a wrong RFC 9207 `iss` on the authorization
	// response while the token itself stays correct.
	FaultCallbackIssuer Fault = "callback_iss"
	// FaultCallbackNoIss omits the RFC 9207 `iss` parameter from the
	// authorization response. Discovery still advertises support unless
	// Config.OmitIssSupport is set, so a correct client must refuse it.
	FaultCallbackNoIss Fault = "callback_no_iss"
	// FaultAlgHS256 signs the ID token with HMAC-SHA256 keyed on the public
	// key's DER bytes, the classic algorithm-confusion forgery. A verifier that
	// accepts HS256 would validate it.
	FaultAlgHS256 Fault = "alg_hs256"
	// FaultAlgRS512 signs the ID token with RSA-PKCS1 over SHA-512. The key is
	// genuine, but the algorithm is outside the pinned set.
	FaultAlgRS512 Fault = "alg_rs512"
)

// Known reports whether f is a defined fault, including FaultNone.
func (f Fault) Known() bool {
	switch f {
	case FaultNone, FaultWrongNonce, FaultWrongIssuer, FaultWrongAudience, FaultExpired,
		FaultBadSignature, FaultMissingIDToken, FaultAlternateIssuerClaim, FaultCallbackIssuer, FaultCallbackNoIss,
		FaultAlgHS256, FaultAlgRS512:
		return true
	}
	return false
}

// Config describes the one client the simulator accepts.
type Config struct {
	// Issuer is the exact issuer string, with no trailing slash. It must equal
	// the issuer CallHarbor is configured with.
	Issuer       string
	ClientID     string
	ClientSecret string
	// RedirectURIs lists the exact callback URLs the client may use.
	RedirectURIs []string
	// OmitIssSupport leaves authorization_response_iss_parameter_supported out
	// of discovery. The default advertises it, as a provider that sends iss does.
	OmitIssSupport bool
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// Server is one simulated provider. Its signing key is generated per server.
type Server struct {
	cfg   Config
	key   *rsa.PrivateKey
	kid   string
	mu    sync.Mutex
	fault Fault
	codes map[string]*authCode
}

type authCode struct {
	clientID    string
	redirectURI string
	nonce       string
	challenge   string
	subject     string
	email       string
	name        string
	expires     time.Time
	used        bool
}

const (
	codeTTL     = time.Minute
	idTokenTTL  = 5 * time.Minute
	maxCodes    = 1024
	maxFormSize = 16 << 10
)

// New creates a simulator. It returns an error for an incomplete or malformed
// configuration, so a broken test setup fails before any request is made.
func New(cfg Config) (*Server, error) {
	if cfg.Issuer == "" || strings.HasSuffix(cfg.Issuer, "/") {
		return nil, errors.New("oidcsim: issuer must be set and have no trailing slash")
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("oidcsim: client id and secret are required")
	}
	if len(cfg.RedirectURIs) == 0 {
		return nil, errors.New("oidcsim: at least one redirect URI is required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("oidcsim: key: %w", err)
	}
	kidBytes := make([]byte, 8)
	if _, err := rand.Read(kidBytes); err != nil {
		return nil, fmt.Errorf("oidcsim: kid: %w", err)
	}
	return &Server{
		cfg:   cfg,
		key:   key,
		kid:   base64.RawURLEncoding.EncodeToString(kidBytes),
		codes: map[string]*authCode{},
	}, nil
}

// SetFault changes the defect applied to later requests. Unknown faults are
// rejected so a typo cannot silently mean "no fault".
func (s *Server) SetFault(f Fault) error {
	if !f.Known() {
		return fmt.Errorf("oidcsim: unknown fault %q", f)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fault = f
	return nil
}

func (s *Server) currentFault() Fault {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fault
}

// Handler serves discovery, keys, authorization and token endpoints.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", s.discovery)
	mux.HandleFunc("GET /jwks", s.jwks)
	mux.HandleFunc("GET /authorize", s.authorizeForm)
	mux.HandleFunc("POST /authorize", s.authorizeDecision)
	mux.HandleFunc("POST /token", s.token)
	mux.HandleFunc("PUT /_sim/fault", s.setFaultHTTP)
	return mux
}

func (s *Server) discovery(w http.ResponseWriter, _ *http.Request) {
	doc := map[string]any{
		"issuer":                                s.cfg.Issuer,
		"authorization_endpoint":                s.cfg.Issuer + "/authorize",
		"token_endpoint":                        s.cfg.Issuer + "/token",
		"jwks_uri":                              s.cfg.Issuer + "/jwks",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"scopes_supported":                      []string{"openid", "profile", "email"},
	}
	if !s.cfg.OmitIssSupport {
		doc["authorization_response_iss_parameter_supported"] = true
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) jwks(w http.ResponseWriter, _ *http.Request) {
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

// authRequest is the subset of an authorization request the form carries.
type authRequest struct {
	ClientID            string
	RedirectURI         string
	State               string
	Nonce               string
	CodeChallenge       string
	CodeChallengeMethod string
	ResponseType        string
	Scope               string
}

func authRequestFrom(q url.Values) authRequest {
	return authRequest{
		ClientID:            q.Get("client_id"),
		RedirectURI:         q.Get("redirect_uri"),
		State:               q.Get("state"),
		Nonce:               q.Get("nonce"),
		CodeChallenge:       q.Get("code_challenge"),
		CodeChallengeMethod: q.Get("code_challenge_method"),
		ResponseType:        q.Get("response_type"),
		Scope:               q.Get("scope"),
	}
}

// validate checks the request. Errors that could redirect to an unverified
// URI are shown as a page instead, per OAuth 2.0 practice.
func (s *Server) validate(a authRequest) error {
	if a.ClientID != s.cfg.ClientID {
		return errors.New("unknown client_id")
	}
	if !s.redirectAllowed(a.RedirectURI) {
		return errors.New("redirect_uri is not registered")
	}
	if a.ResponseType != "code" {
		return errors.New("response_type must be code")
	}
	if a.CodeChallengeMethod != "S256" || a.CodeChallenge == "" {
		return errors.New("PKCE S256 code_challenge is required")
	}
	if a.Nonce == "" {
		return errors.New("nonce is required")
	}
	if !containsWord(a.Scope, "openid") {
		return errors.New("scope must include openid")
	}
	return nil
}

func (s *Server) redirectAllowed(uri string) bool {
	for _, r := range s.cfg.RedirectURIs {
		if subtle.ConstantTimeCompare([]byte(r), []byte(uri)) == 1 {
			return true
		}
	}
	return false
}

var formPage = template.Must(template.New("form").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Simulated identity provider</title></head>
<body>
<h1>Simulated identity provider</h1>
<p>Test-only sign-in page. Enter any subject and choose Approve or Deny.</p>
<form method="post" action="/authorize">
  <input type="hidden" name="client_id" value="{{.ClientID}}">
  <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
  <input type="hidden" name="state" value="{{.State}}">
  <input type="hidden" name="nonce" value="{{.Nonce}}">
  <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
  <input type="hidden" name="code_challenge_method" value="{{.CodeChallengeMethod}}">
  <input type="hidden" name="response_type" value="{{.ResponseType}}">
  <input type="hidden" name="scope" value="{{.Scope}}">
  <p><label>Subject <input name="subject" autocomplete="off" required></label></p>
  <p><label>Email <input name="email" type="email" autocomplete="off"></label></p>
  <p><label>Name <input name="name" autocomplete="off"></label></p>
  <p>
    <button type="submit" name="decision" value="approve">Approve</button>
    <button type="submit" name="decision" value="deny">Deny</button>
  </p>
</form>
</body>
</html>
`))

func (s *Server) authorizeForm(w http.ResponseWriter, r *http.Request) {
	a := authRequestFrom(r.URL.Query())
	if err := s.validate(a); err != nil {
		writeHTMLError(w, err)
		return
	}
	renderForm(w, a)
}

func renderForm(w http.ResponseWriter, a authRequest) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = formPage.Execute(w, a)
}

func (s *Server) authorizeDecision(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormSize)
	if err := r.ParseForm(); err != nil {
		writeHTMLError(w, errors.New("malformed form"))
		return
	}
	a := authRequestFrom(r.PostForm)
	if err := s.validate(a); err != nil {
		writeHTMLError(w, err)
		return
	}
	if r.PostForm.Get("decision") == "deny" {
		s.redirectResponse(w, r, a.RedirectURI, url.Values{"error": {"access_denied"}, "state": {a.State}})
		return
	}
	subject := strings.TrimSpace(r.PostForm.Get("subject"))
	if subject == "" || len(subject) > 255 {
		renderForm(w, a)
		return
	}
	code, err := randomToken()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	now := s.cfg.Now()
	s.mu.Lock()
	s.purgeLocked(now)
	if len(s.codes) >= maxCodes {
		s.mu.Unlock()
		http.Error(w, "too many pending codes", http.StatusServiceUnavailable)
		return
	}
	s.codes[code] = &authCode{
		clientID: a.ClientID, redirectURI: a.RedirectURI, nonce: a.Nonce,
		challenge: a.CodeChallenge, subject: subject,
		email:   strings.TrimSpace(r.PostForm.Get("email")),
		name:    strings.TrimSpace(r.PostForm.Get("name")),
		expires: now.Add(codeTTL),
	}
	s.mu.Unlock()
	s.redirectResponse(w, r, a.RedirectURI, url.Values{"code": {code}, "state": {a.State}})
}

// redirectResponse sends the browser back to the client. The RFC 9207 `iss`
// parameter is included, unless a callback fault changes or omits it.
func (s *Server) redirectResponse(w http.ResponseWriter, r *http.Request, redirectURI string, params url.Values) {
	iss := s.cfg.Issuer
	switch s.currentFault() {
	case FaultCallbackIssuer:
		iss = "https://evil.example.com"
	case FaultCallbackNoIss:
		iss = ""
	}
	if iss != "" {
		params.Set("iss", iss)
	}
	u, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "invalid redirect", http.StatusBadRequest)
		return
	}
	u.RawQuery = params.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormSize)
	if err := r.ParseForm(); err != nil {
		writeTokenError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	clientID, clientSecret, ok := r.BasicAuth()
	if !ok {
		clientID = r.PostForm.Get("client_id")
		clientSecret = r.PostForm.Get("client_secret")
	}
	if subtle.ConstantTimeCompare([]byte(clientID), []byte(s.cfg.ClientID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(clientSecret), []byte(s.cfg.ClientSecret)) != 1 {
		writeTokenError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	if r.PostForm.Get("grant_type") != "authorization_code" {
		writeTokenError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	now := s.cfg.Now()
	code := r.PostForm.Get("code")

	s.mu.Lock()
	entry, found := s.codes[code]
	if !found || entry.used || now.After(entry.expires) {
		s.mu.Unlock()
		writeTokenError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	// A code is spent on first presentation, even if the exchange fails later.
	entry.used = true
	s.mu.Unlock()

	if entry.clientID != clientID || entry.redirectURI != r.PostForm.Get("redirect_uri") {
		writeTokenError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	if !verifyPKCE(r.PostForm.Get("code_verifier"), entry.challenge) {
		writeTokenError(w, http.StatusBadRequest, "invalid_grant")
		return
	}

	access, err := randomToken()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	body := map[string]any{
		"access_token": access,
		"token_type":   "Bearer",
		"expires_in":   300,
	}
	if s.currentFault() != FaultMissingIDToken {
		idToken, err := s.signIDToken(entry, now)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		body["id_token"] = idToken
	}
	writeJSON(w, http.StatusOK, body)
}

func verifyPKCE(verifier, challenge string) bool {
	if verifier == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(want), []byte(challenge)) == 1
}

func (s *Server) signIDToken(e *authCode, now time.Time) (string, error) {
	f := s.currentFault()
	iss := s.cfg.Issuer
	aud := s.cfg.ClientID
	nonce := e.nonce
	exp := now.Add(idTokenTTL)
	switch f {
	case FaultWrongIssuer:
		iss = "https://evil.example.com"
	case FaultWrongAudience:
		aud = "some-other-client"
	case FaultWrongNonce:
		nonce += "-tampered"
	case FaultExpired:
		exp = now.Add(-time.Hour)
	}

	claims := map[string]any{
		"sub":            e.subject,
		"aud":            aud,
		"exp":            exp.Unix(),
		"iat":            now.Unix(),
		"auth_time":      now.Unix(),
		"nonce":          nonce,
		"email":          e.email,
		"email_verified": e.email != "",
		"name":           e.name,
	}
	if f == FaultAlternateIssuerClaim {
		claims["issuer"] = iss
	} else {
		claims["iss"] = iss
	}
	switch f {
	case FaultAlgHS256:
		return s.signAlg(claims, "HS256")
	case FaultAlgRS512:
		return s.signAlg(claims, "RS512")
	}
	return s.sign(claims, f == FaultBadSignature)
}

// signAlg signs claims with a non-RS256 algorithm for the algorithm-policy
// faults. HS256 is keyed on the public key's DER bytes, which the verifier can
// see, so a verifier that trusts the header's alg would accept it.
func (s *Server) signAlg(claims map[string]any, alg string) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": alg, "typ": "JWT", "kid": s.kid})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	var sig []byte
	switch alg {
	case "HS256":
		der, err := x509.MarshalPKIXPublicKey(&s.key.PublicKey)
		if err != nil {
			return "", err
		}
		mac := hmac.New(sha256.New, der)
		mac.Write([]byte(input))
		sig = mac.Sum(nil)
	case "RS512":
		digest := sha512.Sum512([]byte(input))
		sig, err = rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA512, digest[:])
		if err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("oidcsim: unsupported fault algorithm %q", alg)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// sign produces a compact RS256 JWS. Only this file signs tokens, so the
// signing code is test tooling, not production crypto.
func (s *Server) sign(claims map[string]any, corrupt bool) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": s.kid})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	if corrupt {
		sig[0] ^= 0xff
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// purgeLocked drops expired or used codes. The caller holds s.mu.
func (s *Server) purgeLocked(now time.Time) {
	for k, c := range s.codes {
		if c.used || now.After(c.expires) {
			delete(s.codes, k)
		}
	}
}

// setFaultHTTP lets an out-of-process test choose a fault: PUT /_sim/fault with
// a plain-text body, for example "wrong_nonce". An empty body clears the fault.
func (s *Server) setFaultHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256))
	if err != nil {
		http.Error(w, "fault name too long", http.StatusRequestEntityTooLarge)
		return
	}
	if err := s.SetFault(Fault(strings.TrimSpace(string(body)))); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeTokenError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func writeHTMLError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = fmt.Fprintf(w, "<!doctype html><title>Simulated identity provider</title><h1>Request refused</h1><p>%s</p>",
		template.HTMLEscapeString(err.Error()))
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func containsWord(list, word string) bool {
	for _, w := range strings.Fields(list) {
		if w == word {
			return true
		}
	}
	return false
}

func bigEndianInt(e int) []byte {
	var out []byte
	for v := e; v > 0; v >>= 8 {
		out = append([]byte{byte(v & 0xff)}, out...)
	}
	return out
}
