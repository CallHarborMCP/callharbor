package chatgpt

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/oauth2"
)

// Attempt is the secret material of one sign-in. Only the State is shown to
// the browser, inside the authorization URL. The nonce and the PKCE verifier
// stay on the server. ClientID is DynamicClientID for a first registration, or
// the issued client_id for a reauthorization.
type Attempt struct {
	State        string
	Nonce        string
	CodeVerifier string
	ClientID     string
}

// NewAttempt draws fresh random state, nonce and PKCE verifier for clientID.
func NewAttempt(clientID string) (Attempt, error) {
	if clientID == "" {
		return Attempt{}, fmt.Errorf("chatgpt: client id is required")
	}
	state, err := randomString(32)
	if err != nil {
		return Attempt{}, err
	}
	nonce, err := randomString(32)
	if err != nil {
		return Attempt{}, err
	}
	return Attempt{State: state, Nonce: nonce, CodeVerifier: oauth2.GenerateVerifier(), ClientID: clientID}, nil
}

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("chatgpt: random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// AuthOptions carries reauthorization hints. Hints apply only to an issued
// client: a first registration sends agent_name_hint instead.
type AuthOptions struct {
	// HostID is the installation's stable ext_agent_host_id (urn:uuid:...).
	HostID string
	// IDTokenHint is a retained ID token, sent as id_token_hint on reauth.
	IDTokenHint string
	// LoginHint is the account email, sent as login_hint on reauth.
	LoginHint string
}

// AuthURL builds the authorization request. The endpoint comes from discovery.
// agent_name_hint is sent only for DynamicClientID. id_token_hint and
// login_hint are sent only for an issued client.
func (c *Client) AuthURL(ctx context.Context, a Attempt, o AuthOptions) (string, error) {
	if a.State == "" || a.Nonce == "" || a.CodeVerifier == "" || a.ClientID == "" {
		return "", fmt.Errorf("chatgpt: incomplete attempt")
	}
	if o.HostID == "" {
		return "", fmt.Errorf("chatgpt: host id is required")
	}
	d, err := c.loadDiscovery(ctx)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(d.AuthorizationEndpoint)
	if err != nil {
		return "", unavailable("authorization endpoint")
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", a.ClientID)
	q.Set("redirect_uri", c.redirectURI)
	q.Set("scope", strings.Join(Scopes, " "))
	q.Set("resource", Resource)
	q.Set("state", a.State)
	q.Set("nonce", a.Nonce)
	q.Set("code_challenge", oauth2.S256ChallengeFromVerifier(a.CodeVerifier))
	q.Set("code_challenge_method", "S256")
	q.Set("ext_agent_host_id", o.HostID)
	if a.ClientID == DynamicClientID {
		q.Set("agent_name_hint", c.agentName)
	} else {
		if o.IDTokenHint != "" {
			q.Set("id_token_hint", o.IDTokenHint)
		}
		if o.LoginHint != "" {
			q.Set("login_hint", o.LoginHint)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// NewHostID returns a stable-form installation identifier, "urn:uuid:" plus a
// random version 4 UUID.
func NewHostID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("chatgpt: random: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
