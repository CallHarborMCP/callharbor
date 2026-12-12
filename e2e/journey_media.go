//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
)

// streamSeen accumulates what the app sent to Telnyx on the media stream.
type streamSeen struct {
	media  []byte // concatenated media payloads in arrival order
	clear  bool   // a clear frame arrived
	frames int
}

// readStreamUntil consumes outbound frames from the run's reader until stop
// reports true, or the overall deadline passes. The accumulated state persists
// across calls on the same journeyRun, so a later step sees earlier frames. A
// broken stream fails the test with its real error.
func (r *journeyRun) readStreamUntil(what string, stop func(streamSeen) bool) {
	t := r.t
	t.Helper()
	deadline := time.Now().Add(callTimeout)
	for !stop(r.seen) {
		it, timedOut, fail := r.nextStreamItem(what, deadline)
		if fail != nil {
			t.Fatalf("media stream failed while waiting for %s: %v", what, fail)
		}
		if timedOut {
			t.Fatalf("timed out waiting for %s; media=%d bytes clear=%v frames=%d",
				what, len(r.seen.media), r.seen.clear, r.seen.frames)
		}
		b := it.frame
		r.seen.frames++
		var f struct {
			Event string `json:"event"`
			Media struct {
				Payload string `json:"payload"`
			} `json:"media"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatalf("decode outbound frame %q: %v", truncate(string(b)), err)
		}
		switch f.Event {
		case "media":
			raw, err := base64.StdEncoding.DecodeString(f.Media.Payload)
			if err != nil {
				t.Fatalf("outbound media payload is not base64: %v", err)
			}
			r.seen.media = append(r.seen.media, raw...)
			if r.firstMediaAt.IsZero() && !r.firstAgentPushAt.IsZero() && it.at.After(r.firstAgentPushAt) {
				r.firstMediaAt = it.at
			}
		case "clear":
			r.seen.clear = true
		}
	}
}

// feedPlayout gives one outbound frame to the independent Telnyx playout
// emulator at its arrival stamp. Telnyx plays media as it arrives, so the
// emulator advances to the arrival first and then queues the frame. Telnyx
// echoes a mark when the media before it finishes, and drops queued media and
// echoes queued marks on clear. The echoes go back on the stream as inbound
// mark frames, so the app's played-frame accounting runs on the production
// path.
//
// Every frame must reach here exactly once, at the moment it is taken from the
// reader, and in arrival order. nextStreamItem is the only caller.
func (r *journeyRun) feedPlayout(it streamItem) {
	t := r.t
	t.Helper()
	if isClearFrame(it.frame) {
		r.clearAt = it.at
	}
	if r.playout == nil || it.at.IsZero() {
		return
	}
	if it.at.After(r.playoutAt) {
		r.playout.Advance(it.at.Sub(r.playoutAt))
		r.playoutAt = it.at
	}
	if err := r.playout.Receive(it.frame); err != nil {
		t.Fatalf("telnyx playout emulator rejected outbound frame: %v", err)
	}
	r.echoMarks()
}

// nextStreamItem returns the next outbound item in arrival order, from the
// backlog first, then from the reader. It feeds the emulator and, for a clear,
// records the clear's arrival stamp. Every consumer goes through here, so each
// frame is fed exactly once.
func (r *journeyRun) nextStreamItem(what string, deadline time.Time) (streamItem, bool, error) {
	if len(r.backlog) > 0 {
		// Already fed when it was drained, so it is only handed out here.
		it := r.backlog[0]
		r.backlog = r.backlog[1:]
		if it.err != nil {
			if isDeadlineErr(it.err) {
				return streamItem{}, true, nil
			}
			return streamItem{}, false, it.err
		}
		return it, false, nil
	}
	it, timedOut, fail := nextItem(what, r.frames, deadline)
	if timedOut || fail != nil {
		return it, timedOut, fail
	}
	r.feedPlayout(it)
	return it, false, nil
}

// isClearFrame reports whether a raw outbound frame is a Telnyx clear.
func isClearFrame(b []byte) bool {
	var f struct {
		Event string `json:"event"`
	}
	return json.Unmarshal(b, &f) == nil && f.Event == "clear"
}

// advancePlayout moves the emulator forward by the wall time since it was last
// advanced, so queued media plays at real-time rate while the caller waits.
// Frames that have already arrived are drained first, in arrival order, and
// fed at their own stamps. Without that, the clock would pass them and they
// would queue at a later time than they were sent. Marks reached in that time
// are echoed to the app.
func (r *journeyRun) advancePlayout() {
	t := r.t
	t.Helper()
	if r.playout == nil {
		return
	}
	// Drain without blocking. Each drained item is fed in arrival order, so the
	// emulator sees it at its own stamp. The backlog keeps it for the next read.
	for drained := false; !drained; {
		select {
		case it, ok := <-r.frames:
			if !ok {
				drained = true
				break
			}
			if it.err != nil {
				// An error is not a frame. Keep it for the next read to report.
				r.backlog = append(r.backlog, it)
				drained = true
				break
			}
			r.feedPlayout(it)
			r.backlog = append(r.backlog, it)
		default:
			drained = true
		}
	}
	now := time.Now()
	if d := now.Sub(r.playoutAt); d > 0 {
		r.playout.Advance(d)
	}
	r.playoutAt = now
	r.echoMarks()
}

// echoMarks sends every pending emulator echo to the app as an inbound mark.
func (r *journeyRun) echoMarks() {
	t := r.t
	t.Helper()
	for _, e := range r.playout.TakeEchoes() {
		r.echoSeq++
		ctx, cancel := context.WithTimeout(context.Background(), echoSendTimeout)
		err := r.stream.Send(ctx, telnyxfake.MarkFrame("s1", 1000+r.echoSeq, e.Name))
		cancel()
		if err != nil {
			t.Fatalf("echo mark %q to the app: %v", e.Name, err)
		}
	}
}

// callerAppendFrames returns the caller frames the app appended to the
// provider, one per append event, in arrival order across both append event
// types. It fails the test if the simulator truncated its capture, because a
// missing append would look like a dropped frame.
func callerAppendFrames(t *testing.T, c VoiceConn) [][]byte {
	t.Helper()
	if c.MessagesTruncated {
		t.Fatalf("voice sim truncated its captured messages; the caller duplex check needs every append")
	}
	var out [][]byte
	for _, raw := range c.Messages {
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		typ, _ := m["type"].(string)
		if typ == "input_audio_buffer.append" || typ == "session.input_audio.append" {
			out = append(out, decodeAppend(m))
		}
	}
	return out
}

// decodeAppend returns the base64 audio of one append event, or nil.
func decodeAppend(m map[string]any) []byte {
	s, _ := m["audio"].(string)
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}

// assertCallerDuplex checks caller-direction audio, in order. Every caller
// frame the sut sent carries a sequence tag (callerFrame), so no two sent
// frames are alike within callerTagPeriod. The test walks the sent frames in
// send order and looks for each one among the appends, searching forward from
// the last match. At least 90% of the sent frames must be found. A frame that
// arrives out of order is counted as missing, so reordering also lowers the
// count. The 90% bound allows for frames the bridge drops.
//
// Matching is exact. The app decodes caller PCMU to linear and encodes it back
// to the provider's PCMU, and that round trip is the identity for every tagged
// frame the sut sends (checked against internal/audio). The only code the round
// trip does not preserve is 0x7F, and no frame the sut sends contains it.
func assertCallerDuplex(t *testing.T, sent [][]byte, appended [][]byte) {
	t.Helper()
	if len(sent) == 0 || len(appended) == 0 {
		t.Fatalf("caller duplex: sent=%d frames, appended=%d frames", len(sent), len(appended))
	}
	if len(sent) > callerTagPeriod {
		t.Fatalf("caller duplex: %d frames sent, more than the %d-frame tag period; tags would repeat", len(sent), callerTagPeriod)
	}
	matched, last := 0, -1
	for _, f := range sent {
		for j := last + 1; j < len(appended); j++ {
			if bytes.Equal(f, appended[j]) {
				matched++
				last = j
				break
			}
		}
	}
	if matched*10 < len(sent)*9 {
		t.Fatalf("caller duplex: %d of %d sent frames reached the provider in order; want at least 90%%", matched, len(sent))
	}
}

// awaitAgentBytes waits until the Telnyx stream has carried want, byte for
// byte, somewhere in the media the app sent. Byte identity is the property.
func (r *journeyRun) awaitAgentBytes(want []byte) {
	t := r.t
	t.Helper()
	r.readStreamUntil("agent audio on the Telnyx stream", func(s streamSeen) bool {
		return bytes.Contains(s.media, want)
	})
}

// awaitCallerAudioAtSim waits until the voice sim has counted caller audio on
// connection index, as proof the app forwarded caller PCMU to the provider.
func (r *journeyRun) awaitCallerAudioAtSim(index int) VoiceConn {
	t := r.t
	t.Helper()
	var c VoiceConn
	pollUntil(t, "caller audio at the voice sim", callTimeout, func() bool {
		c = r.connState(index)
		return c.AudioBytes > 0
	})
	return c
}

// Caller track timing, mirrored from recRunMedia. The VAD needs VADOnset of
// speech to start and VADHangover of silence to end, so the caller's loud
// speech is followed by a quiet gap longer than the hangover, which lets the
// local detector emit SpeechEnd. A later loud burst is then a new onset.
const (
	callerGapFrames = 40 // 800 ms of quiet frames, longer than VADHangover
	playoutWaitMS   = 300
	bargeLoudFrames = 10
)

// callerGap sends the caller's quiet gap in real time. It runs longer than
// VADHangover, so the local detector emits SpeechEnd before the agent speaks.
func (r *journeyRun) callerGap() {
	r.t.Helper()
	r.pacedCallerAudio(callerGapFrames, quietPayload())
}

// bargeAfterPlayout lets the queued agent audio play for playoutWaitMS, with
// quiet caller frames meanwhile so the RTP clock moves with wall time. Then it
// barges: realtime sends the provider's speech_started for the agent item, and
// live's local onset fires on the loud frames that follow.
func (r *journeyRun) bargeAfterPlayout(index int) {
	r.t.Helper()
	deadline := time.Now().Add(playoutWaitMS * time.Millisecond)
	for time.Now().Before(deadline) {
		r.sendCallerAudio(quietPayload())
		// The Telnyx emulator plays on wall time, so echoes of the agent audio
		// already queued are sent while the caller waits, before the cut.
		r.advancePlayout()
		time.Sleep(20 * time.Millisecond)
	}
	// The onset is stamped before the first event or frame of the barge leaves
	// the harness. Realtime's cut is driven by the provider's speech_started, so
	// the app can clear before any caller frame is sent; the stamp must precede it.
	r.bargeOnsetAt = time.Now()
	r.bargeOnset = "caller_frame"
	if r.protocol == "realtime_ws" {
		r.bargeOnset = "provider_speech_started"
		r.pushEvent(r.connState(index), map[string]any{"type": "input_audio_buffer.speech_started",
			"event_id": "ev_barge", "audio_start_ms": 400, "item_id": "asst_1"})
	}
	r.pacedCallerAudio(bargeLoudFrames, loudPayload())
}

// lateCutFirst and lateCutChunks are the payload indexes of the cut item's late
// deltas, sent after clear. They sit between the cut tail (10..29) and the
// continuation (from continuationFirst), so no payload is shared.
const (
	lateCutFirst  = 30
	lateCutChunks = 3
)

// cutSettle is the bounded window after clear in which any leaked cut audio
// would arrive. It is only a window to observe absence; the assertion is on
// byte identity with the cut chunks, not on timing.
const cutSettle = 500 * time.Millisecond

// echoSendTimeout bounds one mark echo write to the app. A stuck write fails
// the test instead of hanging it.
const echoSendTimeout = 5 * time.Second

// assertNoCutAudioAfterClear reads the stream for cutSettle after clear and
// fails if any agent chunk from the cut reply appears. The cut chunks are the
// queued tail of the reply, the part after the audio the caller heard.
func (r *journeyRun) assertNoCutAudioAfterClear() {
	t := r.t
	t.Helper()
	cutStart := len(r.seen.media)
	deadline := time.Now().Add(cutSettle)
	for time.Now().Before(deadline) {
		it, timedOut, fail := r.nextStreamItem("settle after clear", deadline)
		if fail != nil {
			t.Fatalf("media stream failed while settling after clear: %v", fail)
		}
		if timedOut {
			break
		}
		b := it.frame
		r.seen.frames++
		var f struct {
			Event string `json:"event"`
			Media struct {
				Payload string `json:"payload"`
			} `json:"media"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatalf("decode outbound frame after clear: %v", err)
		}
		if f.Event != "media" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(f.Media.Payload)
		if err != nil {
			t.Fatalf("outbound media payload is not base64: %v", err)
		}
		// Any media after clear is a leak signal: the playout emulator drops
		// queued media at clear. The count is logged as the leak check.
		r.postClearMediaFrames++
		r.seen.media = append(r.seen.media, raw...)
	}
	t.Logf("E2E_POST_CLEAR_MEDIA_FRAMES protocol=%s window_ms=%d count=%d", r.protocol, cutSettle.Milliseconds(), r.postClearMediaFrames)
	// A media frame after clear is only allowed if it is not cut reply audio.
	// The cut chunks are known bytes; any run of them after clear is a leak.
	for _, chunk := range r.cutChunks {
		if bytes.Contains(r.seen.media[cutStart:], chunk) {
			t.Fatalf("cut agent audio reached the Telnyx stream after clear")
		}
	}
}

// barge asserts the cut reaches the Telnyx stream as a clear. Realtime also
// requires conversation.item.truncate at the sim. The app makes the cut when
// caller speech starts during agent playout; this only observes the result.
func (r *journeyRun) barge(index int) {
	t := r.t
	t.Helper()
	r.readStreamUntil("clear frame on the Telnyx stream", func(s streamSeen) bool { return s.clear })
	// The agent bytes that reached the caller's leg before clear bound the
	// truncate position. Taken at the clear, before any settle reads.
	r.cutStartBytes = len(r.seen.media)
	// A real provider can still stream the cut item after the clear, before it
	// processes the truncate. These late deltas are cut audio: the product must
	// drop them, and assertNoCutAudioAfterClear checks that they never reach the
	// Telnyx stream.
	for i := lateCutFirst; i < lateCutFirst+lateCutChunks; i++ {
		r.cutChunks = append(r.cutChunks, r.agentAudioDelta(r.connState(index), i))
	}
	// Emulator played audio at the clear's arrival, captured now: the emulator
	// plays the continuation later, so a later read would include it. The clear
	// itself was already fed to the emulator by feedPlayout, which dropped the
	// queued media, so Played() is the audio that reached the caller.
	r.playedAtClearMS = float64(len(r.playout.Played())) / 8
	// Barge-in latency from the barge onset to the clear's arrival, on the
	// loopback emulator stack. The onset differs by protocol: realtime's cut is
	// driven by the provider's speech_started push, so its onset is that push;
	// live's cut is driven by the local detector, so its onset is the first loud
	// caller frame. The label says which one, so the two are not compared as the
	// same measure. Reported, with only a generous sanity bound.
	if !r.bargeOnsetAt.IsZero() {
		ms := r.clearAt.Sub(r.bargeOnsetAt).Milliseconds()
		t.Logf("E2E_BARGEIN_LATENCY protocol=%s onset=%s ms=%d", r.protocol, r.bargeOnset, ms)
		if !r.firstMediaAt.IsZero() {
			t.Logf("E2E_FIRST_AUDIO protocol=%s window=journey ms=%d", r.protocol, r.firstMediaAt.Sub(r.firstAgentPushAt).Milliseconds())
		}
		if r.bargeBoundMS > 0 && ms > r.bargeBoundMS {
			t.Fatalf("barge-in clear took %d ms, sanity bound %d ms", ms, r.bargeBoundMS)
		}
	}
	// Nothing from the cut reply may follow clear. Only media bytes already
	// seen before clear are the played prefix; anything after it is a leak.
	r.assertNoCutAudioAfterClear()
	if r.protocol == "realtime_ws" {
		var trunc map[string]any
		pollUntil(t, "conversation.item.truncate at the sim", callTimeout, func() bool {
			ts := messagesOf(r.connState(index), "conversation.item.truncate")
			if len(ts) > 0 {
				trunc = ts[0]
			}
			return len(ts) > 0
		})
		// Exactly one truncate for the cut item. A second one is a duplicate cut.
		if n := len(messagesOf(r.connState(index), "conversation.item.truncate")); n != 1 {
			t.Fatalf("got %d conversation.item.truncate for the cut, want exactly 1", n)
		}
		r.assertTruncateConsistent(trunc)
	}
	r.assertLiveNote(index)
}

// continuationChunks is how many chunks the continuation reply carries.
const continuationChunks = 10

// continuation drives the coherent-continuation check after the cut. The
// caller's speech ends with a quiet gap longer than the VAD hangover and
// StaleReplyGap, so the provider's next reply is a genuine reply, not the cut
// reply's tail. The reply is pushed after that end edge, and its bytes must
// reach the Telnyx stream byte-exact, after the cut and not inside the stale
// window. Realtime uses a fresh output item; Live reopens on the caller's end.
func (r *journeyRun) continuation(conn VoiceConn) {
	t := r.t
	t.Helper()
	// Quiet gap longer than VADHangover, in real time, then the reply. The
	// timing is checked against the clear's arrival stamp, so the reply cannot be
	// mistaken for stale cut audio.
	gapStart := time.Now()
	r.callerGap()
	gapEnd := time.Now()
	if d := gapEnd.Sub(gapStart); d <= audio.VADHangover {
		t.Fatalf("caller quiet gap %v is not longer than VADHangover %v", d, audio.VADHangover)
	}
	if d := gapEnd.Sub(r.clearAt); d <= telnyx.StaleReplyGap {
		t.Fatalf("continuation pushed %v after clear; want more than StaleReplyGap %v", d, telnyx.StaleReplyGap)
	}
	want := r.continuationSpeaks(conn, continuationChunks)
	t.Logf("E2E_CONTINUATION protocol=%s after_clear_ms=%d quiet_gap_ms=%d",
		r.protocol, gapEnd.Sub(r.clearAt).Milliseconds(), gapEnd.Sub(gapStart).Milliseconds())
	// Byte-exact and after the cut: search only media that arrived after clear.
	r.readStreamUntil("continuation audio on the Telnyx stream", func(s streamSeen) bool {
		return bytes.Contains(s.media[r.cutStartBytes:], want)
	})
	// Cut audio must not reappear anywhere after clear, through the end of the
	// continuation, not only in the cutSettle window.
	for _, chunk := range r.cutChunks {
		if bytes.Contains(r.seen.media[r.cutStartBytes:], chunk) {
			t.Fatalf("cut agent audio reached the Telnyx stream after clear, before the continuation ended")
		}
	}
}

// assertTruncateConsistent checks the realtime truncate's audio_end_ms against
// the audio the Telnyx stream carried before clear. The truncate must name the
// cut item at content index 0, and its position must be a non-negative whole
// number of milliseconds no larger than what was sent before clear. A bounded
// range derived from observed bytes is the check, not an exact timing guess.
func (r *journeyRun) assertTruncateConsistent(trunc map[string]any) {
	t := r.t
	t.Helper()
	if trunc["item_id"] != "asst_1" {
		t.Fatalf("truncate item_id = %v, want asst_1", trunc["item_id"])
	}
	ci, _ := trunc["content_index"].(float64)
	if ci != 0 {
		t.Fatalf("truncate content_index = %v, want 0", trunc["content_index"])
	}
	end, ok := trunc["audio_end_ms"].(float64)
	if !ok || end < 0 {
		t.Fatalf("truncate audio_end_ms = %v, want a non-negative number", trunc["audio_end_ms"])
	}
	// Upper bound: the audio that was sent before clear (8 bytes per ms at
	// 8 kHz PCMU). Lower bound: the emulator's played audio at clear, which the
	// caller actually heard. Both are bytes observed on the stream, not timing.
	sentMS := r.sentBeforeClearMS()
	playedMS := r.playedAtClearMS
	if end > sentMS+1 {
		t.Fatalf("truncate audio_end_ms %.0f exceeds the %.0f ms sent before clear", end, sentMS)
	}
	assertPlayedAgrees(t, "truncate audio_end_ms", end, playedMS)
	t.Logf("E2E_TRUNCATE protocol=%s audio_end_ms=%.0f played_ms=%.0f sent_before_clear_ms=%.0f", r.protocol, end, playedMS, sentMS)
}

// playedTolMS is how far the product's played estimate may differ from the
// emulator's byte count, in either direction. The emulator plays whole bytes
// at 8 kHz. The product works in per-chunk elapsed time, so its estimate for the
// chunk in flight at clear can differ by up to one 20 ms chunk at the edge.
// Two chunks (40 ms) absorbs that edge plus the chunk-boundary rounding. A
// larger gap is a real disagreement about what the caller heard.
const playedTolMS = 40

// sentBeforeClearMS is the agent audio on the Telnyx stream before clear, in ms
// at 8 kHz PCMU: 8 bytes per ms. The one place this arithmetic lives.
func (r *journeyRun) sentBeforeClearMS() float64 {
	return float64(r.cutStartBytes) / 8
}

// assertPlayedAgrees fails unless the product's played value and the emulator's
// played value at clear agree within playedTolMS, in both directions.
func assertPlayedAgrees(t *testing.T, what string, product, emulator float64) {
	t.Helper()
	if d := product - emulator; d > playedTolMS || d < -playedTolMS {
		t.Fatalf("%s %.0f ms disagrees with the emulator's %.0f ms played at clear by %.0f ms; tolerance %d ms",
			what, product, emulator, d, playedTolMS)
	}
}

// assertCutTurnPlayed checks the cut agent turn's played accounting against the
// independent emulator. The turn is the agent text pushed for the cut reply.
// Fidelity must be interrupted_text_includes_unplayed: the text is the full
// generated reply and includes words the caller never heard. Played must lie
// between the emulator's played audio at clear (less a tolerance) and the bytes
// sent before clear (plus a tolerance), and must be below the generated length.
func (r *journeyRun) assertCutTurnPlayed(turns []transcriptTurn, text string) {
	t := r.t
	t.Helper()
	var cut *transcriptTurn
	for i := range turns {
		if turns[i].Speaker == "assistant" && turns[i].Text == text {
			cut = &turns[i]
			break
		}
	}
	if cut == nil {
		t.Fatalf("no assistant turn with the cut reply text %q", text)
	}
	if cut.Fidelity != "interrupted_text_includes_unplayed" {
		t.Fatalf("cut turn fidelity = %q, want interrupted_text_includes_unplayed", cut.Fidelity)
	}
	if cut.PlayedMS == nil || cut.GeneratedMS == nil {
		t.Fatalf("cut turn lacks played_ms or generated_ms: played=%v generated=%v", cut.PlayedMS, cut.GeneratedMS)
	}
	played, generated := float64(*cut.PlayedMS), float64(*cut.GeneratedMS)
	sentMS := r.sentBeforeClearMS()
	assertPlayedAgrees(t, "cut turn played_ms", played, r.playedAtClearMS)
	if played > sentMS+playedTolMS {
		t.Fatalf("cut turn played_ms %.0f exceeds the %.0f ms sent before clear", played, sentMS)
	}
	if played >= generated {
		t.Fatalf("cut turn played_ms %.0f is not below generated_ms %.0f", played, generated)
	}
	t.Logf("E2E_PLAYED protocol=%s played_ms=%.0f emulator_at_clear_ms=%.0f sent_before_clear_ms=%.0f generated_ms=%.0f fidelity=%s",
		r.protocol, played, r.playedAtClearMS, sentMS, generated, cut.Fidelity)
}

// assertLiveNote checks Live's barge-in signalling: exactly one
// session.thinking.append after the cut, and no truncate or cancel, since Live
// has no item identity to truncate.
func (r *journeyRun) assertLiveNote(index int) {
	t := r.t
	t.Helper()
	if r.protocol != "live_ws" {
		return
	}
	pollUntil(t, "interruption note at the sim", callTimeout, func() bool {
		return len(messagesOf(r.connState(index), "session.thinking.append")) > 0
	})
	r.assertCutSignalCounts(index)
}

// assertCutSignalCounts checks the cut signalling. Live: exactly one session.thinking.append,
// and zero truncate or cancel. For realtime_ws it checks exactly one truncate of
// the cut item asst_1; a later provider speech_started may legitimately cut
// another item that is still playing. The check runs at the cut and again at
// the end of the call, so a late duplicate sent after the continuation is
// caught.
func (r *journeyRun) assertCutSignalCounts(index int) {
	t := r.t
	t.Helper()
	c := r.connState(index)
	if r.protocol != "live_ws" {
		var items []any
		n := 0
		for _, m := range messagesOf(c, "conversation.item.truncate") {
			items = append(items, m["item_id"])
			if m["item_id"] == "asst_1" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("got %d conversation.item.truncate for asst_1 (all truncated items %v), want exactly 1", n, items)
		}
		t.Logf("E2E_TRUNCATED_ITEMS protocol=%s items=%v", r.protocol, items)
		return
	}
	if n := len(messagesOf(c, "session.thinking.append")); n != 1 {
		t.Fatalf("got %d session.thinking.append, want exactly 1", n)
	}
	for _, typ := range []string{"conversation.item.truncate", "response.cancel"} {
		if n := len(messagesOf(c, typ)); n != 0 {
			t.Fatalf("live_ws sent %s; Live has no such event", typ)
		}
	}
}
