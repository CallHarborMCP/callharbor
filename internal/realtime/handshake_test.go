package realtime

import (
	"errors"
	"testing"
	"time"
)

// TestHandshakeErrorNamesStatusOnly: the upgrade error carries the HTTP status
// and nothing else, so no response body can reach a caller through it.
func TestHandshakeErrorNamesStatusOnly(t *testing.T) {
	var err error = &HandshakeError{Status: 503}
	if got, want := err.Error(), "realtime: websocket upgrade answered with HTTP 503"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	var he *HandshakeError
	if !errors.As(err, &he) || he.Status != 503 {
		t.Fatalf("errors.As did not recover the status: %v", err)
	}
}

// TestEffectiveHandshakeTimeout: zero or negative falls back to the shared
// default, and a positive value is used as given.
func TestEffectiveHandshakeTimeout(t *testing.T) {
	if got := EffectiveHandshakeTimeout(0); got != HandshakeTimeout {
		t.Fatalf("zero = %s, want default %s", got, HandshakeTimeout)
	}
	if got := EffectiveHandshakeTimeout(-time.Second); got != HandshakeTimeout {
		t.Fatalf("negative = %s, want default %s", got, HandshakeTimeout)
	}
	if got := EffectiveHandshakeTimeout(3 * time.Second); got != 3*time.Second {
		t.Fatalf("3s = %s", got)
	}
}
