package chatgptconn

import (
	"net/http"
	"time"
)

// newNoRedirectClient returns a client that stops at the first redirect, so a
// test can read the callback URL the provider sends the browser to, without
// contacting the redirect target. The timeout is bounded.
func newNoRedirectClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
