package telnyxfake

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
)

// Stream is the Telnyx side of one bidirectional media WebSocket. It dials
// CallHarbor's media endpoint and signs the upgrade exactly as Telnyx does.
//
// A pump goroutine reads the connection for the stream's whole life and hands
// text messages to Recv in order. Pings are answered by that read loop, so Ping
// completes even when the test is not waiting in Recv.
type Stream struct {
	conn *websocket.Conn
	in   chan []byte
	// stop is closed by Close, so a pump blocked handing a message to a Recv
	// that never comes can exit.
	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
	// cancelRead ends the pump's blocked connection read when Close runs. It is
	// separate from the dial ctx, which callers cancel while the stream is in use.
	cancelRead context.CancelFunc
	// readErr is written by the pump before in is closed, and read by Recv only
	// after in is closed, so the close orders the two.
	readErr error
}

// DialOption configures DialMedia. Options are optional, so existing callers
// are unaffected.
type DialOption func(*websocket.DialOptions)

// WithHTTPClient sets the client used for the upgrade. Tests use it to trust a
// test CA for a TLS media origin.
func WithHTTPClient(hc *http.Client) DialOption {
	return func(o *websocket.DialOptions) { o.HTTPClient = hc }
}

// DialMedia opens a signed media stream to streamURL. The signature covers the
// exact streamURL, so the server must be configured with the same string.
func DialMedia(ctx context.Context, streamURL string, key ed25519.PrivateKey, now time.Time, opts ...DialOption) (*Stream, error) {
	h := telnyx.Sign(key, now, []byte(streamURL))
	do := &websocket.DialOptions{HTTPHeader: h}
	for _, o := range opts {
		o(do)
	}
	c, resp, err := websocket.Dial(ctx, streamURL, do)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, fmt.Errorf("telnyxfake: dial media: %w", err)
	}
	c.SetReadLimit(telnyx.MaxMediaFrame)
	readCtx, cancelRead := context.WithCancel(context.Background())
	s := &Stream{conn: c, in: make(chan []byte), stop: make(chan struct{}), done: make(chan struct{}), cancelRead: cancelRead}
	go s.pump(readCtx)
	return s, nil
}

// pump reads the connection until it fails, passing each text message to Recv.
// A binary message ends the pump with an error. It exits when Close is called.
func (s *Stream) pump(ctx context.Context) {
	defer close(s.done)
	defer close(s.in)
	for {
		typ, b, err := s.conn.Read(ctx)
		if err != nil {
			s.readErr = err
			return
		}
		if typ != websocket.MessageText {
			s.readErr = fmt.Errorf("telnyxfake: unexpected binary frame from CallHarbor")
			return
		}
		select {
		case s.in <- b:
		case <-s.stop:
			return
		}
	}
}

// Send writes one client→CallHarbor text frame.
func (s *Stream) Send(ctx context.Context, frame []byte) error {
	return s.conn.Write(ctx, websocket.MessageText, frame)
}

// Recv returns one CallHarbor→Telnyx text frame. Once the stream has ended it
// returns the error that ended it.
func (s *Stream) Recv(ctx context.Context) ([]byte, error) {
	select {
	case b, ok := <-s.in:
		if !ok {
			if s.readErr != nil {
				return nil, s.readErr
			}
			return nil, fmt.Errorf("telnyxfake: media stream closed")
		}
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Ping sends a WebSocket ping and waits for CallHarbor's pong. The pump's read
// loop receives the pong, so Ping completes while the stream is open. A server
// that stops reading cannot answer, and Ping then fails at ctx's deadline.
func (s *Stream) Ping(ctx context.Context) error {
	return s.conn.Ping(ctx)
}

// Close closes the media stream and waits for the pump to exit. Close may be
// called more than once.
func (s *Stream) Close() error {
	err := s.conn.CloseNow()
	s.stopOnce.Do(func() { close(s.stop) })
	s.cancelRead()
	<-s.done
	return err
}
