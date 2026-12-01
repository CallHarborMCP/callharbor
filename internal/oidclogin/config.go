// Package oidclogin reads the optional standard OIDC provider configuration.
// It only parses and validates; the relying party, the login flow and the
// HTTP routes live in other packages. A missing configuration file means OIDC
// is off and local sign-in is unchanged.
package oidclogin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// MaxProviders bounds how many identity providers one installation lists.
	MaxProviders = 16
	// maxFileBytes bounds the configuration file. Real files are a few KB.
	maxFileBytes = 64 << 10

	maxDisplayName  = 64
	maxClientID     = 256
	maxClientSecret = 512
	maxScopes       = 10
	maxScopeLength  = 64
	maxIssuerLength = 512
)

// DefaultScopes is used when a provider does not list scopes.
var DefaultScopes = []string{"openid", "profile", "email"}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// Provider is one validated, ready-to-use identity provider. Issuer is the
// normalized form used for discovery, token verification and identity keys.
// ClientSecret is sensitive; it is never logged or returned by any API.
type Provider struct {
	ID           string
	DisplayName  string
	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string
	AllowSignup  bool
	// RedirectURI is the callback registered at the provider.
	RedirectURI string
}

type file struct {
	Providers []providerEntry `json:"providers"`
}

type providerEntry struct {
	ID               string   `json:"id"`
	DisplayName      string   `json:"display_name"`
	Issuer           string   `json:"issuer"`
	ClientID         string   `json:"client_id"`
	ClientSecret     *string  `json:"client_secret"`
	ClientSecretFile *string  `json:"client_secret_file"`
	Scopes           []string `json:"scopes"`
	AllowSignup      bool     `json:"allow_signup"`
}

// LoadFile reads and validates the configuration at path. publicURL is the
// installation origin; the redirect URI of each provider is built from it, so
// an empty publicURL is an error when any provider is configured.
func LoadFile(path, publicURL string) ([]Provider, error) {
	f, err := os.Open(path) // #nosec G304 -- path is the operator-set CALLHARBOR_OIDC_CONFIG_FILE, an absolute path chosen by the installation owner
	if err != nil {
		return nil, fmt.Errorf("read OIDC configuration: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read OIDC configuration: %w", err)
	}
	if len(data) > maxFileBytes {
		return nil, errors.New("OIDC configuration is larger than 64 KiB")
	}
	return Parse(data, publicURL)
}

// Parse validates raw configuration JSON. Unknown fields and trailing content
// are refused. Errors name the field at fault and never include a secret.
func Parse(data []byte, publicURL string) ([]Provider, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f file
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("OIDC configuration is not valid JSON for this format: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("OIDC configuration has content after the JSON object")
	}
	if len(f.Providers) > MaxProviders {
		return nil, fmt.Errorf("providers: at most %d providers are allowed", MaxProviders)
	}
	if len(f.Providers) > 0 && publicURL == "" {
		return nil, errors.New("CALLHARBOR_PUBLIC_URL must be set when OIDC providers are configured")
	}

	var out []Provider
	ids := map[string]bool{}
	issuers := map[string]string{}
	var errs []error
	for i, e := range f.Providers {
		p, err := validateEntry(e, i, publicURL)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if ids[p.ID] {
			errs = append(errs, fmt.Errorf("providers[%d].id: %q is already used by another provider", i, p.ID))
			continue
		}
		ids[p.ID] = true
		if other, dup := issuers[p.Issuer]; dup {
			errs = append(errs, fmt.Errorf("providers[%d].issuer: issuer collision with provider %q; each issuer may be configured once", i, other))
			continue
		}
		issuers[p.Issuer] = p.ID
		out = append(out, p)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("invalid OIDC configuration: %w", err)
	}
	return out, nil
}

func validateEntry(e providerEntry, i int, publicURL string) (Provider, error) {
	field := func(name string) string { return fmt.Sprintf("providers[%d].%s", i, name) }
	var errs []error

	if !idPattern.MatchString(e.ID) {
		errs = append(errs, fmt.Errorf("%s: must match ^[a-z0-9][a-z0-9-]{0,31}$", field("id")))
	}
	if n := utf8.RuneCountInString(e.DisplayName); n < 1 || n > maxDisplayName {
		errs = append(errs, fmt.Errorf("%s: must be 1 to %d characters", field("display_name"), maxDisplayName))
	}
	issuer, err := normalizeIssuer(e.Issuer)
	if err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", field("issuer"), err))
	}
	if e.ClientID == "" || len(e.ClientID) > maxClientID || strings.ContainsAny(e.ClientID, " \t\r\n") {
		errs = append(errs, fmt.Errorf("%s: must be 1 to %d characters with no spaces", field("client_id"), maxClientID))
	}
	secret, err := clientSecret(e, field)
	if err != nil {
		errs = append(errs, err)
	}
	scopes, err := normalizeScopes(e.Scopes)
	if err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", field("scopes"), err))
	}
	if len(errs) > 0 {
		return Provider{}, errors.Join(errs...)
	}
	return Provider{
		ID: e.ID, DisplayName: e.DisplayName, Issuer: issuer, ClientID: e.ClientID,
		ClientSecret: secret, Scopes: scopes, AllowSignup: e.AllowSignup,
		RedirectURI: publicURL + "/api/oidc/" + e.ID + "/callback",
	}, nil
}

// clientSecret requires exactly one of client_secret and client_secret_file.
// The file is read and its trailing newline removed.
func clientSecret(e providerEntry, field func(string) string) (string, error) {
	switch {
	case e.ClientSecret != nil && e.ClientSecretFile != nil:
		return "", fmt.Errorf("%s: set exactly one of client_secret and client_secret_file", field("client_secret"))
	case e.ClientSecret == nil && e.ClientSecretFile == nil:
		return "", fmt.Errorf("%s: set client_secret or client_secret_file", field("client_secret"))
	case e.ClientSecret != nil:
		s := *e.ClientSecret
		if s == "" || len(s) > maxClientSecret {
			return "", fmt.Errorf("%s: must be 1 to %d characters", field("client_secret"), maxClientSecret)
		}
		return s, nil
	default:
		raw, err := os.ReadFile(*e.ClientSecretFile)
		if err != nil {
			// The path is not echoed: it is configuration, and the error text
			// from the OS can name it. The field name is enough to find it.
			return "", fmt.Errorf("%s: file cannot be read", field("client_secret_file"))
		}
		s := strings.TrimRight(string(raw), "\r\n")
		if s == "" || len(s) > maxClientSecret {
			return "", fmt.Errorf("%s: file must hold 1 to %d characters", field("client_secret_file"), maxClientSecret)
		}
		return s, nil
	}
}

func normalizeScopes(in []string) ([]string, error) {
	if in == nil {
		return append([]string(nil), DefaultScopes...), nil
	}
	if len(in) == 0 || len(in) > maxScopes {
		return nil, fmt.Errorf("must list 1 to %d scopes", maxScopes)
	}
	hasOpenID := false
	seen := map[string]bool{}
	for _, s := range in {
		if s == "" || len(s) > maxScopeLength || strings.ContainsAny(s, " \t\r\n\"\\") {
			return nil, fmt.Errorf("scope %q is not a valid token", s)
		}
		if seen[s] {
			return nil, fmt.Errorf("scope %q is listed twice", s)
		}
		seen[s] = true
		if s == "openid" {
			hasOpenID = true
		}
	}
	if !hasOpenID {
		return nil, errors.New("must include openid")
	}
	return append([]string(nil), in...), nil
}

// normalizeIssuer accepts an absolute https issuer (http only for loopback
// hosts). Query, fragment and userinfo are refused. The scheme and host are
// lowercased, a default port is removed and a trailing slash is trimmed, so
// one issuer has exactly one spelling.
func normalizeIssuer(raw string) (string, error) {
	if raw == "" || len(raw) > maxIssuerLength {
		return "", fmt.Errorf("must be an absolute https URL of at most %d characters", maxIssuerLength)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("must be an absolute https URL")
	}
	if u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Host == "" {
		return "", errors.New("must be an absolute URL with no userinfo, query or fragment")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("must include a host")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(host) {
			return "", errors.New("http is allowed only for loopback hosts; use https")
		}
	default:
		return "", errors.New("scheme must be https")
	}
	port := u.Port()
	if port != "" && (u.Scheme != "https" || port != "443") && (u.Scheme != "http" || port != "80") {
		checked, err := parsePort(port)
		if err != nil {
			return "", err
		}
		port = checked
	} else {
		port = ""
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "" {
		authority += ":" + port
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	return u.Scheme + "://" + authority + path, nil
}

// parsePort accepts a decimal port from 1 to 65535 without leading zeros.
func parsePort(port string) (string, error) {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return "", errors.New("port must be between 1 and 65535")
	}
	return port, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
