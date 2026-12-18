package chatgpt

import (
	"fmt"
	"net/url"
	"strings"
)

// maxCallbackURL bounds the pasted callback URL before it is parsed.
const maxCallbackURL = 4096

// Callback is the parsed authorization response pasted back by the user.
type Callback struct {
	Code     string
	State    string
	ClientID string
	Error    string
}

// ParseCallbackURL validates a pasted callback URL against redirectURI. Scheme,
// host and path must match exactly. Only the port may differ, because the
// docs allow the loopback port to vary. A fragment or a userinfo part is
// refused. A provider error (access_denied) is returned as Error, not as a
// failure of the URL itself. Errors never echo the pasted URL.
func ParseCallbackURL(raw string, redirectURI string) (Callback, error) {
	if raw == "" || len(raw) > maxCallbackURL {
		return Callback{}, fmt.Errorf("%w: length", ErrInvalidCallback)
	}
	got, err := url.Parse(raw)
	if err != nil {
		return Callback{}, fmt.Errorf("%w: malformed", ErrInvalidCallback)
	}
	want, err := url.Parse(redirectURI)
	if err != nil {
		return Callback{}, fmt.Errorf("chatgpt: redirect uri: %w", err)
	}
	if got.Scheme != want.Scheme || got.Hostname() != want.Hostname() || got.Path != want.Path {
		return Callback{}, fmt.Errorf("%w: wrong redirect", ErrInvalidCallback)
	}
	if got.Fragment != "" || got.RawFragment != "" || got.User != nil || got.Opaque != "" {
		return Callback{}, fmt.Errorf("%w: fragment", ErrInvalidCallback)
	}
	q := got.Query()
	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			return Callback{Error: "access_denied", State: q.Get("state")}, ErrAccessDenied
		}
		return Callback{Error: "other"}, ErrInvalidCallback
	}
	cb := Callback{Code: q.Get("code"), State: q.Get("state"), ClientID: q.Get("client_id")}
	if cb.Code == "" || cb.State == "" {
		return Callback{}, fmt.Errorf("%w: missing code or state", ErrInvalidCallback)
	}
	if strings.ContainsAny(cb.Code, " \t\r\n") || strings.ContainsAny(cb.State, " \t\r\n") {
		return Callback{}, fmt.Errorf("%w: malformed values", ErrInvalidCallback)
	}
	return cb, nil
}
