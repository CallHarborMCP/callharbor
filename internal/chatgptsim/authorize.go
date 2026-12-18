package chatgptsim

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// authorize validates an authorization request and auto-approves it. The
// browser is redirected to redirect_uri with code, state and scope. A first
// registration (client_id dynamic_agent_client) also receives a new issued
// client_id. A reauthorization omits client_id, as the real flow does.
func (s *Sim) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	s.mu.Lock()
	s.counts.Authorize++
	s.lastAuth = withoutSecrets(q)
	fault := s.fault
	subject, email := s.subject, s.email
	s.mu.Unlock()

	if msg := validateAuthorize(q, s); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	redirectURI := q.Get("redirect_uri")
	state := q.Get("state")

	if fault == FaultAccessDenied {
		redirectTo(w, r, redirectURI, url.Values{"error": {"access_denied"}, "state": {state}})
		return
	}

	scope := strings.Fields(q.Get("scope"))
	if fault == FaultNoPlanScope {
		scope = without(scope, PlanUsageScope)
	}
	if fault == FaultDifferentSubject {
		subject = "other-" + subject
	}

	clientID := q.Get("client_id")
	registering := clientID == DynamicClientID
	if registering {
		issued, err := randomToken(16)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		clientID = "oaiapp_" + issued
	}

	code, err := randomToken(32)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !s.storeCode(code, &authCode{
		clientID:    clientID,
		redirectURI: redirectURI,
		nonce:       q.Get("nonce"),
		challenge:   q.Get("code_challenge"),
		subject:     subject,
		email:       email,
		scope:       strings.Join(scope, " "),
		expires:     time.Now().Add(codeTTL),
	}, registering, q.Get("ext_agent_host_id")) {
		http.Error(w, "too many pending codes", http.StatusServiceUnavailable)
		return
	}

	params := url.Values{"code": {code}, "state": {state}, "scope": {strings.Join(scope, " ")}}
	if registering && fault != FaultMissingClientID {
		params.Set("client_id", clientID)
	}
	redirectTo(w, r, redirectURI, params)
}

// validateAuthorize returns "" for a valid request or a short reason.
func validateAuthorize(q url.Values, s *Sim) string {
	clientID := q.Get("client_id")
	registering := clientID == DynamicClientID

	s.mu.Lock()
	_, knownIssued := s.issued[clientID]
	s.mu.Unlock()

	switch {
	case !registering && !knownIssued:
		return "unknown client_id"
	case q.Get("response_type") != "code":
		return "response_type must be code"
	case !validRedirect(q.Get("redirect_uri")):
		return "redirect_uri must be the loopback callback"
	case q.Get("resource") != ResourceURI:
		return "resource must be " + ResourceURI
	case q.Get("state") == "" || q.Get("nonce") == "":
		return "state and nonce are required"
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		return "PKCE S256 code_challenge is required"
	case !hasAllScopes(q.Get("scope")):
		return "scope must include the required set"
	case q.Get("ext_agent_host_id") == "":
		return "ext_agent_host_id is required"
	case registering && q.Get("agent_name_hint") == "":
		return "agent_name_hint is required on first registration"
	case !registering && q.Get("agent_name_hint") != "":
		return "agent_name_hint is only allowed on first registration"
	case registering && (q.Get("id_token_hint") != "" || q.Get("login_hint") != ""):
		return "id_token_hint and login_hint are only allowed on reauthorization"
	}
	if !registering {
		s.mu.Lock()
		host := s.issued[clientID]
		s.mu.Unlock()
		if q.Get("ext_agent_host_id") != host {
			return "ext_agent_host_id does not match the registration"
		}
	}
	return ""
}

// validRedirect accepts only http://127.0.0.1:<port>/auth/callback. The port may
// vary, as the docs allow, and the host and path must be exact.
func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != redirectPath {
		return false
	}
	return u.Fragment == "" && u.User == nil && u.RawQuery == ""
}

func hasAllScopes(list string) bool {
	for _, want := range Scopes {
		if !containsWord(list, want) {
			return false
		}
	}
	return true
}

// withoutSecrets copies the authorization query minus values that must not be
// kept for observation: state, nonce, the PKCE challenge and id_token_hint.
func withoutSecrets(q url.Values) url.Values {
	out := url.Values{}
	for k, v := range q {
		switch k {
		case "state", "nonce", "code_challenge", "id_token_hint":
			continue
		}
		out[k] = append([]string(nil), v...)
	}
	return out
}

// storeCode records a pending code. A registration also records the host id it
// was made for, so later reauthorizations can be checked against it. It returns
// false when the pending-code bound is reached.
func (s *Sim) storeCode(code string, c *authCode, registering bool, hostID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, v := range s.codes {
		if v.used || now.After(v.expires) {
			delete(s.codes, k)
		}
	}
	if len(s.codes) >= maxCodes {
		return false
	}
	s.codes[code] = c
	if registering {
		s.counts.Registrations++
		s.issued[c.clientID] = hostID
	}
	return true
}

func redirectTo(w http.ResponseWriter, r *http.Request, redirectURI string, params url.Values) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "invalid redirect", http.StatusBadRequest)
		return
	}
	u.RawQuery = params.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound) // #nosec G710 -- test simulator; validRedirect limits redirect_uri to the 127.0.0.1 loopback callback
}

func without(list []string, drop string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != drop {
			out = append(out, v)
		}
	}
	return out
}
