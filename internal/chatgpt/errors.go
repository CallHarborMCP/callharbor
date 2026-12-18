package chatgpt

import (
	"errors"
	"fmt"
)

// Sentinel errors are the only classification callers need. Their messages are
// fixed and never include tokens, authorization codes, provider response
// bodies or provider error text.
var (
	// ErrUnavailable means the provider could not be reached, answered 5xx or
	// 429, or returned a malformed or oversized document. Credentials are not
	// known to be bad, so callers keep them and retry later.
	ErrUnavailable = errors.New("chatgpt is unavailable")
	// ErrInvalidGrant means the provider refused an authorization code.
	ErrInvalidGrant = errors.New("chatgpt refused the authorization grant")
	// ErrReauthRequired means the saved credentials can no longer be used and
	// the user must sign in again.
	ErrReauthRequired = errors.New("chatgpt sign-in must be repeated")
	// ErrInvalidClient means the provider rejected the client identifier. It is
	// a configuration fault, not a user fault.
	ErrInvalidClient = errors.New("chatgpt rejected the client identifier")
	// ErrTokenInvalid means an ID token failed verification: signature, issuer,
	// audience, expiry, nonce, subject or algorithm.
	ErrTokenInvalid = errors.New("chatgpt identity token is invalid")
	// ErrAccessDenied means the user refused the authorization request.
	ErrAccessDenied = errors.New("chatgpt sign-in was denied")
	// ErrInvalidCallback means a pasted callback URL is malformed, has the wrong
	// redirect prefix, carries a fragment, is oversized, or lacks code or state.
	ErrInvalidCallback = errors.New("chatgpt callback is invalid")
	// ErrUnauthorized means the provider refused the request for this account
	// (HTTP 403) without indicating that sign-in should be repeated.
	ErrUnauthorized = errors.New("chatgpt refused access for this account")
)

// unavailable wraps ErrUnavailable with a fixed, non-sensitive reason.
func unavailable(reason string) error {
	return fmt.Errorf("%w: %s", ErrUnavailable, reason)
}
