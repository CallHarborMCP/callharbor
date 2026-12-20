package telnyx_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
	"github.com/CallHarborMCP/callharbor/internal/voicebridge"
)

// outFrame is one outbound message the sink wrote to the Telnyx stream.
type outFrame struct {
	event string
	mark  string
	bytes []byte // decoded media payload, for media frames
}

// outCapture records outbound messages in the order the sink writes them.
type outCapture struct {
	mu  sync.Mutex
	out []outFrame
}

func (c *outCapture) record(msg []byte) {
	var m struct {
		Event string `json:"event"`
		Media struct {
			Payload string `json:"payload"`
		} `json:"media"`
		Mark struct {
			Name string `json:"name"`
		} `json:"mark"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		return
	}
	f := outFrame{event: m.Event, mark: m.Mark.Name}
	if m.Event == "media" {
		f.bytes, _ = base64.StdEncoding.DecodeString(m.Media.Payload)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = append(c.out, f)
}

func (c *outCapture) frames() []outFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]outFrame(nil), c.out...)
}

// newCapturedSink builds a production BridgeSink (PCMU 8 kHz, the production
// leg) whose outbound messages go to c and whose clock is clock.
func newCapturedSink(t *testing.T, c *outCapture, clock *lateClock) *telnyx.BridgeSink {
	t.Helper()
	return newCapturedSinkFor(t, c, clock, g711)
}

// newCapturedSinkFor is newCapturedSink for any supported leg format. The
// provider uses the same format, so conversion is exact and wire bytes are
// checkable.
func newCapturedSinkFor(t *testing.T, c *outCapture, clock *lateClock, leg audio.Format) *telnyx.BridgeSink {
	t.Helper()
	b, err := voicebridge.New(leg, leg, time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s, err := telnyx.NewBridgeSink(b, func(_ context.Context, msg []byte) error {
		c.record(msg)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.SetClock(clock.Now)
	s.ToProvider = func([]byte) error { return nil }
	return s
}

// pcmuSilence is PCMU silence, the codec encoding of zero samples.
func pcmuSilence(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = 0xFF
	}
	return b
}

// patternBytes returns n payload bytes keyed by v, for any codec, so each
// chunk's bytes identify it in the outbound stream.
func patternBytes(n int, v byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = v + byte(i%7)
	}
	return b
}

// rtpFrame is one inbound media frame at an explicit RTP timestamp. PCMU is one
// byte per sample, so the payload length defines the timeline advance.
func rtpFrame(t *testing.T, ts uint32, payload []byte) []byte {
	t.Helper()
	return mustJSON(t, map[string]any{
		"event": "media", "stream_id": "s1", "sequence_number": fmt.Sprint(ts),
		"media": map[string]any{"track": "inbound", "chunk": "1",
			"timestamp": fmt.Sprint(ts), "payload": base64.StdEncoding.EncodeToString(payload)},
	})
}

// TestInboundReorderedAndDuplicateFramesReachProviderInOrder drives the signed
// production MediaEndpoint. Telnyx may deliver frames out of order and may
// repeat one. A late frame inside the reorder bound is forwarded in RTP order,
// and a duplicate never reaches the provider. Sequence numbers do not order
// media, so a sequence number that repeats or skips is not loss.
func TestInboundReorderedAndDuplicateFramesReachProviderInOrder(t *testing.T) {
	priv, pub := keys(t)
	var (
		mu     sync.Mutex
		inputs [][]byte
	)
	// installed closes on the first ToProvider call. That call is a replayed or
	// live media frame dispatched to the installed sink, so it marks setup done.
	installed := make(chan struct{})
	var installOnce sync.Once
	v, err := telnyx.NewVerifier(pub, telnyx.DefaultTolerance, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	var ep http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ep.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	streamURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/media?token=reorder"
	me, err := telnyx.NewMediaEndpoint(v, streamURL, func(_ context.Context, start telnyx.Frame, send telnyx.Send) (telnyx.MediaSink, error) {
		b, err := voicebridge.New(start.Format, g711, time.Millisecond, time.Second)
		if err != nil {
			return nil, err
		}
		s, err := telnyx.NewBridgeSink(b, send)
		if err != nil {
			return nil, err
		}
		s.ToProvider = func(p []byte) error {
			installOnce.Do(func() { close(installed) })
			mu.Lock()
			defer mu.Unlock()
			inputs = append(inputs, append([]byte(nil), p...))
			return nil
		}
		return s, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ep = me

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := telnyxfake.DialMedia(ctx, streamURL, priv, time.Now())
	if err != nil {
		t.Fatalf("signed dial rejected: %v", err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Send(ctx, startFrame(t)); err != nil {
		t.Fatal(err)
	}

	// Frame i is 160 samples at RTP timestamp 160*i. The arrival order below
	// holds frame 2 back and repeats frame 3. Sequence numbers are not used.
	frames := make([][]byte, 6)
	for i := range frames {
		frames[i] = patternBytes(160, byte(0x10*i+1))
	}
	for _, idx := range []int{0, 1, 3, 2, 3, 4, 5} {
		if err := s.Send(ctx, rtpFrame(t, uint32(160*idx), frames[idx])); err != nil {
			t.Fatal(err)
		}
	}
	// A stop sent while setup is pending drops the queued frames by design, so
	// wait until the sink is installed and the queue has been replayed.
	select {
	case <-installed:
	case <-ctx.Done():
		t.Fatal("stream sink never installed")
	}
	if err := s.Send(ctx, mustJSON(t, map[string]any{"event": "stop", "stream_id": "s1"})); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := s.Recv(ctx); err != nil {
			break
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(inputs) != len(frames) {
		t.Fatalf("provider received %d frames, want %d (the duplicate must be dropped)", len(inputs), len(frames))
	}
	for i := range frames {
		if !bytes.Equal(inputs[i], frames[i]) {
			t.Fatalf("provider frame %d is out of RTP order or altered", i)
		}
	}
}

// supportedLegs are the bidirectional leg formats the production dial accepts
// (supportedStreamFormats). Each row names the silence byte the wire uses.
var supportedLegs = []struct {
	name    string
	format  audio.Format
	silence byte // the encoding of zero samples in this codec
}{
	{"PCMU_8k", g711, 0xFF},
	{"PCMA_8k", audio.Format{Encoding: audio.PCMA, SampleRate: 8000}, 0xD5},
	{"L16_16k", audio.Format{Encoding: audio.L16, SampleRate: 16000, LittleEndian: true}, 0x00},
}

// mustDuration is the play time of one media payload of leg format f. The
// payload must be whole samples, which the test fixtures guarantee.
func mustDuration(t *testing.T, f audio.Format, payload []byte) time.Duration {
	t.Helper()
	d, err := f.Duration(len(payload))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestShortAgentDeltaIsPaddedToOneWireFrame checks that a provider delta under
// 20 ms is not dropped. For every supported leg it goes out as one full 20 ms
// frame: its own bytes followed by that codec's silence, then one mark.
func TestShortAgentDeltaIsPaddedToOneWireFrame(t *testing.T) {
	for _, leg := range supportedLegs {
		t.Run(leg.name, func(t *testing.T) {
			var c outCapture
			clock := &lateClock{now: time.Unix(1_800_000_000, 0)}
			s := newCapturedSinkFor(t, &c, clock, leg.format)
			ctx := context.Background()

			shortSamples := leg.format.Samples(5 * time.Millisecond)
			short := patternBytes(shortSamples*leg.format.BytesPerSample(), 0x20) // 5 ms
			if err := s.AgentAudio(ctx, audio.SourceRef{ItemID: "short"}, short); err != nil {
				t.Fatalf("short delta refused: %v", err)
			}
			frames := c.frames()
			var media []outFrame
			for _, f := range frames {
				if f.event == "media" {
					media = append(media, f)
				}
			}
			if len(media) != 1 {
				t.Fatalf("short delta produced %d media frames, want 1 padded frame", len(media))
			}
			padBytes := (leg.format.Samples(telnyx.MinOutboundChunk) - shortSamples) * leg.format.BytesPerSample()
			want := append(append([]byte(nil), short...), bytes.Repeat([]byte{leg.silence}, padBytes)...)
			if !bytes.Equal(media[0].bytes, want) {
				t.Fatalf("short delta payload is not its bytes padded with silence to 20 ms")
			}
			if d := mustDuration(t, leg.format, media[0].bytes); d != 20*time.Millisecond {
				t.Fatalf("padded frame plays %v, want exactly 20 ms", d)
			}
			if len(frames) == 0 || frames[len(frames)-1].event != "mark" {
				t.Fatalf("short delta has no trailing mark: %+v", frames)
			}
		})
	}
}

// TestOversizedAgentDeltaIsSplitUnder30s checks that a delta longer than the
// 30 s Telnyx limit is sent as several chunks. Each chunk is at most 30 s, and
// each has its own mark, in order. The total equals the converted audio.
func TestOversizedAgentDeltaIsSplitUnder30s(t *testing.T) {
	for _, leg := range supportedLegs {
		t.Run(leg.name, func(t *testing.T) {
			var c outCapture
			clock := &lateClock{now: time.Unix(1_800_000_000, 0)}
			s := newCapturedSinkFor(t, &c, clock, leg.format)
			ctx := context.Background()

			const seconds = 31
			big := patternBytes(leg.format.Samples(seconds*time.Second)*leg.format.BytesPerSample(), 0x00)
			if err := s.AgentAudio(ctx, audio.SourceRef{ItemID: "big"}, big); err != nil {
				t.Fatalf("oversized delta refused: %v", err)
			}
			var total int
			var media, marks int
			for _, f := range c.frames() {
				switch f.event {
				case "media":
					if d := mustDuration(t, leg.format, f.bytes); d < telnyx.MinOutboundChunk || d > telnyx.MaxOutboundChunk {
						t.Fatalf("media chunk plays %v, want within [%v, %v]", d, telnyx.MinOutboundChunk, telnyx.MaxOutboundChunk)
					}
					total += len(f.bytes)
					media++
				case "mark":
					marks++
				}
			}
			if total != len(big) {
				t.Fatalf("oversized delta sent %d bytes, want %d", total, len(big))
			}
			if media < 2 || marks != media {
				t.Fatalf("oversized delta: %d media and %d marks, want at least two and one mark per chunk", media, marks)
			}
		})
	}
}

// TestSameSourceTailCoalescesAndIdleFlushPads checks the tail lifecycle while
// the leg is busy and then idle. Two 10 ms deltas from one source coalesce into
// one 20 ms wire chunk with no padding between them. A remaining 5 ms tail is
// held. Once the clock passes the leg's playout end, an echo of the last mark
// flushes that tail padded to exactly 20 ms. The source's ledger Sent is the
// model audio, not the padded wire duration: the 20 ms of silence padding is
// excluded.
func TestSameSourceTailCoalescesAndIdleFlushPads(t *testing.T) {
	var c outCapture
	clock := &lateClock{now: time.Unix(1_800_000_000, 0)}
	s := newCapturedSink(t, &c, clock)
	ctx := context.Background()
	src := audio.SourceRef{ItemID: "reply"}

	// 200 ms of agent audio: the leg is busy well past now+MinOutboundChunk.
	busy := patternBytes(1600, 0x10)
	if err := s.AgentAudio(ctx, src, busy); err != nil {
		t.Fatal(err)
	}
	// Two 10 ms deltas of the same source: their 20 ms total is one chunk with
	// no padding. A third 5 ms delta is held as the tail.
	a := patternBytes(80, 0x70)
	b := patternBytes(80, 0x80)
	tail := patternBytes(40, 0x90)
	for _, d := range [][]byte{a, b, tail} {
		if err := s.AgentAudio(ctx, src, d); err != nil {
			t.Fatal(err)
		}
	}
	coalesced := append(append([]byte(nil), a...), b...)
	var sawCoalesced bool
	for _, f := range c.frames() {
		if f.event == "media" && bytes.Equal(f.bytes, coalesced) {
			sawCoalesced = true
		}
		if f.event == "media" && bytes.Contains(f.bytes, tail) {
			t.Fatal("tail was sent before the leg went idle")
		}
	}
	if !sawCoalesced {
		t.Fatal("same-source 10 ms deltas were not coalesced into one un-padded 20 ms chunk")
	}

	// Advance the clock past the playout end. Telnyx echoes the last mark when
	// the queue drains, and that echo flushes the tail padded.
	clock.Set(clock.Now().Add(time.Second))
	marks := []string{}
	for _, f := range c.frames() {
		if f.event == "mark" {
			marks = append(marks, f.mark)
		}
	}
	if len(marks) == 0 {
		t.Fatal("no mark was sent for the played chunks")
	}
	// Telnyx echoes every mark in FIFO order. The final echo is the one that
	// drains the queue, and it is the one that flushes the tail.
	for _, m := range marks {
		if err := s.Mark(m); err != nil {
			t.Fatal(err)
		}
	}

	var padded []byte
	for _, f := range c.frames() {
		if f.event == "media" && bytes.HasPrefix(f.bytes, tail) {
			padded = f.bytes
		}
	}
	if len(padded) != 160 {
		t.Fatalf("idle flush sent %d bytes for the tail, want exactly 160 (20 ms)", len(padded))
	}
	if !bytes.Equal(padded, append(append([]byte(nil), tail...), pcmuSilence(120)...)) {
		t.Fatal("idle-flushed tail is not its bytes padded with silence")
	}

	// The ledger's Sent for the source is the wire duration: 200 ms of busy
	// audio, then the 20 ms coalesced chunk, then the 20 ms padded tail.
	var wireBytes int
	for _, f := range c.frames() {
		if f.event == "media" {
			wireBytes += len(f.bytes)
		}
	}
	wireDur := time.Duration(wireBytes) * time.Second / 8000
	// The padded wire time is 240 ms: 200 ms busy, the 20 ms coalesced chunk,
	// and the 20 ms padded tail.
	if wireDur != 240*time.Millisecond {
		t.Fatalf("wire duration = %v, want 240ms", wireDur)
	}
	// Playout reports model audio, not padding: 200 ms + 10 + 10 + 5 = 225 ms.
	it, ok := s.Playout(src)
	if !ok {
		t.Fatal("source has no ledger entry")
	}
	const modelWant = 225 * time.Millisecond
	if it.Sent != modelWant {
		t.Fatalf("playout Sent = %v, want the model duration %v (padding is not model audio)", it.Sent, modelWant)
	}
}

// TestCutInsidePaddingReportsOnlyModelAudio mirrors the production repro: a
// 100 ms item whose final 5 ms tail is padded to 20 ms on the wire. A barge-in
// at 115 ms lands inside that padding. The padding is codec silence, not model
// audio, so the cut must not report more audio than the model produced. Played
// and Sent are capped at the real 105 ms, so no truncate can point past the
// item's audio.
func TestCutInsidePaddingReportsOnlyModelAudio(t *testing.T) {
	var c outCapture
	t0 := time.Unix(1_800_000_000, 0)
	clock := &lateClock{now: t0}
	s := newCapturedSink(t, &c, clock)
	ctx := context.Background()
	src := audio.SourceRef{ItemID: "item_pad"}

	// 100 ms of model audio starts playing at t0 and ends at t0+100 ms.
	if err := s.AgentAudio(ctx, src, patternBytes(800, 0x10)); err != nil {
		t.Fatal(err)
	}
	// At t0+85 ms the leg is within MinOutboundChunk of its playout end, so the
	// 5 ms tail is padded to 20 ms and sent. The padding plays t0+100 ms..t0+120 ms.
	clock.Set(t0.Add(85 * time.Millisecond))
	if err := s.AgentAudio(ctx, src, patternBytes(40, 0x60)); err != nil {
		t.Fatal(err)
	}
	// Barge-in at t0+115 ms, inside the padding.
	clock.Set(t0.Add(115 * time.Millisecond))
	cut, err := s.Interrupt(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const realMS = 105 // 100 ms + 5 ms of model audio
	if cut.Sent > realMS*time.Millisecond {
		t.Fatalf("cut Sent = %v, want at most the real %v (silence padding is not model audio)", cut.Sent, realMS*time.Millisecond)
	}
	if cut.Played > cut.Sent {
		t.Fatalf("cut Played %v exceeds Sent %v", cut.Played, cut.Sent)
	}
	if cut.Played > realMS*time.Millisecond {
		t.Fatalf("cut Played = %v, want at most the real %v so no truncate points past the item's audio", cut.Played, realMS*time.Millisecond)
	}
	it, ok := s.Playout(src)
	if !ok {
		t.Fatal("source has no playout entry")
	}
	if it.Sent > realMS*time.Millisecond {
		t.Fatalf("recording Playout Sent = %v, want at most the real %v", it.Sent, realMS*time.Millisecond)
	}
}

// TestPaddingInsideItemIsNotPlayedEvidence mirrors the mid-source repro. Two 5 ms
// deltas on an idle leg are each padded to a 20 ms wire chunk, and 20 ms of real
// audio of the same item follows. Only the two padded marks echo. Their 40 ms of
// wire time is 10 ms of model audio, and the real chunk never echoes, so the
// item must stay unsettled and must not be recorded as played. A cut inside the
// real chunk must report no more model audio than was heard.
func TestPaddingInsideItemIsNotPlayedEvidence(t *testing.T) {
	var c outCapture
	t0 := time.Unix(1_800_000_000, 0)
	clock := &lateClock{now: t0}
	s := newCapturedSink(t, &c, clock)
	ctx := context.Background()
	src := audio.SourceRef{ItemID: "item_mid"}

	// Two 5 ms deltas on an idle leg: each is padded to 20 ms and sent at once.
	if err := s.AgentAudio(ctx, src, patternBytes(40, 0x10)); err != nil {
		t.Fatal(err)
	}
	if err := s.AgentAudio(ctx, src, patternBytes(40, 0x20)); err != nil {
		t.Fatal(err)
	}
	// Then 20 ms of real audio of the same item, sent once the padded chunks
	// have finished so the leg is idle again.
	clock.Set(t0.Add(40 * time.Millisecond))
	if err := s.AgentAudio(ctx, src, patternBytes(160, 0x30)); err != nil {
		t.Fatal(err)
	}
	var marks []string
	for _, f := range c.frames() {
		if f.event == "mark" {
			marks = append(marks, f.mark)
		}
	}
	if len(marks) != 3 {
		t.Fatalf("sent %d marks, want 3 (two padded, one real)", len(marks))
	}
	// Echo only the two padded marks, each once its 20 ms has played.
	clock.Set(t0.Add(20 * time.Millisecond))
	if err := s.Mark(marks[0]); err != nil {
		t.Fatal(err)
	}
	clock.Set(t0.Add(40 * time.Millisecond))
	if err := s.Mark(marks[1]); err != nil {
		t.Fatal(err)
	}

	it, ok := s.Playout(src)
	if !ok {
		t.Fatal("source has no playout entry")
	}
	const modelConfirmed = 10 * time.Millisecond // 5 ms + 5 ms of the two padded chunks
	if it.Confirmed != modelConfirmed {
		t.Fatalf("confirmed = %v, want the model audio of the echoed chunks %v", it.Confirmed, modelConfirmed)
	}
	// The real 20 ms chunk never echoed, so the item must not look settled.
	if playoutSettledForTest(it) {
		t.Fatalf("item settled with the real chunk unechoed: %+v", it)
	}
	ag, err := recording.AgentEntry("hello", nil, it)
	if err != nil {
		t.Fatal(err)
	}
	if ag.Fidelity == recording.FidelityPlayed {
		t.Fatalf("unechoed real audio recorded as played: %+v", ag)
	}

	// A cut inside the real chunk, 10 ms into it (its playout begins at 40 ms).
	clock.Set(t0.Add(50 * time.Millisecond))
	cut, err := s.Interrupt(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const heardModel = 10*time.Millisecond + 10*time.Millisecond // padded chunks' model + 10 ms of real
	if cut.Played > heardModel {
		t.Fatalf("cut Played = %v, want at most the model audio heard %v", cut.Played, heardModel)
	}
	if cut.Played > cut.Sent {
		t.Fatalf("cut Played %v exceeds Sent %v", cut.Played, cut.Sent)
	}
	after, ok := s.Playout(src)
	if !ok {
		t.Fatal("source has no playout entry after the cut")
	}
	if after.Estimated > heardModel {
		t.Fatalf("estimated played = %v, want at most the model audio heard %v", after.Estimated, heardModel)
	}
}

// playoutSettledForTest mirrors the transcript recorder's settled rule:
// every sent byte is estimated, discarded or unconfirmed.
func playoutSettledForTest(p audio.ItemPlayout) bool {
	return p.Estimated+p.Discarded+p.Unconfirmed >= p.Sent
}

// TestCutRefusesHeldTailOfNewItem covers a barge-in while a new item's only audio
// is a sub-20 ms delta held in the tail. Item X is busy on the leg, so Y's 5 ms
// delta waits in the tail. The cut discards that tail. Y's later audio must then
// be refused, not sent after the clear. Y never reached the ledger, so the cut
// must mark it from the tail's source.
func TestCutRefusesHeldTailOfNewItem(t *testing.T) {
	var c outCapture
	t0 := time.Unix(1_800_000_000, 0)
	clock := &lateClock{now: t0}
	s := newCapturedSink(t, &c, clock)
	ctx := context.Background()
	x := audio.SourceRef{ItemID: "item_X"}
	y := audio.SourceRef{ItemID: "item_Y"}

	// X sends 200 ms, so the leg is busy until t0+200 ms.
	if err := s.AgentAudio(ctx, x, patternBytes(1600, 0x10)); err != nil {
		t.Fatal(err)
	}
	// Y's 5 ms delta is shorter than MinOutboundChunk, so it stays in the tail.
	if err := s.AgentAudio(ctx, y, patternBytes(40, 0x20)); err != nil {
		t.Fatal(err)
	}
	clock.Set(t0.Add(50 * time.Millisecond))
	if _, err := s.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	cut := len(c.frames())
	// Y continues after the cut. It must produce no media and no mark.
	if err := s.AgentAudio(ctx, y, patternBytes(800, 0x30)); err != nil {
		t.Fatal(err)
	}
	for _, f := range c.frames()[cut:] {
		if f.event == "media" || f.event == "mark" {
			t.Fatalf("item Y produced %s after the clear (mark %q, %d media bytes)", f.event, f.mark, len(f.bytes))
		}
	}
}

// TestInterruptDiscardsBufferedAgentTail checks barge-in with buffered agent
// audio. A short tail held for coalescing has not been sent, so an interrupt
// must send clear and no media for it: it is in no mark, ledger entry or tap,
// and it must not follow the clear.
func TestInterruptDiscardsBufferedAgentTail(t *testing.T) {
	var c outCapture
	clock := &lateClock{now: time.Unix(1_800_000_000, 0)}
	s := newCapturedSink(t, &c, clock)
	ctx := context.Background()

	// 200 ms of agent audio queues the leg well past now+MinOutboundChunk, so
	// the short delta that follows is held as a tail rather than flushed padded.
	first := patternBytes(1600, 0x40)
	if err := s.AgentAudio(ctx, audio.SourceRef{ItemID: "play"}, first); err != nil {
		t.Fatal(err)
	}
	tail := patternBytes(40, 0x60)
	if err := s.AgentAudio(ctx, audio.SourceRef{ItemID: "play"}, tail); err != nil {
		t.Fatal(err)
	}
	before := len(c.frames())
	// The tail must still be buffered: no frame before the interrupt carries
	// its bytes. Otherwise this test would not exercise the buffered case.
	for _, f := range c.frames()[:before] {
		if f.event == "media" && bytes.Contains(f.bytes, tail) {
			t.Fatal("tail was already sent before the interrupt; the buffered case is not exercised")
		}
	}

	if _, err := s.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	after := c.frames()[before:]
	if len(after) != 1 || after[0].event != "clear" {
		t.Fatalf("interrupt sent %+v after the buffered tail, want only clear", after)
	}
}
