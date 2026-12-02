//go:build e2e

package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"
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
	if r.frames == nil {
		r.frames = startStreamReader(r.readCtx, r.stream)
	}
	deadline := time.Now().Add(callTimeout)
	for !stop(r.seen) {
		b, timedOut, fail := nextFrame(what, r.frames, deadline)
		if fail != nil {
			t.Fatalf("media stream failed while waiting for %s: %v", what, fail)
		}
		if timedOut {
			t.Fatalf("timed out waiting for %s; media=%d bytes clear=%v frames=%d",
				what, len(r.seen.media), r.seen.clear, r.seen.frames)
		}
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
		case "clear":
			r.seen.clear = true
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
		time.Sleep(20 * time.Millisecond)
	}
	if r.protocol == "realtime_ws" {
		r.pushEvent(r.connState(index), map[string]any{"type": "input_audio_buffer.speech_started",
			"event_id": "ev_barge", "audio_start_ms": 400, "item_id": "asst_1"})
	}
	r.pacedCallerAudio(bargeLoudFrames, loudPayload())
}

// barge asserts the cut reaches the Telnyx stream as a clear. Realtime also
// requires conversation.item.truncate at the sim. The app makes the cut when
// caller speech starts during agent playout; this only observes the result.
func (r *journeyRun) barge(index int) {
	t := r.t
	t.Helper()
	r.readStreamUntil("clear frame on the Telnyx stream", func(s streamSeen) bool { return s.clear })
	if r.protocol == "realtime_ws" {
		pollUntil(t, "conversation.item.truncate at the sim", callTimeout, func() bool {
			return len(messagesOf(r.connState(index), "conversation.item.truncate")) > 0
		})
	}
}
