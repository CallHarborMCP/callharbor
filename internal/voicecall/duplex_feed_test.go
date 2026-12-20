package voicecall_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
)

// dxFeedPace is the real-time cadence of inbound audio: one 20 ms frame.
const dxFeedPace = 20 * time.Millisecond

// dxFeedWarm is how many frames a stop test writes before the stop, so the stop
// arrives while inbound audio is already flowing.
const dxFeedWarm = 25

// dxFeedWrite bounds one feeder write and one stall waiting for the provider to
// read, so a stalled stream or provider cannot hang stop.
const dxFeedWrite = time.Second

// dxFeedSeqBase keeps feeder sequence numbers clear of the scripted frames,
// which count up from 1.
const dxFeedSeqBase = 1_000_000

// dxFeedWindow bounds how many gated frames may be written but not yet read by
// the provider. Every such frame is somewhere in CallHarbor's inbound path (the
// Telnyx read channel, the media reorder buffer, or the caller queue), so at
// most dxFeedWindow frames can occupy the 64-frame callerQueue. The queue
// therefore never fills and no append fails with ErrStreamBackpressure.
const dxFeedWindow = 8

// dxInboundReads counts the caller-audio appends a provider fake has read. Each
// read wakes a gated feeder, so the feeder waits on the provider's progress
// rather than on the clock.
type dxInboundReads struct {
	n    atomic.Int64
	tick chan struct{}
}

func newDxInboundReads() *dxInboundReads {
	return &dxInboundReads{tick: make(chan struct{}, 1)}
}

// recordRead counts one caller-audio append the provider has read. A nil
// receiver records nothing, so a fake without a gate needs no branch.
func (r *dxInboundReads) recordRead() {
	if r == nil {
		return
	}
	r.n.Add(1)
	select {
	case r.tick <- struct{}{}:
	default:
	}
}

// dxFeeder streams inbound frames on one Telnyx stream, as Telnyx does for the
// whole call. The websocket connection documents every method except Read as
// safe for concurrent use, so the feeder runs beside the test's own sends.
//
// A gated feeder writes a frame only while fewer than dxFeedWindow of its frames
// are unread by the provider. Each frame then sits in CallHarbor's pipeline
// (the media endpoint's reorder buffer, the caller queue, or the append in
// progress) only until the provider reads it, so the caller queue holds at most
// dxFeedWindow of them. A paced feeder keeps the real-time cadence.
type dxFeeder struct {
	ctx     context.Context
	s       *telnyxfake.Stream
	payload []byte
	// reads, when non-nil, gates the feed on the provider's reads. base is the
	// provider's read count when the feed started, so only this feed's frames
	// count against the window.
	reads *dxInboundReads
	base  int64
	seq   atomic.Int64
	mu    sync.Mutex
	cond  *sync.Cond
	sent  int
	// exited is set when the feed goroutine returns.
	exited bool
	stopCh chan struct{}
	once   sync.Once
	done   chan struct{}
}

// startDxFeeder streams frames carrying payload at the real-time pace until
// stop is called, ctx ends, or a write fails (for example when the stream
// closes).
func startDxFeeder(t *testing.T, ctx context.Context, s *telnyxfake.Stream, pace time.Duration, payload []byte) *dxFeeder {
	t.Helper()
	f := newDxFeeder(ctx, s, payload, nil)
	go f.run(pace)
	return f
}

// startGatedDxFeeder streams frames carrying payload as fast as the provider
// reads them, with at most dxFeedWindow of them unread. reads is the counter
// the test gave the provider fake.
func startGatedDxFeeder(t *testing.T, ctx context.Context, s *telnyxfake.Stream, payload []byte, reads *dxInboundReads) *dxFeeder {
	t.Helper()
	f := newDxFeeder(ctx, s, payload, reads)
	go f.run(0)
	return f
}

func newDxFeeder(ctx context.Context, s *telnyxfake.Stream, payload []byte, reads *dxInboundReads) *dxFeeder {
	f := &dxFeeder{ctx: ctx, s: s, payload: payload, reads: reads, stopCh: make(chan struct{}), done: make(chan struct{})}
	if reads != nil {
		f.base = reads.n.Load()
	}
	f.seq.Store(dxFeedSeqBase)
	f.cond = sync.NewCond(&f.mu)
	return f
}

// run writes frames until the feed ends. A paced feed (pace > 0) waits one tick
// per frame. A gated feed (pace zero, reads set) waits for the window instead.
func (f *dxFeeder) run(pace time.Duration) {
	defer func() {
		f.mu.Lock()
		f.exited = true
		f.cond.Broadcast()
		f.mu.Unlock()
		close(f.done)
	}()
	var tick <-chan time.Time
	if pace > 0 {
		t := time.NewTicker(pace)
		defer t.Stop()
		tick = t.C
	}
	written := 0
	for {
		select {
		case <-f.stopCh:
			return
		case <-f.ctx.Done():
			return
		default:
		}
		if tick != nil {
			select {
			case <-f.stopCh:
				return
			case <-f.ctx.Done():
				return
			case <-tick:
			}
		}
		if f.reads != nil && !f.awaitWindow(written) {
			return
		}
		wctx, cancel := context.WithTimeout(f.ctx, dxFeedWrite)
		err := f.s.Send(wctx, dxInboundFrame(f.payload, int(f.seq.Add(1))))
		cancel()
		if err != nil {
			return
		}
		written++
		f.mu.Lock()
		f.sent++
		f.cond.Broadcast()
		f.mu.Unlock()
	}
}

// awaitWindow blocks until fewer than dxFeedWindow of the feed's written frames
// are unread by the provider. It reports false when the feed must end: stop was
// called, ctx ended, or the provider read nothing for dxFeedWrite. A stall
// therefore fails the test rather than hanging it.
func (f *dxFeeder) awaitWindow(written int) bool {
	for written-int(f.reads.n.Load()-f.base) >= dxFeedWindow {
		select {
		case <-f.reads.tick:
		case <-f.stopCh:
			return false
		case <-f.ctx.Done():
			return false
		case <-time.After(dxFeedWrite):
			return false
		}
	}
	return true
}

// awaitSent blocks until n frames have been written or the feeder has exited,
// and reports whether n frames were written. It waits on the feeder's progress,
// not on wall time.
func (f *dxFeeder) awaitSent(n int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for f.sent < n && !f.exited {
		f.cond.Wait()
	}
	return f.sent >= n
}

// stop ends the feed and waits until its goroutine has returned, so no feeder
// write can follow the call. It is idempotent.
func (f *dxFeeder) stop() {
	f.once.Do(func() { close(f.stopCh) })
	<-f.done
}

// sendStop writes the Telnyx stop frame for dx-1 with the next feeder sequence
// number.
func (f *dxFeeder) sendStop() error {
	return f.s.Send(f.ctx, dxStopFrame(int(f.seq.Add(1))))
}

// dxInboundFrame builds the same caller media frame as dxInbound. It has no
// *testing.T, so the feeder goroutine can call it. The map cannot fail to
// marshal.
func dxInboundFrame(payload []byte, seq int) []byte {
	b, _ := json.Marshal(map[string]any{
		"event": "media", "stream_id": "dx-1", "sequence_number": fmt.Sprint(seq),
		"media": map[string]any{"track": "inbound", "chunk": fmt.Sprint(seq), "timestamp": fmt.Sprint(seq * 160), "payload": base64.StdEncoding.EncodeToString(payload)},
	})
	return b
}

// dxStopWithInboundAudio sends the Telnyx stop frame while the caller is still
// speaking. The stop tests stream caller-speech tone, not silence. The feed
// runs gated by reads, so once dxFeedWarm frames are written, the stop arrives
// with up to dxFeedWindow frames still unread by the provider. Tone keeps the
// barge-in turn open through the stop, which is the scenario under test: a stop
// mid-barge-in. Silence would end that turn before the stop, reopen the
// anonymous gate, and let the pinned stale cut-reply audio reach the stream
// before the stop. The silence tests use silence because they need the caller
// to stop speaking.
func dxStopWithInboundAudio(t *testing.T, s *telnyxfake.Stream, ctx context.Context, reads *dxInboundReads) {
	t.Helper()
	feed := startGatedDxFeeder(t, ctx, s, dxTone(), reads)
	if !feed.awaitSent(dxFeedWarm) {
		feed.stop()
		t.Fatal("inbound tone feed ended before the stop")
	}
	err := feed.sendStop()
	feed.stop()
	if err != nil {
		t.Fatal(err)
	}
}
