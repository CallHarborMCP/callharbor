package chatgpt

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/go-jose/go-jose/v4"
)

// jwksUsable reads the provider's JWKS document and reports whether it yields
// at least one parseable key. It is consulted only after the library rejected
// an ID token, to decide between a key-set outage (ErrUnavailable) and a bad
// token (ErrTokenInvalid). The library gives no typed error for a JWKS 5xx,
// so this probe classifies it from the HTTP status and the document shape.
// Neither the library's messages nor the body reach the caller.
func (c *Client) jwksUsable(ctx context.Context, uri string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return unavailable("jwks request")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return unavailable(fmt.Sprintf("jwks status %d", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoveryBody+1))
	if err != nil {
		return unavailable("jwks read")
	}
	if int64(len(body)) > maxDiscoveryBody {
		return unavailable("jwks too large")
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil || len(set.Keys) == 0 {
		return unavailable("jwks malformed")
	}
	for _, raw := range set.Keys {
		var key jose.JSONWebKey
		if key.UnmarshalJSON(raw) == nil {
			return nil
		}
	}
	return unavailable("jwks has no usable key")
}
