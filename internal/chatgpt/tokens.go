package chatgpt

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zitadel/oidc/v3/pkg/client/rp"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

// Tokens are the credentials returned by an exchange or a refresh. Subject is
// the verified subject of the ID token when one was returned; it is empty when
// the refresh response carried no ID token. The ID token itself is not kept.
type Tokens struct {
	AccessToken  string
	RefreshToken string
	TokenType    string
	ExpiresAt    time.Time
	Scopes       []string
	Subject      string
}

// Identity is the verified subject of the ID token. Only Subject identifies
// the account; Email is a display hint.
type Identity struct {
	Subject string
	Email   string
}

// signingAlgorithms is the pinned ID token signature policy. RS256 only: it is
// the one algorithm discovery advertises for the issuer, so the policy does not
// accept any other algorithm the library might support.
var signingAlgorithms = []string{"RS256"}

// tokenResponse is the provider's token document.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
}

// Exchange trades an authorization code for tokens and verifies the ID token
// against the issued client, the nonce in a, and the provider's JWKS. The
// granted scope may lack PlanUsageScope; that is not an error here. The caller
// decides from HasPlanUsage.
func (c *Client) Exchange(ctx context.Context, a Attempt, issuedClientID, code string) (Tokens, Identity, error) {
	if issuedClientID == "" || code == "" || a.CodeVerifier == "" || a.Nonce == "" {
		return Tokens{}, Identity{}, fmt.Errorf("%w: incomplete exchange", ErrInvalidGrant)
	}
	d, err := c.loadDiscovery(ctx)
	if err != nil {
		return Tokens{}, Identity{}, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", issuedClientID)
	form.Set("code", code)
	form.Set("code_verifier", a.CodeVerifier)
	form.Set("redirect_uri", c.redirectURI)
	form.Set("resource", Resource)
	tr, err := c.postToken(ctx, d.TokenEndpoint, form, false)
	if err != nil {
		return Tokens{}, Identity{}, err
	}
	if tr.IDToken == "" {
		return Tokens{}, Identity{}, ErrTokenInvalid
	}
	claims, err := c.verifyIDToken(ctx, tr.IDToken, issuedClientID, a.Nonce)
	if err != nil {
		return Tokens{}, Identity{}, err
	}
	toks := tr.tokens(time.Now())
	toks.Subject = claims.Subject
	return toks, Identity{Subject: claims.Subject, Email: claims.Email}, nil
}

// Refresh exchanges a refresh token for new credentials. The refresh request
// omits scope. The refresh token rotates: the returned RefreshToken replaces
// the old one. A refresh response may carry an ID token. When it does, that
// token is verified without a nonce check, since refresh responses do not
// echo one.
func (c *Client) Refresh(ctx context.Context, issuedClientID, refreshToken string) (Tokens, error) {
	if issuedClientID == "" || refreshToken == "" {
		return Tokens{}, fmt.Errorf("%w: incomplete refresh", ErrReauthRequired)
	}
	d, err := c.loadDiscovery(ctx)
	if err != nil {
		return Tokens{}, err
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", issuedClientID)
	form.Set("refresh_token", refreshToken)
	form.Set("resource", Resource)
	tr, err := c.postToken(ctx, d.TokenEndpoint, form, true)
	if err != nil {
		return Tokens{}, err
	}
	toks := tr.tokens(time.Now())
	if tr.IDToken != "" {
		claims, err := c.verifyIDToken(ctx, tr.IDToken, issuedClientID, "")
		if err != nil {
			return Tokens{}, err
		}
		toks.Subject = claims.Subject
	}
	return toks, nil
}

// postToken sends a form POST to the token endpoint. A refresh failure with a
// terminal code maps to ErrReauthRequired. An invalid_grant on code exchange
// maps to ErrInvalidGrant. Provider text is never echoed.
func (c *Client) postToken(ctx context.Context, endpoint string, form url.Values, refresh bool) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, unavailable("request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return tokenResponse{}, transportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenBody+1))
	if err != nil {
		return tokenResponse{}, unavailable("read body")
	}
	if int64(len(body)) > maxTokenBody {
		return tokenResponse{}, unavailable("token response too large")
	}
	if resp.StatusCode != http.StatusOK {
		return tokenResponse{}, tokenStatusError(resp.StatusCode, body, refresh)
	}
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return tokenResponse{}, unavailable("malformed token response")
	}
	if tr.AccessToken == "" || tr.RefreshToken == "" {
		return tokenResponse{}, unavailable("token response is incomplete")
	}
	return tr, nil
}

// tokens converts a provider response into Tokens. The expiry is measured from
// the receive time.
func (tr tokenResponse) tokens(now time.Time) Tokens {
	var scopes []string
	if tr.Scope != "" {
		scopes = strings.Fields(tr.Scope)
	}
	return Tokens{
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		TokenType:    tr.TokenType,
		ExpiresAt:    now.Add(time.Duration(tr.ExpiresIn) * time.Second),
		Scopes:       scopes,
	}
}

// terminalRefreshCodes end the session. The caller must clear the tokens and
// ask for sign-in again.
var terminalRefreshCodes = map[string]bool{
	"invalid_grant":             true,
	"invalid_refresh_token":     true,
	"token_expired":             true,
	"refresh_token_expired":     true,
	"refresh_token_invalidated": true,
	"refresh_token_reused":      true,
}

// tokenStatusError classifies a non-200 token response by its error code only.
// Provider text is never returned or logged.
func tokenStatusError(status int, body []byte, refresh bool) error {
	code := providerErrorCode(body)
	if status >= 500 || status == http.StatusTooManyRequests {
		return unavailable(fmt.Sprintf("token status %d", status))
	}
	switch {
	case code == "invalid_client":
		return fmt.Errorf("%w", ErrInvalidClient)
	case refresh && terminalRefreshCodes[code]:
		return fmt.Errorf("%w", ErrReauthRequired)
	case refresh && code == "":
		return unavailable(fmt.Sprintf("token status %d", status))
	case !refresh && code == "invalid_grant":
		return fmt.Errorf("%w", ErrInvalidGrant)
	case !refresh && (status == http.StatusBadRequest || status == http.StatusUnauthorized):
		return fmt.Errorf("%w", ErrInvalidGrant)
	}
	return unavailable(fmt.Sprintf("token status %d", status))
}

// providerErrorCode extracts the OAuth error code from a JSON error body. It
// returns "" for any other body, and the body is never kept.
func providerErrorCode(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		return ""
	}
	return e.Error
}

// verifyIDToken checks an ID token. It requires a valid signature from the
// provider's JWKS, issuer equal to the configured issuer, audience equal to the
// issued client, a non-empty subject and an unexpired exp. A code exchange also
// requires the expected nonce. A refresh response may omit the nonce, but if it
// has one, it must match the expected value. Refresh does not supply an expected
// nonce, so a refresh-time nonce is refused.
func (c *Client) verifyIDToken(ctx context.Context, raw, clientID, nonce string) (*oidc.IDTokenClaims, error) {
	v := rp.NewIDTokenVerifier(c.issuer, clientID, c.keys,
		rp.WithNonce(func(context.Context) string { return nonce }),
		rp.WithSupportedSigningAlgorithms(signingAlgorithms...),
	)
	claims, err := rp.VerifyIDToken[*oidc.IDTokenClaims](ctx, raw, v)
	if err != nil {
		// The library reports a key-set outage through the same chain as a bad
		// signature. Only after a rejection is the JWKS probed to tell them apart.
		if jerr := c.jwksUsable(ctx, c.jwksURI()); jerr != nil {
			return nil, jerr
		}
		return nil, ErrTokenInvalid
	}
	if claims == nil || claims.Subject == "" || claims.Issuer != c.issuer {
		return nil, ErrTokenInvalid
	}
	return claims, nil
}

// jwksURI returns the provider's JWKS URI from the cached discovery document.
func (c *Client) jwksURI() string {
	c.discMu.Lock()
	defer c.discMu.Unlock()
	if c.disc == nil {
		return ""
	}
	return c.disc.JWKSURI
}
