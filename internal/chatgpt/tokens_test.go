package chatgpt_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
)

// signIn runs the browser half against the simulator: it asks for the
// authorization URL, follows the redirect the way a browser would, and returns
// the callback URL the user would paste back.
func signIn(t *testing.T, c *chatgpt.Client, a chatgpt.Attempt) string {
	t.Helper()
	raw, err := c.AuthURL(context.Background(), a, chatgpt.AuthOptions{HostID: testHost})
	if err != nil {
		t.Fatalf("auth url: %v", err)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(raw)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status %d", resp.StatusCode)
	}
	return resp.Header.Get("Location")
}

// callbackFor parses the pasted callback and returns the code and issued
// client id. It fails the test on a parse error.
func callbackFor(t *testing.T, raw string) chatgpt.Callback {
	t.Helper()
	cb, err := chatgpt.ParseCallbackURL(raw, "http://127.0.0.1:1455/auth/callback")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	return cb
}

// firstSignIn completes a registration and returns the attempt, callback and
// tokens with the issued client id.
func firstSignIn(t *testing.T, c *chatgpt.Client) (chatgpt.Attempt, chatgpt.Callback, chatgpt.Tokens, chatgpt.Identity) {
	t.Helper()
	a, err := chatgpt.NewAttempt(chatgpt.DynamicClientID)
	if err != nil {
		t.Fatal(err)
	}
	cb := callbackFor(t, signIn(t, c, a))
	if cb.ClientID == "" {
		t.Fatal("registration returned no client_id")
	}
	toks, id, err := c.Exchange(context.Background(), a, cb.ClientID, cb.Code)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	return a, cb, toks, id
}

func TestExchangeSucceedsAndReturnsVerifiedIdentity(t *testing.T) {
	c, sim := newClient(t)
	sim.SetSubject("user-sub-42", "person@example.test")
	_, cb, toks, id := firstSignIn(t, c)
	if id.Subject != "user-sub-42" || id.Email != "person@example.test" {
		t.Fatalf("identity = %+v", id)
	}
	if !chatgpt.HasPlanUsage(toks.Scopes) {
		t.Fatalf("plan usage scope missing: %v", toks.Scopes)
	}
	if toks.AccessToken == "" || toks.RefreshToken == "" || toks.Subject == "" || toks.ExpiresAt.IsZero() {
		t.Fatalf("tokens incomplete")
	}
	if !sim.ValidAccessToken(toks.AccessToken) {
		t.Fatal("sim does not know the issued access token")
	}
	if !strings.HasPrefix(cb.ClientID, "oaiapp_") {
		t.Fatalf("issued client id = %q", cb.ClientID)
	}
}

func TestAuthorizeRecordsNoSecrets(t *testing.T) {
	c, sim := newClient(t)
	firstSignIn(t, c)
	q := sim.LastAuthorizeParams()
	if q.Get("state") != "" || q.Get("nonce") != "" || q.Get("code_challenge") != "" {
		t.Fatalf("sim recorded secret params: %v", q)
	}
	if q.Get("agent_name_hint") != "CallHarbor" {
		t.Fatalf("agent_name_hint = %q", q.Get("agent_name_hint"))
	}
}

func TestIDTokenFaultsAreTokenInvalid(t *testing.T) {
	faults := []chatgptsim.Fault{
		chatgptsim.FaultWrongNonce,
		chatgptsim.FaultWrongAud,
		chatgptsim.FaultBadSignature,
		chatgptsim.FaultExpiredIDToken,
	}
	for _, f := range faults {
		t.Run(string(f), func(t *testing.T) {
			c, sim := newClient(t)
			a, err := chatgpt.NewAttempt(chatgpt.DynamicClientID)
			if err != nil {
				t.Fatal(err)
			}
			cb := callbackFor(t, signIn(t, c, a))
			if err := sim.SetFault(f); err != nil {
				t.Fatal(err)
			}
			_, _, err = c.Exchange(context.Background(), a, cb.ClientID, cb.Code)
			if !errors.Is(err, chatgpt.ErrTokenInvalid) {
				t.Fatalf("fault %s: err = %v, want ErrTokenInvalid", f, err)
			}
			// The JWKS answers in these cases, so the probe must not turn a
			// rejected token into an outage.
			if errors.Is(err, chatgpt.ErrUnavailable) {
				t.Fatalf("fault %s: a rejected token must not be reported as an outage", f)
			}
		})
	}
}

func TestCodeReplayIsInvalidGrant(t *testing.T) {
	c, _ := newClient(t)
	a, cb := signedAttempt(t, c)
	if _, _, err := c.Exchange(context.Background(), a, cb.ClientID, cb.Code); err != nil {
		t.Fatalf("first exchange: %v", err)
	}
	_, _, err := c.Exchange(context.Background(), a, cb.ClientID, cb.Code)
	if !errors.Is(err, chatgpt.ErrInvalidGrant) {
		t.Fatalf("replay err = %v, want ErrInvalidGrant", err)
	}
}

func TestPKCEMismatchIsInvalidGrant(t *testing.T) {
	c, _ := newClient(t)
	a, cb := signedAttempt(t, c)
	wrong := a
	wrong.CodeVerifier = a.CodeVerifier + "-other"
	_, _, err := c.Exchange(context.Background(), wrong, cb.ClientID, cb.Code)
	if !errors.Is(err, chatgpt.ErrInvalidGrant) {
		t.Fatalf("pkce mismatch err = %v, want ErrInvalidGrant", err)
	}
}

func TestMissingPlanScopeExchangeSucceedsWithoutPlanUsage(t *testing.T) {
	c, sim := newClient(t)
	if err := sim.SetFault(chatgptsim.FaultNoPlanScope); err != nil {
		t.Fatal(err)
	}
	_, _, toks, _ := firstSignIn(t, c)
	if chatgpt.HasPlanUsage(toks.Scopes) {
		t.Fatalf("plan usage reported with scopes %v", toks.Scopes)
	}
}

// A JWKS endpoint that answers 5xx during an exchange is an outage, not a bad
// token. The library reports the outage through the same chain as a bad
// signature, so the client probes the JWKS after a rejection and classifies it
// by the HTTP status. The library version is zitadel/oidc v3.55.1.
func TestJWKSOutageDuringExchangeIsUnavailableNotTokenInvalid(t *testing.T) {
	c, sim := newClient(t)
	a, cb := signedAttempt(t, c)
	if err := sim.SetFault(chatgptsim.FaultJWKS5xx); err != nil {
		t.Fatal(err)
	}
	_, _, err := c.Exchange(context.Background(), a, cb.ClientID, cb.Code)
	if !errors.Is(err, chatgpt.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if errors.Is(err, chatgpt.ErrTokenInvalid) {
		t.Fatal("a JWKS outage must not be reported as an invalid token")
	}
}

// With an injected clock, an access token expires, /v1/models rejects it as
// reauth, and a refresh issues a token that is accepted. SetAccessTTL is
// reflected in ExpiresAt.
func TestRefreshAfterExpiryUsesNewAccessToken(t *testing.T) {
	c, sim := newClient(t)
	sim.SetAccessTTL(90 * time.Second)

	before := time.Now()
	_, cb, first, _ := firstSignIn(t, c)
	// The TTL is checked against the wall clock with a tolerance, not a sleep:
	// ExpiresAt must sit 90s after the sign-in, within 30s either way.
	if d := first.ExpiresAt.Sub(before); d < 60*time.Second || d > 120*time.Second {
		t.Fatalf("first ExpiresAt is %v after sign-in, want about 90s", d)
	}
	if _, err := c.ListModels(context.Background(), first.AccessToken); err != nil {
		t.Fatalf("models with fresh token: %v", err)
	}

	sim.ExpireAccessTokens()
	if _, err := c.ListModels(context.Background(), first.AccessToken); !errors.Is(err, chatgpt.ErrReauthRequired) {
		t.Fatalf("expired token err = %v, want ErrReauthRequired", err)
	}

	next, err := c.Refresh(context.Background(), cb.ClientID, first.RefreshToken)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if d := time.Until(next.ExpiresAt); d < 60*time.Second || d > 120*time.Second {
		t.Fatalf("refreshed ExpiresAt is %v from now, want about 90s", d)
	}
	if _, err := c.ListModels(context.Background(), next.AccessToken); err != nil {
		t.Fatalf("models with refreshed token: %v", err)
	}
}

// A refresh response whose ID token has no nonce is accepted, and the verified
// subject is returned.
func TestRefreshIDTokenWithoutNonceReturnsSubject(t *testing.T) {
	c, sim := newClient(t)
	_, cb, first, _ := firstSignIn(t, c)
	sim.SetRefreshIDToken(true, false)
	next, err := c.Refresh(context.Background(), cb.ClientID, first.RefreshToken)
	if err != nil {
		t.Fatalf("refresh with nonce-less ID token: %v", err)
	}
	if next.Subject == "" {
		t.Fatal("refresh did not return the verified subject")
	}
}

// A refresh ID token that carries a nonce is verified without a nonce check, so
// the rotated tokens come back with the verified subject. Refresh does not match
// a nonce, so a nonce present is not grounds to refuse.
func TestRefreshIDTokenWithNonceIsAcceptedWithSubject(t *testing.T) {
	c, sim := newClient(t)
	sim.SetSubject("refresh-sub", "person@example.test")
	_, cb, first, _ := firstSignIn(t, c)
	sim.SetRefreshIDToken(true, true)
	next, err := c.Refresh(context.Background(), cb.ClientID, first.RefreshToken)
	if err != nil {
		t.Fatalf("refresh with nonce-carrying ID token: %v", err)
	}
	if next.Subject != "refresh-sub" || next.IDTokenUnverified {
		t.Fatalf("subject = %q unverified = %v, want verified refresh-sub", next.Subject, next.IDTokenUnverified)
	}
}

// Once the token endpoint has returned tokens they are returned even when the
// refresh ID token cannot be verified. A JWKS outage is the case where the ID
// token is valid but the key set cannot be read. The rotated tokens come back
// with no subject, and the caller is told the token was not verified.
func TestRefreshKeepsRotatedTokensWhenIDTokenUnverifiable(t *testing.T) {
	// A fresh client has not loaded the key set, so the refresh must fetch the
	// JWKS, and the outage reaches it. The sign-in client's cached keys would
	// hide the outage.
	c, sim := newClient(t)
	_, cb, first, _ := firstSignIn(t, c)
	sim.SetRefreshIDToken(true, false)
	fresh, err := chatgpt.New(chatgpt.Config{
		Issuer: sim.Base(), APIBaseURL: sim.Base() + "/v1", HTTPClient: &http.Client{Timeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sim.SetFault(chatgptsim.FaultJWKS5xx); err != nil {
		t.Fatal(err)
	}
	next, err := fresh.Refresh(context.Background(), cb.ClientID, first.RefreshToken)
	if err != nil {
		t.Fatalf("refresh with unverifiable ID token: %v, want the rotated tokens", err)
	}
	if next.AccessToken == "" || next.RefreshToken == "" || next.RefreshToken == first.RefreshToken {
		t.Fatal("rotated tokens were not returned")
	}
	if next.Subject != "" || !next.IDTokenUnverified {
		t.Fatalf("subject = %q unverified = %v, want empty subject and unverified", next.Subject, next.IDTokenUnverified)
	}
}

// A different account on exchange is returned as-is for the caller to enforce.
// Exchange verifies the ID token and returns its subject, so the identity comes
// back with the new subject, and the caller decides whether it is the saved one.
func TestDifferentSubjectIsReturnedForCallerToEnforce(t *testing.T) {
	c, sim := newClient(t)
	sim.SetSubject("saved-sub", "saved@example.test")
	_, _, _, first := firstSignIn(t, c)
	if first.Subject != "saved-sub" {
		t.Fatalf("baseline subject = %q", first.Subject)
	}

	if err := sim.SetFault(chatgptsim.FaultDifferentSubject); err != nil {
		t.Fatal(err)
	}
	a, err := chatgpt.NewAttempt(chatgpt.DynamicClientID)
	if err != nil {
		t.Fatal(err)
	}
	cb := callbackFor(t, signIn(t, c, a))
	_, id, err := c.Exchange(context.Background(), a, cb.ClientID, cb.Code)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if id.Subject == "saved-sub" || id.Subject == "" {
		t.Fatalf("subject = %q, want a subject different from the saved one", id.Subject)
	}
}

func TestRefreshRotatesTokens(t *testing.T) {
	c, _ := newClient(t)
	_, cb, first, _ := firstSignIn(t, c)
	next, err := c.Refresh(context.Background(), cb.ClientID, first.RefreshToken)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if next.RefreshToken == first.RefreshToken || next.AccessToken == first.AccessToken {
		t.Fatal("refresh did not rotate tokens")
	}
	if next.ExpiresAt.IsZero() {
		t.Fatal("refresh returned no expiry")
	}
}

func TestRefreshReuseIsReauthRequired(t *testing.T) {
	c, _ := newClient(t)
	_, cb, first, _ := firstSignIn(t, c)
	if _, err := c.Refresh(context.Background(), cb.ClientID, first.RefreshToken); err != nil {
		t.Fatalf("first refresh: %v", err)
	}
	_, err := c.Refresh(context.Background(), cb.ClientID, first.RefreshToken)
	if !errors.Is(err, chatgpt.ErrReauthRequired) {
		t.Fatalf("reuse err = %v, want ErrReauthRequired", err)
	}
}

func TestRefreshInvalidGrantIsReauthRequired(t *testing.T) {
	c, sim := newClient(t)
	_, cb, first, _ := firstSignIn(t, c)
	if err := sim.SetFault(chatgptsim.FaultRefreshInvalidGrant); err != nil {
		t.Fatal(err)
	}
	_, err := c.Refresh(context.Background(), cb.ClientID, first.RefreshToken)
	if !errors.Is(err, chatgpt.ErrReauthRequired) {
		t.Fatalf("err = %v, want ErrReauthRequired", err)
	}
}

func TestToken5xxIsUnavailableForExchangeAndRefresh(t *testing.T) {
	c, sim := newClient(t)
	a, cb := signedAttempt(t, c)
	if err := sim.SetFault(chatgptsim.FaultToken5xx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Exchange(context.Background(), a, cb.ClientID, cb.Code); !errors.Is(err, chatgpt.ErrUnavailable) {
		t.Fatalf("exchange err = %v, want ErrUnavailable", err)
	}
	if _, err := c.Refresh(context.Background(), cb.ClientID, "any-token"); !errors.Is(err, chatgpt.ErrUnavailable) {
		t.Fatalf("refresh err = %v, want ErrUnavailable", err)
	}
}

func TestAccessDeniedCallbackIsNotAnAttempt(t *testing.T) {
	c, sim := newClient(t)
	if err := sim.SetFault(chatgptsim.FaultAccessDenied); err != nil {
		t.Fatal(err)
	}
	a, err := chatgpt.NewAttempt(chatgpt.DynamicClientID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = chatgpt.ParseCallbackURL(signIn(t, c, a), "http://127.0.0.1:1455/auth/callback")
	if !errors.Is(err, chatgpt.ErrAccessDenied) {
		t.Fatalf("err = %v, want ErrAccessDenied", err)
	}
}

func TestRevokeConfirmsAndInvalidatesRefreshToken(t *testing.T) {
	c, sim := newClient(t)
	_, cb, first, _ := firstSignIn(t, c)
	if err := c.Revoke(context.Background(), cb.ClientID, first.RefreshToken); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if sim.Counts().Revocations != 1 {
		t.Fatalf("revocations = %d", sim.Counts().Revocations)
	}
	_, err := c.Refresh(context.Background(), cb.ClientID, first.RefreshToken)
	if !errors.Is(err, chatgpt.ErrReauthRequired) {
		t.Fatalf("refresh after revoke err = %v, want ErrReauthRequired", err)
	}
}

func TestListModelsKeepsListedUniqueInOrder(t *testing.T) {
	c, _ := newClient(t)
	_, _, toks, _ := firstSignIn(t, c)
	got, err := c.ListModels(context.Background(), toks.AccessToken)
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	want := []string{"gpt-live-preview", "gpt-realtime-mini", "gpt-audio"}
	if len(got) != len(want) {
		t.Fatalf("models = %+v, want %v", got, want)
	}
	for i, m := range got {
		if m.ID != want[i] {
			t.Fatalf("model %d = %q, want %q", i, m.ID, want[i])
		}
	}
	if got[0].DisplayName != "GPT Live Preview" {
		t.Fatalf("first duplicate kept the wrong entry: %q", got[0].DisplayName)
	}
}

func TestListModels401IsReauthRequired(t *testing.T) {
	c, sim := newClient(t)
	_, _, toks, _ := firstSignIn(t, c)
	if err := sim.SetFault(chatgptsim.FaultModels401); err != nil {
		t.Fatal(err)
	}
	_, err := c.ListModels(context.Background(), toks.AccessToken)
	if !errors.Is(err, chatgpt.ErrReauthRequired) {
		t.Fatalf("err = %v, want ErrReauthRequired", err)
	}
}

func TestListModels5xxIsUnavailable(t *testing.T) {
	c, sim := newClient(t)
	_, _, toks, _ := firstSignIn(t, c)
	if err := sim.SetFault(chatgptsim.FaultModels5xx); err != nil {
		t.Fatal(err)
	}
	_, err := c.ListModels(context.Background(), toks.AccessToken)
	if !errors.Is(err, chatgpt.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

// TestErrorsNeverEchoTokens drives every failure path that carries provider
// text and checks that no token value appears in any error string.
func TestErrorsNeverEchoTokens(t *testing.T) {
	c, sim := newClient(t)
	a, cb := signedAttempt(t, c)
	toks, _, err := c.Exchange(context.Background(), a, cb.ClientID, cb.Code)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	secrets := []string{toks.AccessToken, toks.RefreshToken, cb.Code}
	var errs []error
	_, _, e := c.Exchange(context.Background(), a, cb.ClientID, cb.Code)
	errs = append(errs, e)
	_, e = c.Refresh(context.Background(), cb.ClientID, toks.RefreshToken)
	errs = append(errs, e)
	_, e = c.Refresh(context.Background(), cb.ClientID, toks.RefreshToken)
	errs = append(errs, e)
	_, e = c.ListModels(context.Background(), "not-a-valid-token")
	errs = append(errs, e)
	if err := sim.SetFault(chatgptsim.FaultModels5xx); err != nil {
		t.Fatal(err)
	}
	_, e = c.ListModels(context.Background(), toks.AccessToken)
	errs = append(errs, e)
	for _, e := range errs {
		if e == nil {
			continue
		}
		for _, s := range secrets {
			if s != "" && strings.Contains(e.Error(), s) {
				t.Fatalf("error %q echoes a secret", e.Error())
			}
		}
	}
}

// signedAttempt returns an attempt and a parsed callback for a fresh first
// registration, without exchanging the code.
func signedAttempt(t *testing.T, c *chatgpt.Client) (chatgpt.Attempt, chatgpt.Callback) {
	t.Helper()
	a, err := chatgpt.NewAttempt(chatgpt.DynamicClientID)
	if err != nil {
		t.Fatal(err)
	}
	return a, callbackFor(t, signIn(t, c, a))
}
