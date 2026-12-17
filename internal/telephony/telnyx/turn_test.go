package telnyx_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/voicebridge"
)

// Caller-turn tests for the sink. They use the real BridgeSink and a real
// voicebridge.Bridge, with caller frames that drive the local detector through
// Media. The clock is injected, so every decision is deterministic.

// turnTone returns one 20 ms loud 440 Hz frame, well above the detector's
// threshold. turnSilence is G.711 silence.
func turnTone() []byte {
	c := make([]byte, 160)
	for i := range c {
		c[i] = audio.LinearToUlaw(int16(8000 * math.Sin(2*math.Pi*440*float64(i)/8000)))
	}
	return c
}

func turnSilence() []byte { return bytes.Repeat([]byte{0xFF}, 160) }

type turnHarness struct {
	t     *testing.T
	sink  *telnyx.BridgeSink
	now   time.Time
	sent  []string // event names sent to Telnyx, in order
	media [][]byte // media payloads sent to Telnyx, in order
	edges []telnyx.SpeechEvent
	seq   int
}

func newTurnHarness(t *testing.T) *turnHarness {
	t.Helper()
	h := &turnHarness{t: t, now: time.Unix(1_800_000_000, 0)}
	vb, err := voicebridge.New(g711, g711, time.Millisecond, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s, err := telnyx.NewBridgeSink(vb, func(_ context.Context, msg []byte) error {
		var m struct {
			Event string `json:"event"`
			Media struct {
				Payload string `json:"payload"`
			} `json:"media"`
		}
		if err := json.Unmarshal(msg, &m); err != nil {
			return err
		}
		h.sent = append(h.sent, m.Event)
		if m.Event == "media" {
			b, err := base64.StdEncoding.DecodeString(m.Media.Payload)
			if err != nil {
				return err
			}
			h.media = append(h.media, b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.SetClock(func() time.Time { return h.now })
	s.OnCallerSpeech = func(ev telnyx.SpeechEvent) { h.edges = append(h.edges, ev) }
	s.ToProvider = func([]byte) error { return nil }
	h.sink = s
	return h
}

// frame delivers one 20 ms caller frame through Media.
func (h *turnHarness) frame(payload []byte) {
	h.t.Helper()
	h.seq++
	b, _ := json.Marshal(map[string]any{
		"event": "media", "sequence_number": fmt.Sprint(h.seq), "stream_id": "s1",
		"media": map[string]any{"track": "inbound", "chunk": fmt.Sprint(h.seq), "timestamp": fmt.Sprint(h.seq * 160), "payload": base64.StdEncoding.EncodeToString(payload)},
	})
	f, err := telnyx.ParseFrame(b)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.sink.Media(f); err != nil {
		h.t.Fatal(err)
	}
	h.now = h.now.Add(20 * time.Millisecond)
}

// speak sends a caller onset (enough tone frames for a Start edge).
func (h *turnHarness) speak() {
	for i := 0; i < 5; i++ {
		h.frame(turnTone())
	}
}

// hang sends enough silence for an End edge.
func (h *turnHarness) hang() {
	for i := 0; i < 25; i++ {
		h.frame(turnSilence())
	}
}

// agent queues one reply with an empty item ID: 40 chunks, 800 ms of audio,
// long enough to still be playing across a caller onset.
func (h *turnHarness) agent(chunk []byte) {
	h.t.Helper()
	for i := 0; i < 40; i++ {
		if err := h.sink.AgentAudio(context.Background(), audio.SourceRef{}, chunk); err != nil {
			h.t.Fatal(err)
		}
	}
}

// anon queues one unidentified reply chunk.
func (h *turnHarness) anon(chunk []byte) {
	h.t.Helper()
	if err := h.sink.AgentAudio(context.Background(), audio.SourceRef{}, chunk); err != nil {
		h.t.Fatal(err)
	}
}

// endEdge returns the most recent End edge recorded and whether one exists.
func (h *turnHarness) endEdge() (telnyx.SpeechEvent, bool) {
	for i := len(h.edges) - 1; i >= 0; i-- {
		if !h.edges[i].Started {
			return h.edges[i], true
		}
	}
	return telnyx.SpeechEvent{}, false
}

// startEdge returns the most recent Start edge recorded.
func (h *turnHarness) startEdge() telnyx.SpeechEvent {
	h.t.Helper()
	for i := len(h.edges) - 1; i >= 0; i-- {
		if h.edges[i].Started {
			return h.edges[i]
		}
	}
	h.t.Fatal("no Start edge was delivered")
	return telnyx.SpeechEvent{}
}

func (h *turnHarness) countSent(event string) int {
	n := 0
	for _, e := range h.sent {
		if e == event {
			n++
		}
	}
	return n
}

// Regression: a Start edge delivered while the agent was audible, whose caller
// turn has since ended and whose successor reply is now queued, must not cut the
// new reply. The engine may process the stale Start late; the decision is made
// by the sink against the caller's current state, so it is refused.
func TestStaleStartAfterEndDoesNotCutNewReply(t *testing.T) {
	h := newTurnHarness(t)

	// Reply 0 is playing. The caller starts speaking over it.
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if !start.Audible {
		t.Fatal("start edge over a playing reply must be marked audible")
	}

	// The caller stops before the engine reads the Start: End, then reopen.
	h.hang()

	// A new reply is queued after the End edge.
	h.agent(turnTone())

	// The engine now processes the stale Start.
	_, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("stale start cut a reply that began after the caller stopped")
	}
	if n := h.countSent("clear"); n != 0 {
		t.Fatalf("stale start sent %d clear frames, want none", n)
	}
}

// A genuine barge-in: agent audible and the caller still in the turn. The cut
// is allowed and sends one clear.
func TestBargeInWhileCallerSpeaksCuts(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if !start.Audible {
		t.Fatal("start edge over a playing reply must be marked audible")
	}
	_, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("barge-in while the caller is still speaking was refused")
	}
	if n := h.countSent("clear"); n != 1 {
		t.Fatalf("barge-in sent %d clear frames, want 1", n)
	}
}

// An onset while the agent is silent is an ordinary turn: the Start edge is not
// marked audible, and no cut is requested.
func TestOnsetWhileAgentSilentIsNotAudible(t *testing.T) {
	h := newTurnHarness(t)
	h.speak()
	start := h.startEdge()
	if start.Audible {
		t.Fatal("start edge with nothing playing was marked audible")
	}
}

// A Start edge that is dropped before the engine reads it must not cause a cut
// later. Dropping is handled by the queue in voicecall; at the sink the same
// guarantee holds: a turn that ended is never cut by a later call.
func TestDroppedStartNeverCutsLater(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	// The Start edge is never delivered to the engine (dropped). The caller
	// stops, and a new reply plays.
	h.hang()
	h.agent(turnTone())
	_, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn)
	if err != nil {
		t.Fatal(err)
	}
	if ok || h.countSent("clear") != 0 {
		t.Fatal("a dropped start that ended later cut a new reply")
	}
}

// A second turn's Start must not be cut by the first turn's number.
func TestInterruptTurnRejectsOlderTurn(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	first := h.startEdge()
	h.hang()
	h.speak()
	if h.startEdge().Turn == first.Turn {
		t.Fatal("two caller turns share a turn number")
	}
	_, ok, err := h.sink.InterruptTurn(context.Background(), first.Turn)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("an older turn number cut the current turn")
	}
}

// Stuck line noise: the detector stays in a turn that never ends, so no End
// edge arrives. The anonymous gate must not stay closed past MaxCallerTurn, or
// the agent would be mute until max_duration. Once the bound passes, the next
// caller frame force-ends the turn and reopens the gate.
func TestStuckCallerTurnIsForceEndedAndReopensGate(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	// Close the anonymous gate with a real cut while the turn is open.
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in on the open turn was refused: ok=%v err=%v", ok, err)
	}
	before := h.countSent("media")
	h.agent(turnTone())
	if n := h.countSent("media") - before; n != 0 {
		// The reply queued after the cut must be gated while the turn is open.
		t.Fatalf("gated reply reached Telnyx: %d media frames", n)
	}

	// Loud frames keep arriving for longer than the bound with no silence.
	for h.now.Sub(start.At) < telnyx.MaxCallerTurn {
		h.frame(turnTone())
	}
	if h.countEdges(false) != 0 {
		t.Fatal("the turn ended before the bound; the test premise is wrong")
	}
	h.frame(turnTone())
	if h.countEdges(false) != 1 {
		t.Fatalf("stuck turn was not force-ended: end edges=%d", h.countEdges(false))
	}
	// The gate is open again: the next reply plays.
	before = h.countSent("media")
	h.agent(turnTone())
	if n := h.countSent("media") - before; n == 0 {
		t.Fatal("reply after the forced turn end was still gated")
	}
}

// The forced end must reset the local detector. A detector left speaking by a
// stuck turn would emit no Start edge for the caller's continuing speech, so
// barge-in and turn reopening would never see it, and silence accounting would
// count from the forced end while the caller is still talking. Loud audio that
// continues after the forced end must therefore yield a fresh Start edge with a
// new turn number. The noise is not stopped with silence, because the
// detector's own hangover would hide the defect.
func TestForcedTurnEndResetsDetectorSoContinuedSpeechStarts(t *testing.T) {
	h := newTurnHarness(t)
	h.speak()
	first := h.startEdge()
	for h.now.Sub(first.At) < telnyx.MaxCallerTurn {
		h.frame(turnTone())
	}
	// Still loud: the forced end fires on this frame.
	h.frame(turnTone())
	if h.countEdges(false) != 1 {
		t.Fatalf("stuck turn was not force-ended: end edges=%d", h.countEdges(false))
	}
	startsBefore := h.countEdges(true)
	// The caller keeps speaking after the forced end. Ample loud frames are
	// sent, enough for a fresh onset to be judged.
	for i := 0; i < 10; i++ {
		h.frame(turnTone())
	}
	if h.countEdges(true) == startsBefore {
		t.Fatal("continued speech after the forced end produced no Start edge: detector still speaking")
	}
	if got := h.startEdge(); got.Turn == first.Turn {
		t.Fatalf("continued speech reused turn %d", got.Turn)
	}
}

// countEdges counts delivered edges of one kind.
func (h *turnHarness) countEdges(started bool) int {
	n := 0
	for _, e := range h.edges {
		if e.Started == started {
			n++
		}
	}
	return n
}

// The anonymous gate reopens on a real caller speech end edge, through Media,
// and not before it: a cut with no end edge keeps empty-ID audio gated.
func TestAnonymousGateReopensOnlyOnEndEdge(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	before := h.countSent("media")
	h.agent(turnTone())
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("empty-ID audio passed the closed gate: %d frames", n)
	}
	h.hang() // real caller end edge
	before = h.countSent("media")
	h.agent(turnTone())
	if n := h.countSent("media") - before; n == 0 {
		t.Fatal("empty-ID audio still gated after the caller's end edge")
	}
}

// Protocol residual that stays: a provider reply that starts within StaleReplyGap
// of the cut, or of the cut tail, before the caller's end edge is dropped. Live
// audio has no item ID, no audio timing and no output-done event on the primary
// WebSocket, so this reply cannot be told from the cut tail. A reply that starts
// after a quiet gap of StaleReplyGap is held instead (see
// TestEarlyReplyAfterQuietGapIsHeldAndReleasedInOrder).
func TestReplyWithinStaleReplyGapOfCutIsDropped(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	// The caller is still in turn (no end edge yet). The provider's reply to the
	// cut turn arrives now, before the local end edge, and is gated out.
	before := h.countSent("media")
	h.agent(turnTone())
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("early reply reached Telnyx while the gate was closed: %d frames", n)
	}
	// The end edge arrives. Audio sent after it plays once the anonymous stream
	// has been quiet for StaleReplyGap. The hangover's silence provides that gap
	// here; a continuation that crosses the end edge is drained instead (see
	// TestStaleTailAcrossEndEdgeIsDroppedUntilQuietGap).
	h.hang()
	before = h.countSent("media")
	h.agent(turnTone())
	if n := h.countSent("media") - before; n == 0 {
		t.Fatal("reply after the end edge was still gated")
	}
}

// An early reply after a quiet gap, before the caller's end edge, is held: it
// reaches Telnyx with no media while the caller is still in turn, and at the end
// edge all of it is released in order, before any later chunk. Each held chunk
// is byte-exact.
func TestEarlyReplyAfterQuietGapIsHeldAndReleasedInOrder(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	// One stale chunk, then a quiet gap of 500 ms while the caller talks.
	h.anon(turnTone())
	for i := 0; i < 25; i++ {
		h.frame(turnTone())
	}
	// The new reply starts inside the caller's hangover, before the end edge. It
	// is sent one chunk per 20 ms frame until the end edge fires, and every
	// chunk is recorded in the order it was sent.
	var want [][]byte
	before := h.countSent("media")
	for i := 0; i < 3; i++ {
		c := ulawRamp(i)
		want = append(want, c)
		h.frame(turnSilence())
		h.anon(c)
	}
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("early reply reached Telnyx before the end edge: %d frames, want 0 (held)", n)
	}
	for i := 3; i < 40 && h.countEdges(false) == 0; i++ {
		c := ulawRamp(i)
		h.frame(turnSilence())
		// The frame that fires the end edge releases the held chunks before this
		// chunk, so the wire order is the send order.
		want = append(want, c)
		h.anon(c)
	}
	if _, ok := h.endEdge(); !ok {
		t.Fatal("the caller's end edge was never delivered")
	}
	// A chunk after the edge follows the released reply.
	late := ulawRamp(99)
	want = append(want, late)
	h.anon(late)
	if got := len(h.media); got < len(want) {
		t.Fatalf("released %d frames, want at least %d", got, len(want))
	}
	sent := h.media[len(h.media)-len(want):]
	for i := range want {
		if !bytes.Equal(sent[i], want[i]) {
			t.Fatalf("chunk %d: released out of order or altered", i)
		}
	}
}

// ulawRamp is a distinct 20 ms chunk per index, so ordering and content are both
// checked by byte comparison.
func ulawRamp(i int) []byte {
	c := make([]byte, 160)
	for j := range c {
		c[j] = audio.LinearToUlaw(int16(((i+1)*(j+1)*17)%12000 - 6000))
	}
	return c
}

// Held early-reply audio is discarded when the caller resumes speech, or when it
// would overflow MaxHeldAgentBytes. Each case is checked on its own terms:
//   - resume: the held chunk is never released, even after the caller's end edge;
//   - overflow: the held reply is discarded, so after the bound the drain is
//     re-armed and the chunks after it are dropped until StaleDrainMax, then
//     released by the bound. No held chunk reaches Telnyx at the end edge.
func TestHeldReplyDiscardCases(t *testing.T) {
	t.Run("caller resumes speech", func(t *testing.T) {
		h := newTurnHarness(t)
		h.agent(turnTone())
		h.speak()
		start := h.startEdge()
		if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
			t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
		}
		h.anon(turnTone())
		for i := 0; i < 25; i++ {
			h.frame(turnTone())
		}
		h.frame(turnSilence())
		h.anon(turnTone()) // held
		// The caller resumes speaking: a speech-level frame with the gate closed.
		before := h.countSent("media")
		for i := 0; i < 5; i++ {
			h.frame(turnTone())
		}
		h.hang()
		if _, ok := h.endEdge(); !ok {
			t.Fatal("the caller's end edge was never delivered after the resume")
		}
		if n := h.countSent("media") - before; n != 0 {
			t.Fatalf("held reply released after the caller resumed: %d media frames, want 0", n)
		}
	})
	t.Run("overflow", func(t *testing.T) {
		h := newTurnHarness(t)
		h.agent(turnTone())
		h.speak()
		start := h.startEdge()
		if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
			t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
		}
		h.anon(turnTone())
		for i := 0; i < 25; i++ {
			h.frame(turnTone())
		}
		// The held reply is two large provider chunks sent in the caller's
		// hangover, before the end edge. The first fits under the bound; the second
		// takes the held total past MaxHeldAgentBytes, so the whole held reply is
		// discarded and the drain is re-armed.
		first := make([]byte, telnyx.MaxHeldAgentBytes*3/4)
		second := make([]byte, telnyx.MaxHeldAgentBytes/2)
		for i := range first {
			first[i] = 0x2A
		}
		for i := range second {
			second[i] = 0x2B
		}
		before := h.countSent("media")
		h.frame(turnSilence())
		h.anon(first)
		if n := h.countSent("media") - before; n != 0 {
			t.Fatalf("first held chunk reached Telnyx before the edge: %d frames", n)
		}
		h.anon(second)
		h.hang()
		if _, ok := h.endEdge(); !ok {
			t.Fatal("the caller's end edge was never delivered")
		}
		// Nothing released at the edge: the overflowed reply was discarded.
		if n := h.countSent("media") - before; n != 0 {
			t.Fatalf("overflowed reply released at the end edge: %d media frames, want 0", n)
		}
		// The hangover after the overflow is longer than StaleReplyGap, so the
		// quiet-gap rule has already ended the drain by the edge. The post-edge
		// chunk is therefore a genuine reply and is sent. Nothing held is released.
		h.anon(turnTone())
		if n := h.countSent("media") - before; n != 1 {
			t.Fatalf("chunk after the overflowed reply sent %d frames, want 1 (the quiet gap ended the drain)", n)
		}
	})
	t.Run("overflow then continuous tail stays dropped", func(t *testing.T) {
		// Same overflow, but the reply keeps streaming with gaps shorter than
		// StaleReplyGap, so the drain is still set when the edge reopens the gate.
		h := newTurnHarness(t)
		h.agent(turnTone())
		h.speak()
		start := h.startEdge()
		if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
			t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
		}
		h.anon(turnTone())
		for i := 0; i < 25; i++ {
			h.frame(turnTone())
		}
		big := make([]byte, telnyx.MaxHeldAgentBytes/2+1)
		h.frame(turnSilence())
		h.anon(big)
		h.anon(big) // overflow: the held reply is discarded and the drain re-armed
		before := h.countSent("media")
		// Short gaps keep the drain set until the edge reopens the gate.
		for i := 0; i < 40 && h.countEdges(false) == 0; i++ {
			h.frame(turnSilence())
			h.anon(turnTone())
		}
		if _, ok := h.endEdge(); !ok {
			t.Fatal("the caller's end edge was never delivered")
		}
		h.anon(turnTone())
		if n := h.countSent("media") - before; n != 0 {
			t.Fatalf("tail after the overflow and edge sent %d frames, want 0 (drain still armed)", n)
		}
	})
}

// A cut clears held audio. An early reply is held in the caller's turn, then the
// turn is cut again with Interrupt before the end edge. The held chunks belong to
// the reply that the cut answered, so they must never be sent, even after the
// edge that follows.
func TestCutDiscardsHeldAudio(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	h.anon(turnTone())
	for i := 0; i < 25; i++ {
		h.frame(turnTone())
	}
	h.frame(turnSilence())
	h.anon(turnTone())
	before := h.countSent("media")
	// The second cut is an unconditional Interrupt, which is what the engine
	// uses for a cut that is not tied to a turn.
	if _, err := h.sink.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.hang()
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("held audio released after a cut: %d media frames, want 0", n)
	}
}

// Stale cut-reply tail: the provider's anonymous reply keeps arriving across
// the caller's end edge, with gaps shorter than StaleReplyGap. Every chunk in
// that continuous stream is dropped, and the first chunk after a quiet gap of
// StaleReplyGap plays.
func TestStaleTailAcrossEndEdgeIsDroppedUntilQuietGap(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	// The caller stops, and the stale tail keeps arriving at the 20 ms frame
	// cadence while the end edge is delivered.
	before := h.countSent("media")
	for i := 0; i < 25; i++ {
		h.frame(turnSilence())
		h.anon(turnTone())
	}
	if _, ok := h.endEdge(); !ok {
		t.Fatal("the caller's end edge was never delivered")
	}
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("stale tail reached Telnyx across the end edge: %d frames", n)
	}
	// A quiet gap of StaleReplyGap, then the next reply plays.
	h.now = h.now.Add(telnyx.StaleReplyGap)
	h.anon(turnTone())
	if n := h.countSent("media") - before; n != 1 {
		t.Fatalf("reply after the quiet gap sent %d frames, want 1", n)
	}
}

// A cut reply that never goes quiet cannot mute the agent: the anonymous stream
// runs every 20 ms across the caller's end edge, so no gap ever reaches
// StaleReplyGap. Its chunks are dropped until StaleDrainMax after the reopen,
// and the chunk at the bound is released.
func TestContinuousAnonStreamReleasedAtDrainBound(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	// Run the caller's silence with the stale stream continuous through it.
	before := h.countSent("media")
	for i := 0; i < 25; i++ {
		h.frame(turnSilence())
		h.anon(turnTone())
	}
	end, ok := h.endEdge()
	if !ok {
		t.Fatal("the caller's end edge was never delivered")
	}
	// The stream never went quiet, so every chunk before the bound is dropped.
	for h.now.Sub(end.At)+20*time.Millisecond < telnyx.StaleDrainMax {
		h.anon(turnTone())
		h.now = h.now.Add(20 * time.Millisecond)
	}
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("continuous tail reached Telnyx inside the drain bound: %d frames", n)
	}
	// At the bound, measured from the end edge that reopened the gate, the
	// drain ends and the chunk plays even though the stream never paused.
	h.now = end.At.Add(telnyx.StaleDrainMax)
	h.anon(turnTone())
	if n := h.countSent("media") - before; n != 1 {
		t.Fatalf("chunk at the drain bound sent %d frames, want 1", n)
	}
}

// Identified items do not reset the anonymous drain's quiet gap. The cut reply's
// last anonymous chunk is dropped, then the caller's silence runs for 500 ms with
// identified chunks arriving every 20 ms. The anonymous stream is quiet for that
// whole span, so the first anonymous chunk after it is past StaleReplyGap and
// plays. If identified audio updated anonLast, each identified chunk would look
// like anonymous traffic and the drain would keep dropping the next chunk.
func TestIdentifiedItemsDoNotResetDrainGap(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	// The cut reply's last anonymous chunk: dropped, and it starts the quiet gap.
	before := h.countSent("media")
	h.anon(turnTone())
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("stale anonymous chunk passed the closed gate: %d frames", n)
	}
	// The caller's silence, with identified audio arriving throughout. The turn
	// ends on its hangover, and the identified chunks keep playing.
	before = h.countSent("media")
	for i := 0; i < 25; i++ {
		h.frame(turnSilence())
		if err := h.sink.AgentAudio(context.Background(), audio.SourceRef{ItemID: "fresh", ContentIndex: 0}, turnTone()); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := h.endEdge(); !ok {
		t.Fatal("the caller's end edge was never delivered")
	}
	if n := h.countSent("media") - before; n != 25 {
		t.Fatalf("identified chunks sent %d frames during the silence, want 25", n)
	}
	// 500 ms after the last anonymous chunk, a quiet gap past StaleReplyGap. The
	// next anonymous chunk plays.
	before = h.countSent("media")
	h.anon(turnTone())
	if n := h.countSent("media") - before; n != 1 {
		t.Fatalf("anonymous chunk after a quiet gap with identified traffic sent %d frames, want 1: identified audio must not reset the drain", n)
	}
}

// Short caller turns must not extend the stale drain. After a cut, the anonymous
// stream runs every 20 ms while the caller makes repeated short utterances, each
// ending in a real end edge. The drain is measured from the first reopen only,
// so the first anonymous chunk released must arrive no later than StaleDrainMax
// after it.
func TestShortCallerTurnsDoNotExtendStaleDrain(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	// The stream is continuous from the cut on, one chunk per 20 ms frame, so no
	// quiet gap ever ends the drain. Only the bound can release it.
	var first time.Time
	var releasedAt time.Time
	for i := 0; i < 600 && releasedAt.IsZero(); i++ { // up to 12 s of stream
		// Each 30-frame cycle is a 100 ms utterance and a 500 ms silence, so a
		// real end edge arrives every cycle.
		frame := turnSilence()
		if i%30 < 5 {
			frame = turnTone()
		}
		h.frame(frame)
		if first.IsZero() {
			if end, ok := h.endEdge(); ok {
				first = end.At
			}
		}
		before := h.countSent("media")
		h.anon(turnTone())
		if !first.IsZero() && h.countSent("media") > before {
			releasedAt = h.now
		}
	}
	if releasedAt.IsZero() {
		t.Fatal("the cut reply's stream was never released: short caller turns extended the drain")
	}
	if got := releasedAt.Sub(first); got > telnyx.StaleDrainMax {
		t.Fatalf("released %v after the first reopen, want no later than StaleDrainMax %v", got, telnyx.StaleDrainMax)
	}
}

// TestStaleTailAfterQuietGapPlaysPinned pins a residual limitation of the stale
// drain, not a desired behaviour. Live audio carries no item ID, so a cut reply
// that goes quiet for at least StaleReplyGap, for example because the provider is
// silent during the caller's turn, and then resumes after the end edge is
// indistinguishable from a new reply. It plays. A future item-ID-free fix would
// have to flip this test consciously. See docs/protocol/FEASIBILITY.md, Release
// blockers item 3 and the Limitations entry "Live stale audio". The same holds
// when the new reply starts before the end edge: TestQuietGapWhileGateClosedEndsDrainForNewReply.
func TestStaleTailAfterQuietGapPlaysPinned(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	// The last stale chunk is dropped, then the provider goes silent for the
	// caller's whole turn.
	before := h.countSent("media")
	h.anon(turnTone())
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("stale chunk before the quiet gap passed the closed gate: %d frames", n)
	}
	h.hang()
	if _, ok := h.endEdge(); !ok {
		t.Fatal("the caller's end edge was never delivered")
	}
	// The cut reply resumes after the end edge. Pinned: it plays.
	before = h.countSent("media")
	h.anon(turnTone())
	if n := h.countSent("media") - before; n != 1 {
		t.Fatalf("resumed cut-reply audio after a quiet gap sent %d frames, want 1 (pinned residual limitation)", n)
	}
}

// A cut reply that pauses for StaleReplyGap while the caller talks, and whose new
// reply starts before the end edge and streams across it, plays in full. The
// quiet gap ends the drain even while the gate is still closed, so the early
// chunks are held, not clipped, and are released at the end edge in order. The
// chunks after the reopen play directly. Pinned as the same residual as
// TestStaleTailAfterQuietGapPlaysPinned.
func TestQuietGapWhileGateClosedEndsDrainForNewReply(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	// One stale chunk, then the cut reply stops.
	h.anon(turnTone())
	// The caller talks for 500 ms with no provider audio: a quiet gap well past
	// StaleReplyGap, with the gate closed.
	for i := 0; i < 25; i++ {
		h.frame(turnTone())
	}
	// The new reply starts in the caller's hangover and streams across the end
	// edge. Chunks before the edge are held, and the edge releases them.
	before := h.countSent("media")
	held := 0
	for i := 0; i < 25 && h.countEdges(false) == 0; i++ {
		h.frame(turnSilence())
		h.anon(turnTone())
		held++
	}
	if _, ok := h.endEdge(); !ok {
		t.Fatal("the caller's end edge was never delivered")
	}
	// Every chunk of the new reply reaches Telnyx: the held ones on the edge,
	// then the five after it. None is dropped.
	for i := 0; i < 5; i++ {
		h.anon(turnTone())
	}
	if n := h.countSent("media") - before; n != held+5 {
		t.Fatalf("new reply sent %d frames, want %d (held %d released plus 5 after the edge): the drain held or clipped a genuine reply", n, held+5, held)
	}
}

// The anonymous stream's last chunk before the cut is more than StaleReplyGap
// old. The cut must start the quiet-gap clock itself. Otherwise the first
// stale chunk would look like it followed a quiet gap, clear the drain while the
// gate is still closed, and the continuous tail would play after the reopen.
func TestStaleAnonLastBeforeCutDoesNotClearDrain(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.now = h.now.Add(time.Second)
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	// The stale tail is continuous through the caller's turn and across the end edge.
	before := h.countSent("media")
	for i := 0; i < 25; i++ {
		h.frame(turnSilence())
		h.anon(turnTone())
	}
	if _, ok := h.endEdge(); !ok {
		t.Fatal("the caller's end edge was never delivered")
	}
	h.anon(turnTone())
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("continuous stale tail played after the end edge: %d frames, want 0", n)
	}
}

// Without a cut there is no drain: a continuous anonymous stream is never gated,
// including across a caller end edge.
func TestContinuousAnonStreamWithoutCutIsNeverGated(t *testing.T) {
	h := newTurnHarness(t)
	h.speak()
	h.hang()
	before := h.countSent("media")
	for i := 0; i < 50; i++ {
		h.anon(turnTone())
		h.now = h.now.Add(20 * time.Millisecond)
	}
	if n := h.countSent("media") - before; n != 50 {
		t.Fatalf("uncut continuous audio sent %d frames, want all 50", n)
	}
}

// A forced end after a cut starts the stale drain the same way a speech end edge
// does. The cut reply's anonymous stream keeps arriving through the stuck turn and
// past the forced end, so it is dropped until StaleDrainMax after the forced end.
func TestForcedTurnEndStartsStaleDrain(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in on the open turn was refused: ok=%v err=%v", ok, err)
	}
	// The turn is stuck open. The stale stream continues through it, one chunk per
	// 20 ms frame, so no gap reaches StaleReplyGap.
	for h.now.Sub(start.At) < telnyx.MaxCallerTurn {
		h.frame(turnTone())
		h.anon(turnTone())
	}
	h.frame(turnTone())
	h.anon(turnTone())
	end, ok := h.endEdge()
	if !ok {
		t.Fatal("the stuck turn was not force-ended")
	}
	before := h.countSent("media")
	for h.now.Sub(end.At)+20*time.Millisecond < telnyx.StaleDrainMax {
		h.frame(turnTone())
		h.anon(turnTone())
	}
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("continuous stale stream reached Telnyx after the forced end: %d frames", n)
	}
	// At the bound, measured from the forced end, the drain releases the chunk.
	h.now = end.At.Add(telnyx.StaleDrainMax)
	h.anon(turnTone())
	if n := h.countSent("media") - before; n != 1 {
		t.Fatalf("chunk at the drain bound after the forced end sent %d frames, want 1", n)
	}
}

// Held audio is discarded by a speech-level caller frame even when that frame
// is the one that force-ends a turn past MaxCallerTurn. Otherwise the forced end
// would reopen the gate and release a reply the caller had not finished with.
func TestForcedEndWithSpeechDiscardsHeldAudio(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	h.anon(turnTone())
	// The turn stays open at speech level, one stale-stream chunk per frame, so
	// the cut reply's tail is dropped rather than held.
	for h.now.Sub(start.At) < telnyx.MaxCallerTurn-100*time.Millisecond {
		h.frame(turnTone())
	}
	// Hold an early reply inside the still-closed gate. Only the gate state
	// matters here, so no drain is in progress: a quiet gap has passed.
	h.now = h.now.Add(telnyx.StaleReplyGap)
	h.anon(turnTone())
	before := h.countSent("media")
	// The forcing frame is speech-level and crosses MaxCallerTurn in one step.
	for h.now.Sub(start.At) < telnyx.MaxCallerTurn {
		h.frame(turnTone())
	}
	h.frame(turnTone())
	if _, ok := h.endEdge(); !ok {
		t.Fatal("the stuck turn was not force-ended")
	}
	if n := h.countSent("media") - before; n != 0 {
		t.Fatalf("held reply released by a speech-level forced end: %d media frames, want 0", n)
	}
}

// A forced end on a non-speech frame releases held audio: the caller has gone
// quiet, so the held reply is the answer the gate was waiting for.
func TestForcedEndWithSilenceReleasesHeldAudio(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	h.anon(turnTone())
	for h.now.Sub(start.At) < telnyx.MaxCallerTurn-100*time.Millisecond {
		h.frame(turnTone())
	}
	h.now = h.now.Add(telnyx.StaleReplyGap)
	h.anon(turnTone()) // held: the gate is closed and the drain has ended
	before := h.countSent("media")
	for h.now.Sub(start.At) < telnyx.MaxCallerTurn {
		h.frame(turnSilence())
	}
	h.frame(turnSilence())
	if _, ok := h.endEdge(); !ok {
		t.Fatal("the stuck turn was not force-ended")
	}
	if n := h.countSent("media") - before; n != 1 {
		t.Fatalf("held reply after a silent forced end sent %d media frames, want 1", n)
	}
}

// heldDue queues every later anonymous chunk behind a pending release. The test
// calls AgentAudio from OnCallerSpeech, which Media runs after heldDue is set and
// before releaseHeld. Without the queueing, the late chunk would be sent first
// and the held reply would follow it on the wire.
func TestPendingReleaseQueuesLaterChunkBehindHeld(t *testing.T) {
	h := newTurnHarness(t)
	h.agent(turnTone())
	h.speak()
	start := h.startEdge()
	if _, ok, err := h.sink.InterruptTurn(context.Background(), start.Turn); err != nil || !ok {
		t.Fatalf("barge-in refused: ok=%v err=%v", ok, err)
	}
	h.anon(turnTone())
	for i := 0; i < 25; i++ {
		h.frame(turnTone())
	}
	h.frame(turnSilence())
	h.now = h.now.Add(telnyx.StaleReplyGap)
	early := ulawRamp(0)
	late := ulawRamp(1)
	h.anon(early) // held: the gate is closed
	h.frame(turnSilence())
	h.anon(ulawRamp(2)) // gate still closed: held as well
	// The end edge fires inside the next Media call. The callback sends one more
	// chunk after heldDue is set and before releaseHeld runs.
	fired := false
	h.sink.OnCallerSpeech = func(ev telnyx.SpeechEvent) {
		h.edges = append(h.edges, ev)
		if !ev.Started && !fired {
			fired = true
			if err := h.sink.AgentAudio(context.Background(), audio.SourceRef{}, late); err != nil {
				h.t.Error(err)
			}
		}
	}
	before := len(h.media)
	for i := 0; i < 40 && !fired; i++ {
		h.frame(turnSilence())
	}
	if !fired {
		t.Fatal("the end edge never fired")
	}
	got := h.media[before:]
	want := [][]byte{early, ulawRamp(2), late}
	if len(got) != len(want) {
		t.Fatalf("released %d chunks, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("wire chunk %d is out of order: the later chunk overtook held audio", i)
		}
	}
}
