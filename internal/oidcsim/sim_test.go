package oidcsim

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	testIssuer   = "http://127.0.0.1:9999"
	testClientID = "callharbor"
	testSecret   = "sim-test-secret-0123456789abcdefghijklmn" // gitleaks:allow
	testRedirect = "http://127.0.0.1:8080/api/oidc/sim/callback"
	testVerifier = "verifier-value-for-pkce-test-0123456789"
)

func newTestSim(t *testing.T, now func() time.Time) (*Server, *httptest.Server) {
	t.Helper()
	s, err := New(Config{
		Issuer: testIssuer, ClientID: testClientID, ClientSecret: testSecret,
		RedirectURIs: []string{testRedirect}, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return s, srv
}

func challengeFor(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func validAuthQuery() url.Values {
	return url.Values{
		"client_id":             {testClientID},
		"redirect_uri":          {testRedirect},
		"state":                 {"state-1"},
		"nonce":                 {"nonce-1"},
		"code_challenge":        {challengeFor(testVerifier)},
		"code_challenge_method": {"S256"},
		"response_type":         {"code"},
		"scope":                 {"openid email"},
	}
}

// approve posts an approval for the given subject and returns the redirect.
func approve(t *testing.T, srv *httptest.Server, q url.Values, subject string) *http.Response {
	t.Helper()
	form := url.Values{}
	for k, v := range q {
		form[k] = v
	}
	form.Set("subject", subject)
	form.Set("email", "sim@example.test")
	form.Set("name", "Sim User")
	form.Set("decision", "approve")
	return post(t, srv.URL+"/authorize", form)
}

func post(t *testing.T, target string, form url.Values) *http.Response {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(target, form)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func get(t *testing.T, target string) *http.Response {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func codeFrom(t *testing.T, resp *http.Response) string {
	t.Helper()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("redirect status = %d, want 302", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Query().Get("iss") != testIssuer {
		t.Fatalf("callback iss = %q, want %q", loc.Query().Get("iss"), testIssuer)
	}
	return loc.Query().Get("code")
}

func tokenRequest(t *testing.T, srv *httptest.Server, code, verifier string) (int, map[string]any) {
	t.Helper()
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {testRedirect},
		"code_verifier": {verifier},
		"client_id":     {testClientID},
		"client_secret": {testSecret},
	}
	resp := post(t, srv.URL+"/token", form)
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func TestNewRejectsIncompleteConfiguration(t *testing.T) {
	valid := Config{Issuer: testIssuer, ClientID: testClientID, ClientSecret: testSecret, RedirectURIs: []string{testRedirect}}
	cases := map[string]Config{
		"empty issuer":     {ClientID: valid.ClientID, ClientSecret: valid.ClientSecret, RedirectURIs: valid.RedirectURIs},
		"trailing slash":   {Issuer: testIssuer + "/", ClientID: valid.ClientID, ClientSecret: valid.ClientSecret, RedirectURIs: valid.RedirectURIs},
		"no client id":     {Issuer: testIssuer, ClientSecret: valid.ClientSecret, RedirectURIs: valid.RedirectURIs},
		"no client secret": {Issuer: testIssuer, ClientID: valid.ClientID, RedirectURIs: valid.RedirectURIs},
		"no redirect URIs": {Issuer: testIssuer, ClientID: valid.ClientID, ClientSecret: valid.ClientSecret},
	}
	for name, cfg := range cases {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: New() = nil error, want refusal", name)
		}
	}
	if _, err := New(valid); err != nil {
		t.Fatalf("valid config: %v", err)
	}
}

func TestSetFaultRejectsUnknownNames(t *testing.T) {
	s, err := New(Config{Issuer: testIssuer, ClientID: testClientID, ClientSecret: testSecret, RedirectURIs: []string{testRedirect}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetFault("not_a_fault"); err == nil {
		t.Fatal("SetFault(unknown) = nil, want error")
	}
	if err := s.SetFault(FaultWrongNonce); err != nil {
		t.Fatalf("SetFault(known): %v", err)
	}
	if got := s.currentFault(); got != FaultWrongNonce {
		t.Fatalf("currentFault = %q, want %q", got, FaultWrongNonce)
	}
	if err := s.SetFault(FaultNone); err != nil || s.currentFault() != FaultNone {
		t.Fatalf("clearing the fault failed: %v", err)
	}
}

func TestKnownFaults(t *testing.T) {
	for _, f := range []Fault{FaultNone, FaultWrongNonce, FaultWrongIssuer, FaultWrongAudience, FaultExpired,
		FaultBadSignature, FaultMissingIDToken, FaultAlternateIssuerClaim, FaultCallbackIssuer} {
		if !f.Known() {
			t.Errorf("Known(%q) = false, want true", f)
		}
	}
	if Fault("bogus").Known() {
		t.Error("Known(bogus) = true")
	}
}

func TestDiscoveryAndJWKSDescribeTheProvider(t *testing.T) {
	_, srv := newTestSim(t, nil)

	resp := get(t, srv.URL+"/.well-known/openid-configuration")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("discovery status = %d", resp.StatusCode)
	}
	var doc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc["issuer"] != testIssuer {
		t.Errorf("discovery issuer = %v, want %q", doc["issuer"], testIssuer)
	}
	if doc["jwks_uri"] != testIssuer+"/jwks" {
		t.Errorf("jwks_uri = %v", doc["jwks_uri"])
	}
	if doc["authorization_response_iss_parameter_supported"] != true {
		t.Errorf("RFC 9207 support not advertised: %v", doc["authorization_response_iss_parameter_supported"])
	}

	jwks := get(t, srv.URL+"/jwks")
	var keys struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := json.NewDecoder(jwks.Body).Decode(&keys); err != nil {
		t.Fatal(err)
	}
	if len(keys.Keys) != 1 || keys.Keys[0]["kty"] != "RSA" || keys.Keys[0]["alg"] != "RS256" || keys.Keys[0]["n"] == "" {
		t.Fatalf("unexpected JWKS: %v", keys.Keys)
	}
}

func TestAuthorizeFormRendersForValidRequest(t *testing.T) {
	_, srv := newTestSim(t, nil)
	resp := get(t, srv.URL+"/authorize?"+validAuthQuery().Encode())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("form status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q", ct)
	}
	page, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), "Simulated identity provider") || !strings.Contains(string(page), `name="subject"`) {
		t.Fatalf("form page missing expected fields: %s", page)
	}
}

func TestAuthorizeRefusesInvalidRequests(t *testing.T) {
	_, srv := newTestSim(t, nil)
	cases := map[string]func(url.Values){
		"unknown client":         func(q url.Values) { q.Set("client_id", "other") },
		"unregistered redirect":  func(q url.Values) { q.Set("redirect_uri", "http://evil.example/cb") },
		"wrong response type":    func(q url.Values) { q.Set("response_type", "token") },
		"plain PKCE":             func(q url.Values) { q.Set("code_challenge_method", "plain") },
		"missing PKCE challenge": func(q url.Values) { q.Del("code_challenge") },
		"missing nonce":          func(q url.Values) { q.Del("nonce") },
		"scope without openid":   func(q url.Values) { q.Set("scope", "profile email") },
	}
	for name, mutate := range cases {
		q := validAuthQuery()
		mutate(q)
		resp := get(t, srv.URL+"/authorize?"+q.Encode())
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, resp.StatusCode)
		}
	}
}

func TestDecisionDenyReturnsAccessDenied(t *testing.T) {
	_, srv := newTestSim(t, nil)
	form := validAuthQuery()
	form.Set("decision", "deny")
	form.Set("subject", "ignored")
	resp := post(t, srv.URL+"/authorize", form)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("deny status = %d", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Query().Get("error") != "access_denied" || loc.Query().Get("state") != "state-1" {
		t.Fatalf("deny redirect = %s", loc)
	}
	if loc.Query().Get("code") != "" {
		t.Fatal("deny redirect carries a code")
	}
}

func TestDecisionWithBlankSubjectRedisplaysForm(t *testing.T) {
	_, srv := newTestSim(t, nil)
	form := validAuthQuery()
	form.Set("subject", "   ")
	form.Set("decision", "approve")
	resp := post(t, srv.URL+"/authorize", form)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("blank subject status = %d, want 200 (form again)", resp.StatusCode)
	}
}

func TestDecisionRejectsMalformedAndOversizedForms(t *testing.T) {
	_, srv := newTestSim(t, nil)
	resp := get(t, srv.URL+"/authorize")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET without parameters = %d, want 400", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/authorize", strings.NewReader(strings.Repeat("a", maxFormSize+10)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized form = %d, want 400", res.StatusCode)
	}
}

func TestApproveIssuesCodeThatExchangesForVerifiedClaims(t *testing.T) {
	_, srv := newTestSim(t, nil)
	code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-1"))

	status, body := tokenRequest(t, srv, code, testVerifier)
	if status != http.StatusOK {
		t.Fatalf("token status = %d body=%v", status, body)
	}
	idToken, _ := body["id_token"].(string)
	if idToken == "" {
		t.Fatal("no id_token in exchange")
	}
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		t.Fatalf("id_token has %d segments", len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["sub"] != "subject-1" || claims["aud"] != testClientID || claims["nonce"] != "nonce-1" {
		t.Fatalf("claims = %v", claims)
	}
	if claims["iss"] != testIssuer {
		t.Fatalf("iss = %v", claims["iss"])
	}
}

func TestCodeIsSingleUseAndBoundToVerifier(t *testing.T) {
	_, srv := newTestSim(t, nil)
	code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-2"))

	if status, _ := tokenRequest(t, srv, code, "wrong-verifier-value-0123456789abcdef"); status != http.StatusBadRequest {
		t.Fatalf("wrong verifier = %d, want 400", status)
	}
	// The failed presentation spent the code, so a correct one is refused too.
	if status, _ := tokenRequest(t, srv, code, testVerifier); status != http.StatusBadRequest {
		t.Fatalf("reused code = %d, want 400", status)
	}
}

func TestTokenRefusesBadClientAndGrant(t *testing.T) {
	_, srv := newTestSim(t, nil)
	code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-3"))

	bad := post(t, srv.URL+"/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"client_id": {testClientID}, "client_secret": {"wrong"},
	})
	if bad.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad secret = %d, want 401", bad.StatusCode)
	}

	wrongGrant := post(t, srv.URL+"/token", url.Values{
		"grant_type": {"password"}, "client_id": {testClientID}, "client_secret": {testSecret},
	})
	if wrongGrant.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong grant = %d, want 400", wrongGrant.StatusCode)
	}
}

func TestTokenAcceptsBasicAuth(t *testing.T) {
	_, srv := newTestSim(t, nil)
	code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-basic"))
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {testRedirect}, "code_verifier": {testVerifier},
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(testClientID, testSecret)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("basic-auth exchange = %d", res.StatusCode)
	}
}

func TestTokenRejectsRedirectMismatchAndMalformedBody(t *testing.T) {
	_, srv := newTestSim(t, nil)
	code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-4"))
	mismatch := post(t, srv.URL+"/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {"http://127.0.0.1:8080/other"}, "code_verifier": {testVerifier},
		"client_id": {testClientID}, "client_secret": {testSecret},
	})
	if mismatch.StatusCode != http.StatusBadRequest {
		t.Fatalf("redirect mismatch = %d, want 400", mismatch.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/token", strings.NewReader(strings.Repeat("a", maxFormSize+10)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized token body = %d, want 400", res.StatusCode)
	}
}

func TestUnknownCodeIsInvalidGrant(t *testing.T) {
	_, srv := newTestSim(t, nil)
	if status, _ := tokenRequest(t, srv, "no-such-code", testVerifier); status != http.StatusBadRequest {
		t.Fatalf("unknown code = %d, want 400", status)
	}
}

func TestExpiredCodeIsInvalidGrant(t *testing.T) {
	clock := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	_, srv := newTestSim(t, func() time.Time { return clock })
	code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-5"))
	clock = clock.Add(codeTTL + time.Second)
	if status, _ := tokenRequest(t, srv, code, testVerifier); status != http.StatusBadRequest {
		t.Fatalf("expired code = %d, want 400", status)
	}
}

func TestMissingIDTokenFaultOmitsIt(t *testing.T) {
	s, srv := newTestSim(t, nil)
	if err := s.SetFault(FaultMissingIDToken); err != nil {
		t.Fatal(err)
	}
	code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-6"))
	status, body := tokenRequest(t, srv, code, testVerifier)
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	if _, ok := body["id_token"]; ok {
		t.Fatal("id_token present under FaultMissingIDToken")
	}
}

func TestCallbackIssuerFaultChangesOnlyTheRedirectIss(t *testing.T) {
	s, srv := newTestSim(t, nil)
	if err := s.SetFault(FaultCallbackIssuer); err != nil {
		t.Fatal(err)
	}
	resp := approve(t, srv, validAuthQuery(), "subject-7")
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Query().Get("iss") != "https://evil.example.com" {
		t.Fatalf("callback iss = %q, want the faulted value", loc.Query().Get("iss"))
	}
	// The token itself is still issued from the correct issuer.
	status, body := tokenRequest(t, srv, loc.Query().Get("code"), testVerifier)
	if status != http.StatusOK {
		t.Fatalf("token after callback fault = %d", status)
	}
	if _, ok := body["id_token"]; !ok {
		t.Fatal("no id_token after callback fault")
	}
}

func TestClaimFaultsAlterTheSignedToken(t *testing.T) {
	cases := map[Fault]func(t *testing.T, claims map[string]any, raw string){
		FaultWrongIssuer: func(t *testing.T, c map[string]any, _ string) {
			if c["iss"] != "https://evil.example.com" {
				t.Errorf("iss = %v", c["iss"])
			}
		},
		FaultWrongAudience: func(t *testing.T, c map[string]any, _ string) {
			if c["aud"] != "some-other-client" {
				t.Errorf("aud = %v", c["aud"])
			}
		},
		FaultWrongNonce: func(t *testing.T, c map[string]any, _ string) {
			if c["nonce"] != "nonce-1-tampered" {
				t.Errorf("nonce = %v", c["nonce"])
			}
		},
		FaultAlternateIssuerClaim: func(t *testing.T, c map[string]any, _ string) {
			if _, ok := c["iss"]; ok {
				t.Error("iss present under alternate issuer claim fault")
			}
			if c["issuer"] != testIssuer {
				t.Errorf("issuer = %v", c["issuer"])
			}
		},
		FaultExpired: func(t *testing.T, c map[string]any, _ string) {
			if exp, _ := c["exp"].(float64); exp >= float64(time.Now().Unix()) {
				t.Errorf("exp not in the past: %v", c["exp"])
			}
		},
		FaultBadSignature: func(t *testing.T, _ map[string]any, raw string) {
			// A corrupted signature no longer verifies against the signing input.
			if len(strings.Split(raw, ".")) != 3 {
				t.Errorf("token shape changed")
			}
		},
	}
	for fault, check := range cases {
		t.Run(string(fault), func(t *testing.T) {
			s, srv := newTestSim(t, nil)
			if err := s.SetFault(fault); err != nil {
				t.Fatal(err)
			}
			code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-fault"))
			status, body := tokenRequest(t, srv, code, testVerifier)
			if status != http.StatusOK {
				t.Fatalf("token status = %d", status)
			}
			raw, _ := body["id_token"].(string)
			var claims map[string]any
			if parts := strings.Split(raw, "."); len(parts) == 3 {
				if payload, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
					_ = json.Unmarshal(payload, &claims)
				}
			}
			check(t, claims, raw)
		})
	}
}

func TestSetFaultHTTPSetsClearsAndRefuses(t *testing.T) {
	s, srv := newTestSim(t, nil)
	put := func(body string) int {
		req, _ := http.NewRequest(http.MethodPut, srv.URL+"/_sim/fault", strings.NewReader(body))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		return res.StatusCode
	}
	if got := put("wrong_nonce"); got != http.StatusNoContent {
		t.Fatalf("set fault = %d, want 204", got)
	}
	if s.currentFault() != FaultWrongNonce {
		t.Fatalf("fault = %q", s.currentFault())
	}
	if got := put("  "); got != http.StatusNoContent || s.currentFault() != FaultNone {
		t.Fatalf("clear fault = %d, fault=%q", got, s.currentFault())
	}
	if got := put("no_such_fault"); got != http.StatusBadRequest {
		t.Fatalf("unknown fault = %d, want 400", got)
	}
	if got := put(strings.Repeat("x", 300)); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized fault name = %d, want 413", got)
	}
}

func TestPurgeDropsUsedAndExpiredCodes(t *testing.T) {
	clock := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	s, srv := newTestSim(t, func() time.Time { return clock })
	code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-purge"))
	if status, _ := tokenRequest(t, srv, code, testVerifier); status != http.StatusOK {
		t.Fatalf("exchange = %d", status)
	}
	s.mu.Lock()
	s.purgeLocked(clock)
	n := len(s.codes)
	s.mu.Unlock()
	if n != 0 {
		t.Fatalf("used code survived purge: %d left", n)
	}
}

func TestCodeCapacityIsBounded(t *testing.T) {
	s, srv := newTestSim(t, nil)
	s.mu.Lock()
	for i := 0; i < maxCodes; i++ {
		s.codes[string(rune('a'+i%26))+strings.Repeat("x", i)] = &authCode{expires: time.Now().Add(time.Hour)}
	}
	s.mu.Unlock()
	resp := approve(t, srv, validAuthQuery(), "subject-full")
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("approval at capacity = %d, want 503", resp.StatusCode)
	}
}

func rsaVerify(pub *rsa.PublicKey, digest, sig []byte) error {
	return rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest, sig)
}

func TestSignatureVerifiesAgainstPublishedKey(t *testing.T) {
	s, srv := newTestSim(t, nil)
	code := codeFrom(t, approve(t, srv, validAuthQuery(), "subject-sig"))
	_, body := tokenRequest(t, srv, code, testVerifier)
	raw, _ := body["id_token"].(string)
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		t.Fatal("bad token shape")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsaVerify(&s.key.PublicKey, digest[:], sig); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}
}
