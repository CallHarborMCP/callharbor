package aiprofile

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// chatGPTEndpoint is the only place a chatgpt profile may send the owner's
// ChatGPT token: the host of the configured ChatGPT API base, on the matching
// scheme. A profile pointed anywhere else is refused, so the token never
// reaches a third-party gateway.
type chatGPTEndpoint struct {
	host   string
	scheme string
}

// newChatGPTEndpoint derives the allowed endpoint from the ChatGPT API base. An
// https base admits wss only. A loopback http base, which tests use, admits ws.
func newChatGPTEndpoint(apiBase string) (*chatGPTEndpoint, error) {
	u, err := url.Parse(apiBase)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, errors.New("aiprofile: chatgpt api base must be an absolute url")
	}
	switch u.Scheme {
	case "https":
		return &chatGPTEndpoint{host: u.Host, scheme: "wss"}, nil
	case "http":
		switch u.Hostname() {
		case "127.0.0.1", "localhost", "::1":
			return &chatGPTEndpoint{host: u.Host, scheme: "ws"}, nil
		}
	}
	return nil, errors.New("aiprofile: chatgpt api base must be https")
}

// allows reports whether raw names the configured host on the configured scheme,
// with no userinfo.
func (c *chatGPTEndpoint) allows(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	return u.Scheme == c.scheme && strings.EqualFold(u.Host, c.host)
}

// WithChatGPTAPIBase sets the ChatGPT API base that chatgpt profile endpoints
// must name. Until it is set, every chatgpt profile write is refused.
func (h *Handler) WithChatGPTAPIBase(apiBase string) (*Handler, error) {
	ep, err := newChatGPTEndpoint(apiBase)
	if err != nil {
		return h, err
	}
	h.chatgpt = ep
	return h, nil
}

// buildChatGPT applies the chatgpt credential rules to a write that has already
// resolved its common fields. The owner's ChatGPT token is the bearer, so the
// profile carries no key of its own: a key or key reference in the body is
// refused, any stored one is cleared, and the endpoint must be on the ChatGPT
// host. On failure the response is written and the result is false.
func (h *Handler) buildChatGPT(w http.ResponseWriter, in profileInput, prof *storage.AIProfile) bool {
	keyGiven := in.APIKey != nil && *in.APIKey != ""
	secretGiven := len(in.APISecretID) > 0 && string(in.APISecretID) != "null"
	if keyGiven || secretGiven {
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidInput)
		return false
	}
	if prof.Protocol != storage.AIProtocolLive || h.chatgpt == nil || !h.chatgpt.allows(prof.EndpointURL) {
		writeError(w, http.StatusBadRequest, "invalid_input", msgInvalidInput)
		return false
	}
	prof.APISecretID = ""
	prof.APIKeyOwned = false
	return true
}
