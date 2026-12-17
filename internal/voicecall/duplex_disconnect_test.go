package voicecall_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/realtime/livews"
	"github.com/CallHarborMCP/callharbor/internal/realtime/realtimews"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
)

// TestDuplexProviderDropEndsRunAsDisconnect checks that a provider connection
// drop mid-call ends the production run with realtime.ErrDisconnected and is
// never reported as a clean close. The provider sends one audio chunk, then
// closes the socket without session.closed.
func TestDuplexProviderDropEndsRunAsDisconnect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := r.Context()
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"session.created","event_id":"evt_c","session":{"id":"sess_drop","type":"realtime"}}`))
		for {
			_, raw, err := c.Read(ctx)
			if err != nil {
				return
			}
			if strings.Contains(string(raw), `"session.update"`) {
				// Echo the format the client asked for, then drop the socket.
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"session.updated","event_id":"evt_u","session":{"id":"sess_drop","type":"realtime","audio":{"input":{"format":{"type":"audio/pcmu"}},"output":{"format":{"type":"audio/pcmu"}}}}}`))
				_ = c.CloseNow()
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	endpoint := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/realtime"

	clk := newDxClock()
	s, errs, ctx, stop := dxStart(t, func(ctx context.Context) (realtime.Session, error) {
		return realtimews.Connect(ctx, realtimews.Config{Endpoint: endpoint, APIKey: "sk-test", Model: "gpt-realtime-2.1", Voice: "marin", Instructions: "Test.", Format: dxLeg})
	}, realtime.RealtimeCapabilities, clk, 0)
	select {
	case err := <-errs:
		if !errors.Is(err, realtime.ErrDisconnected) {
			t.Fatalf("run ended with %v, want realtime.ErrDisconnected", err)
		}
	case <-ctx.Done():
		t.Fatal("run did not end after provider drop")
	}
	// The run has already returned; only the leg needs closing.
	_ = s.Close()
	stop()
}

// TestDuplexLiveProviderDropEndsRunAsDisconnect is the live_ws counterpart of
// TestDuplexProviderDropEndsRunAsDisconnect: the provider drops the socket
// without session.closed, and Run must end with realtime.ErrDisconnected.
func TestDuplexLiveProviderDropEndsRunAsDisconnect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := r.Context()
		for {
			_, raw, err := c.Read(ctx)
			if err != nil {
				return
			}
			if strings.Contains(string(raw), `"session.start"`) {
				// Confirm the session, then drop the socket with no session.closed.
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"session.started","event_id":"evt_started","client_event_id":"ch_session_start","session":{"id":"live_drop","model":"gpt-live-1.1","status":"active","audio":{"format":{"type":"audio/pcmu","rate":8000}}}}`))
				_ = c.CloseNow()
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	endpoint := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/live/sessions"

	clk := newDxClock()
	s, errs, ctx, stop := dxStart(t, func(ctx context.Context) (realtime.Session, error) {
		return livews.Connect(ctx, livews.Config{Endpoint: endpoint, APIKey: "sk-test", Model: "gpt-live-1.1", Voice: "marin", Instructions: "Test.", Format: dxLeg})
	}, realtime.LiveCapabilities, clk, 0)

	select {
	case err := <-errs:
		if !errors.Is(err, realtime.ErrDisconnected) {
			t.Fatalf("run ended with %v, want realtime.ErrDisconnected", err)
		}
	case <-ctx.Done():
		t.Fatal("run did not end after the Live provider dropped")
	}
	// The run has already returned; only the leg needs closing.
	_ = s.Close()
	stop()
}

// TestDuplexProviderDropMidBargeIn drops the provider socket immediately after
// the caller's barge-in cut. The run must end as realtime.ErrDisconnected, and
// no agent media may follow the clear on the Telnyx stream. Both protocols
// drive the same production path; only the provider fake differs.
func TestDuplexProviderDropMidBargeIn(t *testing.T) {
	for _, protocol := range []string{"realtime_ws", "live_ws"} {
		t.Run(protocol, func(t *testing.T) {
			dxDropMidBargeIn(t, protocol)
		})
	}
}

func dxDropMidBargeIn(t *testing.T, protocol string) {
	// dropSock receives the provider's accepted server-side socket, so the test
	// can drop it without a close frame.
	dropSock := make(chan *websocket.Conn, 1)
	var endpoint string
	// reply is the scripted reply the provider streams before the cut: the
	// realtime agent chunks, or the Live opening turn.
	var reply [][]byte
	// lp is the Live fake, kept so the test can read how much tail it wrote.
	var lp *dxLive
	if protocol == "realtime_ws" {
		reply = dxChunks(50, 1)
		prov := &dxRealtime{
			t:         t,
			agent:     reply,
			started:   make(chan time.Time, 1),
			truncs:    make(chan dxTruncate, 4),
			oobReq:    make(chan struct{}, 1),
			oobCancel: make(chan struct{}, 1),
			closed:    make(chan struct{}, 1),
			stale:     dxChunks(3, 3),
			dropped:   dropSock,
		}
		srv := httptest.NewServer(http.HandlerFunc(prov.ServeHTTP))
		t.Cleanup(srv.Close)
		endpoint = "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/realtime"
	} else {
		reply = dxChunks(20, 1)
		lp = &dxLive{
			t:       t,
			turns:   [][][]byte{reply},
			closeEv: make(chan struct{}, 1),
			turnEnd: make(chan int, 8),
			speech:  make(chan time.Time, 4),
			stale:   dxChunks(3, 3),
			tail:    dxChunks(4, 7),
			dropped: dropSock,
		}
		srv := httptest.NewServer(http.HandlerFunc(lp.ServeHTTP))
		t.Cleanup(srv.Close)
		endpoint = "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/live/sessions"
	}
	clk := newDxClock()
	h := newDxHandle()
	var connect func(ctx context.Context) (realtime.Session, error)
	var caps realtime.Capabilities
	if protocol == "realtime_ws" {
		caps = realtime.RealtimeCapabilities
		connect = func(ctx context.Context) (realtime.Session, error) {
			return realtimews.Connect(ctx, realtimews.Config{Endpoint: endpoint, APIKey: "sk-test", Model: "gpt-realtime-2.1", Voice: "marin", Instructions: "Test.", Format: dxLeg})
		}
	} else {
		caps = realtime.LiveCapabilities
		connect = func(ctx context.Context) (realtime.Session, error) {
			return livews.Connect(ctx, livews.Config{Endpoint: endpoint, APIKey: "sk-test", Model: "gpt-live-1.1", Voice: "marin", Instructions: "Test.", Format: dxLeg})
		}
	}
	s, errs, ctx, stop := dxStartWith(t, connect, caps, clk, 0, nil, h)

	pl := telnyxfake.NewPlayout(8000, clk.Now())
	seq := 0
	rtp := 0
	// Live replies only after a caller turn ends: a loud run, then the hangover
	// of silence. Realtime replies on session setup, so it needs no turn.
	if protocol == "live_ws" {
		for i := 0; i < 3; i++ {
			seq++
			if err := s.Send(ctx, dxInbound(t, dxTone(), seq, &rtp)); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < dxHangoverFrames; i++ {
			seq++
			if err := s.Send(ctx, dxInbound(t, dxSilence(), seq, &rtp)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Reply audio flows until the cut, so there is audio to cut. Receive the
	// whole reply before the clock advances. If the clock advanced while the
	// client was still queueing the reply, the playout could end before the
	// onset. The cut would then not be audible and no clear would follow.
	dxReceiveReply(t, s, ctx, pl, reply, "reply")
	dxAdvance(clk, pl, 100*time.Millisecond)
	dxEcho(t, s, ctx, pl, &seq)

	// The caller barges in. The cut clears the Telnyx stream.
	for i := 0; i < 3; i++ {
		seq++
		if err := s.Send(ctx, dxInbound(t, dxTone(), seq, &rtp)); err != nil {
			t.Fatal(err)
		}
	}
	dxReceiveUntilClear(t, s, ctx, pl)

	// Live's cut reply keeps streaming through the caller's silence. The fake
	// writes one tail chunk per silent frame of the cut turn, so send exactly
	// len(lp.tail) silent frames, then wait for every tail chunk to be written.
	// The drop then lands after post-clear provider audio that a gate would
	// have to stop.
	if lp != nil {
		for range lp.tail {
			seq++
			if err := s.Send(ctx, dxInbound(t, dxSilence(), seq, &rtp)); err != nil {
				t.Fatal(err)
			}
		}
		for lp.tailCount() < len(lp.tail) {
			select {
			case <-ctx.Done():
				t.Fatalf("live provider wrote %d of %d tail chunks after the clear", lp.tailCount(), len(lp.tail))
			case <-time.After(time.Millisecond):
			}
		}
	}

	// The provider socket drops right after the cut, without a close frame.
	select {
	case c := <-dropSock:
		_ = c.CloseNow()
	case <-ctx.Done():
		t.Fatal("provider socket never opened")
	}

	// The run must end as a disconnect. After the clear, no agent media or mark
	// may reach the Telnyx stream: the drop must not replay the cut reply.
	// Drain the Telnyx side from the clear onward. The drain is bounded: it
	// stops at drainCtx's deadline, which is after the run has ended.
	drainCtx, cancelDrain := context.WithTimeout(ctx, 2*time.Second)
	defer cancelDrain()
	drained := make(chan int, 1)
	go func() {
		n := 0
		for {
			raw, err := s.Recv(drainCtx)
			if err != nil {
				drained <- n
				return
			}
			var m struct {
				Event string `json:"event"`
			}
			if json.Unmarshal(raw, &m) == nil && m.Event == "media" {
				n++
			}
		}
	}()

	select {
	case err := <-errs:
		if !errors.Is(err, realtime.ErrDisconnected) {
			t.Fatalf("run ended with %v, want realtime.ErrDisconnected", err)
		}
	case <-ctx.Done():
		t.Fatal("run did not end after the provider dropped mid-barge-in")
	}
	stop()
	// Closing the Telnyx side ends the drain at once instead of at its timeout.
	_ = s.Close()
	if n := <-drained; n != 0 {
		t.Fatalf("%d agent media frame(s) reached the Telnyx stream after the clear", n)
	}
}
