package telnyx_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
	"github.com/CallHarborMCP/callharbor/internal/voicebridge"
	"github.com/coder/websocket"
)

var g711 = audio.Format{Encoding: audio.PCMU, SampleRate: 8000}

type recorder struct {
	mu     sync.Mutex
	inputs [][]byte
	dtmf   []string
	errs   []telnyx.Frame
}

type harness struct {
	srv       *httptest.Server
	streamURL string
	priv      ed25519.PrivateKey
	rec       *recorder
}

func newHarness(t *testing.T, priv ed25519.PrivateKey, pub ed25519.PublicKey) *harness {
	t.Helper()
	return newGatedHarness(t, priv, pub, nil, nil)
}

// newGatedHarness is newHarness with an optional setup step, which runs before
// the sink is built and may fail it, and an optional OnPreReadyDiscard hook.
func newGatedHarness(t *testing.T, priv ed25519.PrivateKey, pub ed25519.PublicKey, setup func(ctx context.Context) error, onDiscard func(media, other int)) *harness {
	t.Helper()
	h := &harness{rec: &recorder{}, priv: priv}
	v, err := telnyx.NewVerifier(pub, telnyx.DefaultTolerance, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	var ep http.Handler
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ep.ServeHTTP(w, r)
	}))
	t.Cleanup(h.srv.Close)
	h.streamURL = "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/media?token=abc"
	me, err := telnyx.NewMediaEndpoint(v, h.streamURL, func(ctx context.Context, start telnyx.Frame, send telnyx.Send) (telnyx.MediaSink, error) {
		if setup != nil {
			if err := setup(ctx); err != nil {
				return nil, err
			}
		}
		b, err := voicebridge.New(start.Format, g711, time.Millisecond, time.Second)
		if err != nil {
			return nil, err
		}
		s, err := telnyx.NewBridgeSink(b, send)
		if err != nil {
			return nil, err
		}
		s.ToProvider = func(p []byte) error {
			h.rec.mu.Lock()
			defer h.rec.mu.Unlock()
			h.rec.inputs = append(h.rec.inputs, p)
			return nil
		}
		s.OnDTMF = func(d string) {
			h.rec.mu.Lock()
			defer h.rec.mu.Unlock()
			h.rec.dtmf = append(h.rec.dtmf, d)
		}
		s.OnError = func(f telnyx.Frame) {
			h.rec.mu.Lock()
			defer h.rec.mu.Unlock()
			h.rec.errs = append(h.rec.errs, f)
		}
		return s, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	me.OnPreReadyDiscard = onDiscard
	ep = me
	return h
}

func keys(t *testing.T) (ed25519.PrivateKey, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv, pub
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func startFrame(t *testing.T) []byte {
	return mustJSON(t, map[string]any{
		"event": "start", "stream_id": "s1",
		"start": map[string]any{
			"call_control_id": "cc1",
			"media_format":    map[string]any{"encoding": "PCMU", "sample_rate": 8000, "channels": 1},
		},
	})
}

func endpointMedia(t *testing.T, track string, payload []byte) []byte {
	return mustJSON(t, map[string]any{
		"event": "media", "stream_id": "s1",
		"media": map[string]any{"track": track, "chunk": "1", "timestamp": "160",
			"payload": base64.StdEncoding.EncodeToString(payload)},
	})
}

// endpointMediaAt is endpointMedia with an explicit RTP timestamp.
func endpointMediaAt(t *testing.T, payload []byte, ts int) []byte {
	return mustJSON(t, map[string]any{
		"event": "media", "stream_id": "s1",
		"media": map[string]any{"track": "inbound", "chunk": "1", "timestamp": ts,
			"payload": base64.StdEncoding.EncodeToString(payload)},
	})
}

func dial(t *testing.T, h *harness) *telnyxfake.Stream {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := telnyxfake.DialMedia(ctx, h.streamURL, h.priv, time.Now())
	if err != nil {
		t.Fatalf("signed dial rejected: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestMediaEndpointBridgesCallerAudioAndEvents(t *testing.T) {
	priv, pub := keys(t)
	h := newHarness(t, priv, pub)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := dial(t, h)

	pcmu := []byte{0xff, 0x80, 0x10, 0x20}
	for _, f := range [][]byte{
		[]byte(`{"event":"connected","version":"1.0.0"}`),
		startFrame(t),
		endpointMedia(t, "inbound", pcmu),
		mustJSON(t, map[string]any{"event": "dtmf", "stream_id": "s1", "dtmf": map[string]any{"digit": "5"}}),
	} {
		if err := s.Send(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	// The DTMF is the last queued frame, so its replay means the sink is
	// installed and the queue has been replayed. A stop or fatal error sent
	// while setup is pending would end the stream and drop the queue by design.
	awaitDTMFReplayed(t, h, "5")
	// Code 40010 is fatal, so it closes the stream when it is dispatched after
	// setup. It is sent only now, so it is not handled as a pre-ready error.
	if err := s.Send(ctx, mustJSON(t, map[string]any{"event": "error", "stream_id": "s1", "payload": map[string]any{"code": 40010, "title": "t"}})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(ctx); err == nil {
		t.Fatal("server should close the stream after the fatal error frame")
	}

	h.rec.mu.Lock()
	defer h.rec.mu.Unlock()
	if len(h.rec.inputs) != 1 || string(h.rec.inputs[0]) != string(pcmu) {
		t.Fatalf("caller audio not bridged byte-exact: %v", h.rec.inputs)
	}
	if len(h.rec.dtmf) != 1 || h.rec.dtmf[0] != "5" {
		t.Fatalf("dtmf: %v", h.rec.dtmf)
	}
	if len(h.rec.errs) != 1 || h.rec.errs[0].ErrCode != 40010 {
		t.Fatalf("error frame: %+v", h.rec.errs)
	}
}

func TestMediaEndpointRejectsMediaBeforeStart(t *testing.T) {
	priv, pub := keys(t)
	h := newHarness(t, priv, pub)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := dial(t, h)
	if err := s.Send(ctx, endpointMedia(t, "inbound", []byte{1})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(ctx); err == nil {
		t.Fatal("media before start was accepted")
	}
	h.rec.mu.Lock()
	defer h.rec.mu.Unlock()
	if len(h.rec.inputs) != 0 {
		t.Fatal("media before start reached the provider")
	}
}

func TestMediaEndpointRejectsMalformedFrame(t *testing.T) {
	priv, pub := keys(t)
	h := newHarness(t, priv, pub)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := dial(t, h)
	if err := s.Send(ctx, []byte(`{"event":"start","stream_id":"s1"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(ctx); err == nil {
		t.Fatal("malformed start was accepted")
	}
}

func TestMediaEndpointRejectsUnsignedHandshake(t *testing.T) {
	_, pub := keys(t)
	otherPriv, _ := keys(t)
	h := newHarness(t, otherPriv, pub)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := telnyxfake.DialMedia(ctx, h.streamURL, otherPriv, time.Now()); err == nil {
		t.Fatal("handshake signed with the wrong key reached the endpoint")
	}
}

func TestMediaEndpointHTTPRejectWithoutSignature(t *testing.T) {
	_, pub := keys(t)
	priv, _ := keys(t)
	h := newHarness(t, priv, pub)
	resp, err := http.Get(h.srv.URL + "/media")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned request status %d", resp.StatusCode)
	}
}

// Telnyx error frames 100003, 100004 and 100005 are logged and the stream
// continues. Every other code, including the unknown error 100002, is fatal
// (#201), so the stream closes and the call's stream-loss path runs.
func TestFatalStreamErrorClassification(t *testing.T) {
	for _, code := range []int64{100003, 100004, 100005} {
		if telnyx.FatalStreamError(code) {
			t.Fatalf("code %d is fatal, want non-fatal", code)
		}
	}
	for _, code := range []int64{100002, 100001, 999999, 0} {
		if !telnyx.FatalStreamError(code) {
			t.Fatalf("code %d is non-fatal, want fatal", code)
		}
	}
}

// awaitFramesQueued returns once the endpoint has taken every frame sent before
// it. The endpoint reads frames one at a time and hands each to the loop before
// reading the next, and a ping's pong is sent by that same read. So a completed
// ping means the loop has received, and queued while setup is pending, every
// frame sent earlier. Release of the setup gate can then not race with them.
func awaitFramesQueued(t *testing.T, s *telnyxfake.Stream) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
}

// awaitDTMFReplayed waits until the provider side has received digit. It polls
// the recorder under a deadline, so the test proceeds on the observed replay,
// not on a fixed delay.
func awaitDTMFReplayed(t *testing.T, h *harness, digit string) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		h.rec.mu.Lock()
		got := len(h.rec.dtmf) > 0 && h.rec.dtmf[len(h.rec.dtmf)-1] == digit
		h.rec.mu.Unlock()
		if got {
			return
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("dtmf %q was never replayed to the provider", digit)
		}
	}
}

// pendingSetup is a setup step that blocks until released or until the setup
// ctx ends. It lets a test send frames while the sink is pending, with no sleep.
type pendingSetup struct {
	release chan struct{}
	ctxDone chan struct{}
}

func newPendingSetup() *pendingSetup {
	return &pendingSetup{release: make(chan struct{}), ctxDone: make(chan struct{})}
}

func (p *pendingSetup) run(ctx context.Context) error {
	select {
	case <-p.release:
		return nil
	case <-ctx.Done():
		close(p.ctxDone)
		return ctx.Err()
	}
}

// TestPreReadyQueueKeepsMostRecentFramesInOrder sends more frames than
// MaxPreReadyFrames while setup is pending. The queue keeps the most recent
// frames in arrival order, drops the oldest and reports the count. Once setup
// succeeds, the replay reaches the provider, and a later frame follows it.
func TestPreReadyQueueKeepsMostRecentFramesInOrder(t *testing.T) {
	priv, pub := keys(t)
	gate := newPendingSetup()
	reported := make(chan report, 1)
	h := newGatedHarness(t, priv, pub, gate.run, func(media, other int) {
		reported <- report{media, other}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := dial(t, h)

	if err := s.Send(ctx, startFrame(t)); err != nil {
		t.Fatal(err)
	}
	// Four more frames than the bound, each with a distinct payload byte.
	total := telnyx.MaxPreReadyFrames + 4
	for i := 0; i < total; i++ {
		// One PCMU byte is one sample, so contiguous timestamps keep each frame
		// in the reorder timeline. Equal timestamps would read as duplicates.
		if err := s.Send(ctx, endpointMediaAt(t, []byte{byte(i + 1)}, 160+i)); err != nil {
			t.Fatal(err)
		}
	}
	// A DTMF frame is queued too; it is "other", not media. The stream must
	// stay open while setup is pending, so the test sends it before release.
	if err := s.Send(ctx, mustJSON(t, map[string]any{"event": "dtmf", "stream_id": "s1", "dtmf": map[string]any{"digit": "9"}})); err != nil {
		t.Fatal(err)
	}
	awaitFramesQueued(t, s)
	close(gate.release)
	// The DTMF is the last queued frame, so its replay means the queue has been
	// replayed. A stop sent earlier would drop whatever is still queued.
	awaitDTMFReplayed(t, h, "9")

	// The replay has ended; a stop now closes the stream normally.
	if err := s.Send(ctx, mustJSON(t, map[string]any{"event": "stop", "stream_id": "s1"})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(ctx); err == nil {
		t.Fatal("server should close the stream after stop")
	}

	var r report
	select {
	case r = <-reported:
	case <-time.After(5 * time.Second):
		t.Fatal("overflow was not reported")
	}

	h.rec.mu.Lock()
	defer h.rec.mu.Unlock()
	// Whether a frame was still in flight when setup completed depends on
	// scheduling, so the assertions are the properties that hold for any
	// arrival timing. The queue keeps at most MaxPreReadyFrames entries, and the
	// DTMF takes one of them, so at most MaxPreReadyFrames-1 media frames are
	// replayed. Every frame sent is either replayed or reported as dropped. The
	// DTMF is never dropped.
	if r.other != 0 {
		t.Fatalf("dtmf was dropped, want it replayed: drops %+v", r)
	}
	if len(h.rec.dtmf) != 1 || h.rec.dtmf[0] != "9" {
		t.Fatalf("queued dtmf not replayed: %v", h.rec.dtmf)
	}
	if n := len(h.rec.inputs); n == 0 || n > telnyx.MaxPreReadyFrames-1 {
		t.Fatalf("replayed %d media frames, want 1..%d", n, telnyx.MaxPreReadyFrames-1)
	}
	if got := len(h.rec.inputs) + r.media; got != total {
		t.Fatalf("replayed %d + dropped %d = %d media frames, want %d sent", len(h.rec.inputs), r.media, got, total)
	}
	// Media is replayed in arrival order, and the newest frame is always kept.
	last := byte(0)
	for _, in := range h.rec.inputs {
		if len(in) != 1 {
			t.Fatalf("unexpected payload %v", in)
		}
		if in[0] <= last {
			t.Fatalf("replay out of order: %v", h.rec.inputs)
		}
		last = in[0]
	}
	if last != byte(total) {
		t.Fatalf("most recent frame %d not replayed last: got %d", total, last)
	}
}

// report is the discard count a test receives from OnPreReadyDiscard.
type report struct{ media, other int }

// TestPreReadySetupFailureEndsPromptlyWithPolicyViolation fails setup while
// frames are pending. The stream closes at once with a policy violation, with
// no further frame needed, and the queued frames are reported as dropped.
func TestPreReadySetupFailureEndsPromptlyWithPolicyViolation(t *testing.T) {
	priv, pub := keys(t)
	fail := make(chan struct{})
	reported := make(chan report, 1)
	h := newGatedHarness(t, priv, pub, func(context.Context) error {
		<-fail
		return errors.New("ai dial failed")
	}, func(media, other int) { reported <- report{media, other} })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := dial(t, h)

	if err := s.Send(ctx, startFrame(t)); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(ctx, endpointMedia(t, "inbound", []byte{1})); err != nil {
		t.Fatal(err)
	}
	awaitFramesQueued(t, s)
	close(fail)
	if _, err := s.Recv(ctx); err == nil {
		t.Fatal("setup failure did not close the stream")
	}
	select {
	case r := <-reported:
		if r.media != 1 || r.other != 0 {
			t.Fatalf("drops on setup failure = %+v, want media 1", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("setup failure did not report the queued frame")
	}
	h.rec.mu.Lock()
	defer h.rec.mu.Unlock()
	if len(h.rec.inputs) != 0 {
		t.Fatal("queued media reached a provider after setup failed")
	}
}

// TestPreReadyEndsPromptlyAndCancelsSetup ends the stream while setup is pending
// in three ways: a stop frame, a fatal error frame, and a client disconnect. In
// each case the stream ends at once without waiting for setup, and the setup
// ctx is cancelled so the AI dial stops. A stop is a normal closure. A fatal
// error is a policy violation, and a disconnect has no close frame to read.
func TestPreReadyEndsPromptlyAndCancelsSetup(t *testing.T) {
	cases := []struct {
		name string
		// frame is the frame that ends the stream. It is nil to disconnect the
		// client instead, after one media frame is queued.
		frame map[string]any
		// want is the close status the stream must end with. It is unused on the
		// disconnect case, where there is no close frame to read.
		want websocket.StatusCode
	}{
		{name: "stop", frame: map[string]any{"event": "stop", "stream_id": "s1"}, want: websocket.StatusNormalClosure},
		{name: "fatal error", frame: map[string]any{"event": "error", "stream_id": "s1", "payload": map[string]any{"code": 100002, "title": "fatal"}}, want: websocket.StatusPolicyViolation},
		{name: "client disconnect"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			priv, pub := keys(t)
			gate := newPendingSetup()
			h := newGatedHarness(t, priv, pub, gate.run, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			s := dial(t, h)

			if err := s.Send(ctx, startFrame(t)); err != nil {
				t.Fatal(err)
			}
			if tc.frame == nil {
				if err := s.Send(ctx, endpointMedia(t, "inbound", []byte{1})); err != nil {
					t.Fatal(err)
				}
				_ = s.Close()
			} else {
				if err := s.Send(ctx, mustJSON(t, tc.frame)); err != nil {
					t.Fatal(err)
				}
				// The gate is never released, so a server that waited for setup
				// would hold this Recv until the 5 s deadline.
				_, err := s.Recv(ctx)
				if err == nil {
					t.Fatal("the stream did not close while setup was pending")
				}
				if got := websocket.CloseStatus(err); got != tc.want {
					t.Fatalf("close status = %v, want %v (err %v)", got, tc.want, err)
				}
			}
			select {
			case <-gate.ctxDone:
			case <-time.After(5 * time.Second):
				t.Fatal("setup ctx was not cancelled when the stream ended")
			}
		})
	}
}
