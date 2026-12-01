package realtime

import (
	"errors"
	"fmt"
	"time"
)

// Handshake timeout bounds, in whole seconds, that a profile may configure.
const (
	MinHandshakeSeconds = 2
	MaxHandshakeSeconds = 30
)

// ErrProviderRejected reports that the provider answered the startup exchange
// with an error event. The provider's own text is never returned to callers.
var ErrProviderRejected = errors.New("realtime: provider rejected the session")

// HandshakeError reports a WebSocket upgrade the server answered with a plain
// HTTP response. Status is that response's status code. It carries no body,
// so provider text cannot reach a caller through it.
type HandshakeError struct {
	Status int
}

func (e *HandshakeError) Error() string {
	return fmt.Sprintf("realtime: websocket upgrade answered with HTTP %d", e.Status)
}

// EffectiveHandshakeTimeout returns d, or HandshakeTimeout when d is zero. A
// profile that does not set a timeout keeps the shared default.
func EffectiveHandshakeTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return HandshakeTimeout
	}
	return d
}
