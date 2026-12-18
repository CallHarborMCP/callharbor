package chatgpt_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/chatgpt"
	"github.com/CallHarborMCP/callharbor/internal/chatgptsim"
)

// TestJWKSOutageIsUnavailableNotTokenInvalid covers a JWKS endpoint that
// answers 5xx during an exchange. The library reports that through the same
// chain as a bad signature. The client probes the JWKS after a rejection and
// classifies the outage by the HTTP status, so the result is ErrUnavailable.
// The library version is zitadel/oidc v3.55.1.
func TestJWKSOutageIsUnavailableNotTokenInvalid(t *testing.T) {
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

// TestBadSignatureStillTokenInvalidWithJWKSUp confirms the probe does not
// turn a genuinely bad signature into an outage: the JWKS answers, so the
// rejection stays ErrTokenInvalid.
func TestBadSignatureStillTokenInvalidWithJWKSUp(t *testing.T) {
	c, sim := newClient(t)
	a, cb := signedAttempt(t, c)
	if err := sim.SetFault(chatgptsim.FaultBadSignature); err != nil {
		t.Fatal(err)
	}
	_, _, err := c.Exchange(context.Background(), a, cb.ClientID, cb.Code)
	if !errors.Is(err, chatgpt.ErrTokenInvalid) {
		t.Fatalf("err = %v, want ErrTokenInvalid", err)
	}
}

// TestDiscoveryIssuerMismatchIsUnavailable: a discovery document whose issuer
// differs from the configured one is refused as unavailable, before any
// sign-in is attempted.
func TestDiscoveryIssuerMismatchIsUnavailable(t *testing.T) {
	c, sim := newClient(t)
	sim.SetDiscoveryIssuer("https://evil.example.test")
	_, err := c.AuthURL(context.Background(), mustAttempt(t), chatgpt.AuthOptions{HostID: testHost})
	if !errors.Is(err, chatgpt.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

// TestDiscoveryMissingEndpointIsUnavailable: each required endpoint is checked
// separately. A document without it must not be used.
func TestDiscoveryMissingEndpointIsUnavailable(t *testing.T) {
	for _, field := range []string{"authorization_endpoint", "token_endpoint", "revocation_endpoint", "jwks_uri"} {
		t.Run(field, func(t *testing.T) {
			c, sim := newClient(t)
			sim.SetDiscoveryOmit(field)
			_, err := c.AuthURL(context.Background(), mustAttempt(t), chatgpt.AuthOptions{HostID: testHost})
			if !errors.Is(err, chatgpt.ErrUnavailable) {
				t.Fatalf("missing %s: err = %v, want ErrUnavailable", field, err)
			}
		})
	}
}

// TestRefreshAfterExpiryUsesNewAccessToken: with an injected clock, an access
// token expires, /v1/models rejects it as reauth, and a refresh issues a token
// that is accepted. SetAccessTTL is reflected in ExpiresAt.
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

// TestRefreshIDTokenWithoutNonceIsAccepted: a refresh response carrying an ID
// token that has no nonce is accepted, and the token is returned.
func TestRefreshIDTokenWithoutNonceIsAccepted(t *testing.T) {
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

// TestRefreshIDTokenWithNonceIsTokenInvalid: a refresh ID token that echoes a
// nonce is refused. Refresh responses do not carry the code's nonce, so one
// present is a defect.
func TestRefreshIDTokenWithNonceIsTokenInvalid(t *testing.T) {
	c, sim := newClient(t)
	_, cb, first, _ := firstSignIn(t, c)
	sim.SetRefreshIDToken(true, true)
	_, err := c.Refresh(context.Background(), cb.ClientID, first.RefreshToken)
	if !errors.Is(err, chatgpt.ErrTokenInvalid) {
		t.Fatalf("err = %v, want ErrTokenInvalid", err)
	}
}

// TestDifferentSubjectIsReturnedForCallerToEnforce: Exchange verifies the ID
// token and returns its subject as-is. A different account from the saved one
// is the caller's to reject, so the identity comes back with the new subject.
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

// mustAttempt returns a registration attempt for URL-only checks.
func mustAttempt(t *testing.T) chatgpt.Attempt {
	t.Helper()
	a, err := chatgpt.NewAttempt(chatgpt.DynamicClientID)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
