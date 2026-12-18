package chatgpt

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Model is one entry of the models list that the user may select.
type Model struct {
	ID          string
	DisplayName string
}

// ListModels fetches the models visible to the account. Only entries with
// visibility "list" are kept, in server order, with duplicate slugs removed.
// The body and the entry count are bounded. A 401 means the access token was
// rejected and sign-in must be repeated; 403 is ErrUnauthorized; any other
// failure is ErrUnavailable.
func (c *Client) ListModels(ctx context.Context, accessToken string) ([]Model, error) {
	if accessToken == "" {
		return nil, ErrReauthRequired
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiBase+"/models", nil)
	if err != nil {
		return nil, unavailable("request")
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, transportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("%w", ErrReauthRequired)
	}
	if resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w", ErrUnauthorized)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBody+1))
	if err != nil {
		return nil, unavailable("read body")
	}
	if int64(len(body)) > maxModelsBody {
		return nil, unavailable("models response too large")
	}
	var doc struct {
		Models []struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Visibility  string `json:"visibility"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, unavailable("malformed models response")
	}
	seen := make(map[string]bool, len(doc.Models))
	out := make([]Model, 0, len(doc.Models))
	for _, m := range doc.Models {
		if m.Visibility != "list" {
			continue
		}
		slug := strings.TrimSpace(m.Slug)
		if slug == "" {
			return nil, unavailable("model without slug")
		}
		if seen[slug] {
			continue
		}
		seen[slug] = true
		out = append(out, Model{ID: slug, DisplayName: m.DisplayName})
		if len(out) > maxModels {
			return nil, unavailable("too many models")
		}
	}
	return out, nil
}

// statusError maps a non-200 response on a plain GET (discovery or JWKS) to a
// sentinel. Only the numeric status is kept; provider text is not echoed. A
// 401 on discovery is not a sign-in problem, so it is unavailable.
func statusError(status int) error {
	return unavailable(fmt.Sprintf("status %d", status))
}
