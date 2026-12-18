package chatgpt

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Revoke asks the provider to revoke a refresh token. A 200 means success,
// including for a token that was already invalid. Any other outcome is an
// error, and the caller decides whether to clear local credentials anyway.
func (c *Client) Revoke(ctx context.Context, issuedClientID, refreshToken string) error {
	if issuedClientID == "" || refreshToken == "" {
		return fmt.Errorf("%w: incomplete revocation", ErrInvalidGrant)
	}
	d, err := c.loadDiscovery(ctx)
	if err != nil {
		return err
	}
	form := url.Values{}
	form.Set("token", refreshToken)
	form.Set("token_type_hint", "refresh_token")
	form.Set("client_id", issuedClientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.RevocationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return unavailable("request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxTokenBody))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%w", ErrInvalidClient)
	}
	return unavailable(fmt.Sprintf("revocation status %d", resp.StatusCode))
}

// HasPlanUsage reports whether the granted scopes include plan usage. Without
// it, sign-in may still be kept, but no inference is allowed.
func HasPlanUsage(scopes []string) bool {
	for _, s := range scopes {
		if s == PlanUsageScope {
			return true
		}
	}
	return false
}
