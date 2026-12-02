//go:build e2e

package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/coder/websocket"
)

// boundaryAccess covers the access edges of TestBoundaries: MCP and REST
// authentication, token revocation, and media stream refusal. Each subtest
// uses its own user, so no subtest's token or session interacts with another.
func boundaryAccess(t *testing.T, cfg Config, admin *Session) {
	t.Helper()
	t.Run("mcp_no_token", func(t *testing.T) {
		testMCPNoToken(t, cfg)
	})
	t.Run("revoked_token", func(t *testing.T) {
		testRevokedToken(t, cfg, admin)
	})
	t.Run("rest_unauthenticated", func(t *testing.T) {
		testRESTUnauthenticated(t, cfg)
	})
	t.Run("media_bad_signature", func(t *testing.T) {
		testMediaBadSignature(t, cfg, admin)
	})
}

// testMCPNoToken posts to /mcp with no Authorization header. The response must
// be 401, and its WWW-Authenticate challenge must carry resource_metadata, the
// protected-resource metadata URL an MCP client follows to find the server.
func testMCPNoToken(t *testing.T, cfg Config) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, cfg.mcpURL(), strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("new mcp request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := cfg.httpClient().Do(req)
	if err != nil {
		t.Fatalf("mcp no token: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("mcp without token = %d, want 401", resp.StatusCode)
	}
	challenge := resp.Header.Get("WWW-Authenticate")
	if !strings.HasPrefix(challenge, "Bearer ") || !strings.Contains(challenge, `resource_metadata="`) {
		t.Fatalf("WWW-Authenticate = %q, want Bearer with resource_metadata", challenge)
	}
	t.Logf("mcp no token: 401, WWW-Authenticate=%s", challenge)
}

// testRevokedToken issues a token, proves it works, revokes it through the
// public RFC 7009 endpoint, and then requires the MCP request to be refused.
// The revoke endpoint answers 200 whether or not the token existed, so the
// refusal is the real check.
func testRevokedToken(t *testing.T, cfg Config, admin *Session) {
	t.Helper()
	user, _ := telephonyUser(t, cfg, admin, "bnd-revoke")
	clientID := registerClient(t, cfg, cfg.BaseURL+callbackPath)
	token := oauthGrant(t, cfg, user, clientID, cfg.BaseURL+callbackPath)
	if status := mcpStatus(t, cfg, token); status == http.StatusUnauthorized {
		t.Fatalf("fresh token refused before revocation (status %d)", status)
	}

	form := url.Values{"token": {token}, "client_id": {clientID}}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		cfg.BaseURL+"/oauth/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("new revoke request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := cfg.httpClient().Do(req)
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke = %d, want 200", resp.StatusCode)
	}

	var status int
	pollUntil(t, "revoked token to be refused", callTimeout, func() bool {
		status = mcpStatus(t, cfg, token)
		return status == http.StatusUnauthorized
	})
	t.Logf("revoked token refused: mcp status %d after revoke", status)
}

// mcpStatus posts to /mcp with a bearer token and returns the HTTP status.
// It does not require success: the caller decides what the status means.
func mcpStatus(t *testing.T, cfg Config, token string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, cfg.mcpURL(), strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("new mcp request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := cfg.httpClient().Do(req)
	if err != nil {
		t.Fatalf("mcp with token: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

// testRESTUnauthenticated reads the owner-scoped call list with no session
// cookie. The response must be 401 with the shared error envelope.
func testRESTUnauthenticated(t *testing.T, cfg Config) {
	t.Helper()
	anon := newSession(t, cfg)
	status, _, body := anon.raw(http.MethodGet, cfg.BaseURL+"/api/v1/calls")
	if status != http.StatusUnauthorized {
		t.Fatalf("GET /api/v1/calls without session = %d %s, want 401", status, truncate(body))
	}
	t.Logf("rest unauthenticated: 401 %s", truncate(body))
}

// testMediaBadSignature opens the media WebSocket for a live call with a
// signature made by a foreign key. The handshake must be refused, and no
// media may be accepted.
func testMediaBadSignature(t *testing.T, cfg Config, admin *Session) {
	t.Helper()
	_, _, _, _, streamURL := boundaryDialedCall(t, cfg, admin, "bnd-media")
	_, foreign, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("foreign key: %v", err)
	}
	c, resp, err := websocket.Dial(context.Background(), streamURL, &websocket.DialOptions{
		HTTPHeader: telnyx.Sign(foreign, time.Now(), []byte(streamURL)),
		HTTPClient: cfg.httpClient(),
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		_ = c.CloseNow()
		t.Fatalf("media dial with a foreign signature was accepted")
	}
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	t.Logf("media bad signature refused: handshake status=%d err=%v", status, err)
	if status != http.StatusUnauthorized {
		t.Fatalf("media handshake with bad signature = %d, want 401", status)
	}
}
