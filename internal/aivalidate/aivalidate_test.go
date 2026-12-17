package aivalidate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// fakeResolver returns one fixed outcome, so each test targets one branch.
type fakeResolver struct {
	prof realtime.Profile
	err  error
}

func (r fakeResolver) Resolve(context.Context, string, string) (realtime.Profile, error) {
	return r.prof, r.err
}

// fakeSession records that it was closed. AppendAudio and Next are never called
// by the probe, which closes the session without sending audio, so they fail
// the test if they run.
type fakeSession struct {
	closed *bool
	t      *testing.T
}

func (s fakeSession) AppendAudio(context.Context, []byte) error {
	s.t.Error("probe sent audio")
	return nil
}

func (s fakeSession) Next(context.Context) (realtime.Event, error) {
	s.t.Error("probe read an event")
	return realtime.Event{}, nil
}

func (s fakeSession) Close() error { *s.closed = true; return nil }

// fakeDialer returns a fixed dial error, or a session that records its close.
func fakeDialer(t *testing.T, err error, closed *bool) realtime.Dialers {
	dial := func(context.Context, realtime.Profile) (realtime.Session, error) {
		if err != nil {
			return nil, err
		}
		return fakeSession{closed: closed, t: t}, nil
	}
	return realtime.Dialers{realtime.ProtocolRealtime: dial, realtime.ProtocolLive: dial}
}

func check(t *testing.T, resolver ProfileResolver, dialers realtime.Dialers) Result {
	t.Helper()
	res, err := NewProbe(resolver, dialers).Check(context.Background(), "alice", "ai_x")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	return res
}

// TestProbeVerifiesAndClosesWithoutAudio: a successful dial is verified, and the
// session is closed before the probe returns.
func TestProbeVerifiesAndClosesWithoutAudio(t *testing.T) {
	closed := false
	res := check(t, fakeResolver{prof: realtime.Profile{Protocol: realtime.ProtocolRealtime}}, fakeDialer(t, nil, &closed))
	if res.Status != StatusVerified || res.Reason != "" {
		t.Fatalf("result = %+v, want verified with no reason", res)
	}
	if !closed {
		t.Fatal("probe returned without closing the session")
	}
}

// liveRecord is what the Live fake observed during one probe.
type liveRecord struct {
	closed    bool // the socket was closed
	ctxLive   bool // the close context was not done when the close ran
	ctxBound  bool // the close context had a deadline
	usedClose bool // CloseGracefully ran, rather than the plain Close
	plain     bool // the plain Close ran
}

// liveSession is a GPT-Live session fake. CloseGracefully returns closeErr when
// set, or a confirmed close otherwise. Audio and reads fail the test, because the
// probe must not send or read them.
type liveSession struct {
	t        *testing.T
	closeErr error
	rec      *liveRecord
}

func (s liveSession) AppendAudio(context.Context, []byte) error {
	s.t.Error("probe sent audio on a Live session")
	return nil
}

func (s liveSession) Next(context.Context) (realtime.Event, error) {
	s.t.Error("probe read an event on a Live session outside the close exchange")
	return realtime.Event{}, nil
}

func (s liveSession) Close() error {
	s.rec.plain = true
	s.rec.closed = true
	return nil
}

func (s liveSession) CloseGracefully(ctx context.Context) (realtime.Event, error) {
	s.rec.usedClose = true
	s.rec.closed = true
	s.rec.ctxLive = ctx.Err() == nil
	_, s.rec.ctxBound = ctx.Deadline()
	if s.closeErr != nil {
		return realtime.Event{}, s.closeErr
	}
	return realtime.Event{Kind: realtime.EventClosed, CloseReason: "close_requested"}, nil
}

// TestProbeLiveClose covers the Live close exchange. A confirmed close and a
// missing acknowledgement both verify the profile, and only the missing one is
// flagged. Either way the socket is closed through CloseGracefully, with a live
// deadline-bounded context, even when the request context is already cancelled.
func TestProbeLiveClose(t *testing.T) {
	cases := []struct {
		name        string
		closeErr    error
		unconfirmed bool
	}{
		{"confirmed close", nil, false},
		{"missing acknowledgement", errors.New("closed without session.closed"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := &liveRecord{}
			reqCtx, cancel := context.WithCancel(context.Background())
			cancel()
			dialers := realtime.Dialers{realtime.ProtocolLive: func(context.Context, realtime.Profile) (realtime.Session, error) {
				return liveSession{t: t, closeErr: c.closeErr, rec: rec}, nil
			}}
			res, err := NewProbe(fakeResolver{prof: realtime.Profile{Protocol: realtime.ProtocolLive}}, dialers).Check(reqCtx, "alice", "ai_x")
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if res.Status != StatusVerified || res.Reason != "" {
				t.Fatalf("result = %+v, want verified with no reason", res)
			}
			if res.CloseUnconfirmed != c.unconfirmed {
				t.Fatalf("CloseUnconfirmed = %v, want %v", res.CloseUnconfirmed, c.unconfirmed)
			}
			if !rec.usedClose || rec.plain {
				t.Fatalf("Live close used plain Close=%v, graceful=%v; want CloseGracefully", rec.plain, rec.usedClose)
			}
			if !rec.closed {
				t.Fatal("socket left open")
			}
			if !rec.ctxLive {
				t.Fatal("a cancelled request context cancelled the Live close")
			}
			if !rec.ctxBound {
				t.Fatal("Live close ran without a deadline")
			}
		})
	}
}

// TestProbeReasonCodes maps each fixed reason to the error that produces it.
func TestProbeReasonCodes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"endpoint blocked", fmt.Errorf("dial: %w", realtime.ErrSSRFBlocked), ReasonEndpointBlocked},
		{"capability mismatch", fmt.Errorf("%w: format", realtime.ErrCapability), ReasonCapabilityMismatch},
		{"protocol mismatch from adapter", fmt.Errorf("%w: first event", realtime.ErrProtocol), ReasonProtocolMismatch},
		{"provider rejected", fmt.Errorf("session.update rejected: %w", realtime.ErrProviderRejected), ReasonProviderRejected},
		{"auth rejected", &realtime.HandshakeError{Status: 401}, ReasonAuthRejected},
		{"forbidden is auth", &realtime.HandshakeError{Status: 403}, ReasonAuthRejected},
		{"plain http is not websocket", &realtime.HandshakeError{Status: 200}, ReasonNotWebSocket},
		{"not found is not websocket", &realtime.HandshakeError{Status: 404}, ReasonNotWebSocket},
		{"timeout", context.DeadlineExceeded, ReasonTimeout},
		{"unreachable", errors.New("connection refused"), ReasonUnreachable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			closed := false
			res := check(t, fakeResolver{prof: realtime.Profile{Protocol: realtime.ProtocolRealtime}}, fakeDialer(t, c.err, &closed))
			if res.Status != StatusFailed || res.Reason != c.want {
				t.Fatalf("result = %+v, want failed/%s", res, c.want)
			}
			if closed {
				t.Fatal("a failed dial reported a session to close")
			}
		})
	}
}

// TestProbeTimeoutFromNetError: a net-level timeout is a timeout, not unreachable.
func TestProbeTimeoutFromNetError(t *testing.T) {
	var ne net.Error = timeoutErr{}
	closed := false
	res := check(t, fakeResolver{prof: realtime.Profile{Protocol: realtime.ProtocolRealtime}}, fakeDialer(t, ne, &closed))
	if res.Reason != ReasonTimeout {
		t.Fatalf("net timeout reason = %q, want timeout", res.Reason)
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// TestProbeResolverFailures maps resolver outcomes to reason codes, and passes a
// missing profile through as ErrNotFound.
func TestProbeResolverFailures(t *testing.T) {
	closed := false
	d := fakeDialer(t, nil, &closed)
	if res := check(t, fakeResolver{err: ErrNoAPIKey}, d); res.Reason != ReasonNoAPIKey {
		t.Fatalf("no key reason = %q", res.Reason)
	}
	if res := check(t, fakeResolver{err: ErrSecretsUnavailable}, d); res.Reason != ReasonSecretsUnavailable {
		t.Fatalf("secrets reason = %q", res.Reason)
	}
	if _, err := NewProbe(fakeResolver{err: ErrNotFound}, d).Check(context.Background(), "alice", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing profile err = %v, want ErrNotFound", err)
	}
	if closed {
		t.Fatal("a resolver failure dialed a session")
	}
}

// TestProbeNeverReturnsProviderText: the reason is one of the fixed codes, even
// when the provider's own text is in the error.
func TestProbeNeverReturnsProviderText(t *testing.T) {
	secretText := "secret provider message sk-live-123"
	closed := false
	res := check(t, fakeResolver{prof: realtime.Profile{Protocol: realtime.ProtocolRealtime}},
		fakeDialer(t, fmt.Errorf("%w: %s", realtime.ErrProviderRejected, secretText), &closed))
	if res.Reason != ReasonProviderRejected {
		t.Fatalf("reason = %q", res.Reason)
	}
	if res.Reason == secretText {
		t.Fatal("provider text reached the reason")
	}
}

// TestRequirementsMatchCalls pins the probe to the same requirements a call
// uses, so a passing probe means a call would be accepted.
func TestRequirementsMatchCalls(t *testing.T) {
	if Requirements.Format.Encoding != "PCMU" || Requirements.Format.SampleRate != 8000 || !Requirements.TwoPartyTranscript {
		t.Fatalf("requirements = %+v, want PCMU 8k with two-party transcript", Requirements)
	}
}
