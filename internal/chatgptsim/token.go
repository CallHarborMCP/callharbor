package chatgptsim

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
	"time"
)

// token serves the authorization_code and refresh_token grants. There is no
// client secret: the client is public and proves possession of the code and
// PKCE verifier instead.
func (s *Sim) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		s.codeGrant(w, r)
	case "refresh_token":
		s.refreshGrant(w, r)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type")
	}
}

func (s *Sim) codeGrant(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.counts.AuthCodeGrants++
	fault := s.fault
	if fault == FaultToken5xx {
		s.mu.Unlock()
		writeOAuthError(w, http.StatusInternalServerError, "server_error")
		return
	}
	c, ok := s.codes[r.PostForm.Get("code")]
	if !ok || c.used || time.Now().After(c.expires) {
		s.mu.Unlock()
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	// A code is single-use. It is spent on first presentation, even if the
	// exchange fails later, so a replay always fails.
	c.used = true
	s.mu.Unlock()

	if c.clientID != r.PostForm.Get("client_id") ||
		c.redirectURI != r.PostForm.Get("redirect_uri") ||
		r.PostForm.Get("resource") != ResourceURI ||
		!pkceMatches(r.PostForm.Get("code_verifier"), c.challenge) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	s.issueTokens(w, c, fault, "")
}

func (s *Sim) refreshGrant(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.counts.RefreshGrants++
	fault := s.fault
	if fault == FaultToken5xx {
		s.mu.Unlock()
		writeOAuthError(w, http.StatusInternalServerError, "server_error")
		return
	}
	if fault == FaultRefreshInvalidGrant {
		s.mu.Unlock()
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	rt, ok := s.refresh[r.PostForm.Get("refresh_token")]
	if !ok {
		s.mu.Unlock()
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	if rt.state != refreshActive {
		// Presenting a spent or revoked refresh token is reuse. It is terminal.
		s.mu.Unlock()
		writeOAuthError(w, http.StatusBadRequest, "refresh_token_reused")
		return
	}
	if rt.clientID != r.PostForm.Get("client_id") || r.PostForm.Get("resource") != ResourceURI {
		s.mu.Unlock()
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	rt.state = refreshRotated
	c := &authCode{clientID: rt.clientID, subject: rt.subject, email: rt.email, scope: rt.scope}
	s.mu.Unlock()

	s.issueTokens(w, c, fault, rt.scope)
}

// issueTokens mints an access token and a fresh refresh token. For a code
// grant, the ID token is signed with the code's nonce. A refresh response may
// omit the ID token; the fake returns none, which the client must accept.
func (s *Sim) issueTokens(w http.ResponseWriter, c *authCode, fault Fault, refreshScope string) {
	access, err := randomToken(32)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	refresh, err := randomToken(32)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	scope := c.scope
	if refreshScope != "" {
		scope = refreshScope
	}
	if fault == FaultNoPlanScope {
		scope = strings.Join(without(strings.Fields(scope), PlanUsageScope), " ")
	}

	s.mu.Lock()
	expiresIn := s.accessTTL
	exp := s.now().Add(expiresIn)
	s.access[access] = exp
	s.refresh[refresh] = &refreshToken{clientID: c.clientID, subject: c.subject, email: c.email, scope: scope}
	refreshID := refreshScope != "" && s.refreshIDToken
	refreshNonce := s.refreshIDTokenNonce
	s.mu.Unlock()

	body := map[string]any{
		"access_token":        access,
		"refresh_token":       refresh,
		"token_type":          "Bearer",
		"expires_in":          int(expiresIn.Seconds()),
		"scope":               scope,
		"earliest_refresh_at": exp.Add(-5 * time.Minute).Unix(),
	}
	switch {
	case refreshScope == "" && c.nonce != "":
		idToken, err := s.signIDToken(c, fault)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		body["id_token"] = idToken
	case refreshID:
		// A refresh ID token is opt-in. It carries a nonce only when asked to,
		// so the client's nonce rule is exercised both ways.
		nonce := ""
		if refreshNonce {
			nonce = "refresh-nonce-present"
		}
		idToken, err := s.signRefreshIDToken(c, nonce)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		body["id_token"] = idToken
	}
	writeJSON(w, http.StatusOK, body)
}

// pkceMatches reports whether verifier hashes (S256) to challenge.
func pkceMatches(verifier, challenge string) bool {
	if verifier == "" || challenge == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(want), []byte(challenge)) == 1
}
