//go:build e2e

package e2e

import (
	"context"
	"errors"
	"net"
	"time"
)

// streamItem is one outbound read from the Telnyx media stream, or the
// terminal error that ended the reader.
type streamItem struct {
	frame []byte
	err   error
}

// startStreamReader starts the one reader goroutine for a media stream. It
// reads with the run's own context and no per-read timeout. A coder/websocket
// read whose context expires closes the connection, so a timed read would
// tear down our own stream during any idle gap. Waiters select on the returned
// channel and their own deadline instead.
//
// The reader stops at the first error, sends it once, and closes the channel.
// It exits when ctx is cancelled, which the caller does at the end of the run.
func startStreamReader(ctx context.Context, s streamReceiver) <-chan streamItem {
	out := make(chan streamItem, 64)
	go func() {
		defer close(out)
		for {
			b, err := s.Recv(ctx)
			if err != nil {
				select {
				case out <- streamItem{err: err}:
				case <-ctx.Done():
				}
				return
			}
			select {
			case out <- streamItem{frame: b}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// streamReceiver is the read side of a Telnyx media stream. It exists so the
// reader can be exercised without a live WebSocket.
type streamReceiver interface {
	Recv(ctx context.Context) ([]byte, error)
}

// isDeadlineErr reports whether err is an expired wait rather than a broken
// stream. Only the run's overall deadline may end a wait without failing.
func isDeadlineErr(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

// nextFrame waits for the next item or the deadline. It returns the frame, a
// timeout flag when the deadline passed first, and fails the test for any
// broken-stream error with its real cause.
func nextFrame(what string, items <-chan streamItem, deadline time.Time) (frame []byte, timedOut bool, fail error) {
	wait := time.Until(deadline)
	if wait <= 0 {
		return nil, true, nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case it, ok := <-items:
		if !ok {
			return nil, false, errors.New(what + ": media reader closed without an error")
		}
		if it.err != nil {
			if isDeadlineErr(it.err) {
				return nil, true, nil
			}
			return nil, false, it.err
		}
		return it.frame, false, nil
	case <-timer.C:
		return nil, true, nil
	}
}
