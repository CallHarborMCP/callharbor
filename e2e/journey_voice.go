//go:build e2e

package e2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// Deterministic agent audio: each delta is a fixed PCMU payload, so the sut
// can check the same bytes arrive on the Telnyx media stream.
const agentChunkBytes = 160 // 20 ms of 8 kHz PCMU

// agentPayload returns the i-th deterministic agent chunk. The first two bytes
// encode i, base 127, so every index up to 127*127 has a distinct payload. The
// bytes stay in 0x80..0xFE, so they never use the 0xFF silence code; loudness
// does not matter because agent audio never reaches the caller VAD. The rest is
// a repeating pattern. Chunks therefore never alias each
// other: a byte match of a whole chunk identifies its index.
func agentPayload(i int) []byte {
	if i < 0 || i >= 127*127 {
		panic(fmt.Sprintf("agentPayload index %d outside the unique range", i))
	}
	b := make([]byte, agentChunkBytes)
	for j := range b {
		b[j] = byte(0x80 + ((i*7 + j) % 127))
	}
	b[0] = byte(0x80 + i%127)
	b[1] = byte(0x80 + (i/127)%127)
	return b
}

// loudPayload is caller audio loud enough to pass the live VAD threshold.
// It is a PCMU encoding of a square-ish 1 kHz tone.
func loudPayload() []byte {
	b := make([]byte, agentChunkBytes)
	for j := range b {
		if (j/8)%2 == 0 {
			b[j] = 0x80 // high level, positive
		} else {
			b[j] = 0x00 // low level, negative
		}
	}
	return b
}

// callerTagBytes is how many leading bytes of each caller frame carry the
// sequence tag. Two bits per byte give callerTagPeriod distinct tags.
const (
	callerTagBytes  = 5
	callerTagPeriod = 1 << (2 * callerTagBytes)
)

// callerFrame returns the caller frame for sequence seq: payload with the
// sequence number, modulo callerTagPeriod, in the two lowest bits of each of
// its first callerTagBytes bytes. Those are the least significant mantissa bits
// of the mu-law codes, so the tag moves each affected sample by up to about 3k
// of linear level (one mantissa step is 1024 in the top segment). Measured over every tag value (internal/audio probe):
// the loud frames stay between about -32124 and -29052, and between 29052 and
// 32124, and the quiet frame stays between 0 and 24. The level therefore stays
// with the VAD's loud or quiet side. Each frame is unique within
// callerTagPeriod sequence numbers, so the provider side can find each frame it
// was sent.
func callerFrame(seq int, payload []byte) []byte {
	b := append([]byte(nil), payload...)
	for k := 0; k < callerTagBytes && k < len(b); k++ {
		b[k] = (b[k] &^ 0x03) | byte((seq>>(2*k))&0x03)
	}
	return b
}

// quietPayload is near-silent caller audio.
func quietPayload() []byte {
	b := make([]byte, agentChunkBytes)
	for j := range b {
		b[j] = 0xFF // mu-law digital silence
	}
	return b
}

// pushEvent sends one server event to the voice sim connection.
func (r *journeyRun) pushEvent(conn VoiceConn, ev map[string]any) {
	r.t.Helper()
	if err := r.voice.Push(context.Background(), conn.Index, ev); err != nil {
		r.t.Fatalf("push %v: %v", ev["type"], err)
	}
}

// pushCallerTranscriptItem sends the speech_started and conversation.item.added
// pair the app uses to learn a caller item, then answers the out-of-band
// transcription request with text (realtime only).
func (r *journeyRun) pushCallerTranscriptItem(conn VoiceConn, itemID, text string) {
	r.t.Helper()
	r.pushEvent(conn, map[string]any{"type": "input_audio_buffer.speech_started",
		"event_id": "ev_s_" + itemID, "audio_start_ms": 1200, "item_id": itemID})
	r.pushEvent(conn, map[string]any{"type": "conversation.item.added",
		"event_id": "ev_add_" + itemID, "item": map[string]any{
			"id": itemID, "type": "message", "status": "completed", "role": "user",
			"content": []map[string]any{{"type": "input_audio"}}}})
	r.answerOutOfBand(conn, itemID, text)
}

// answerOutOfBand waits for the app's out-of-band transcription request for
// itemID, checks its shape, and answers it with text. The request must never
// carry billed transcription.
func (r *journeyRun) answerOutOfBand(conn VoiceConn, itemID, text string) {
	r.t.Helper()
	var req map[string]any
	pollUntil(r.t, "out-of-band transcription request", callTimeout, func() bool {
		conns, err := r.voice.Connections(context.Background())
		if err != nil {
			return false
		}
		for _, c := range conns {
			if c.Index != conn.Index {
				continue
			}
			for _, raw := range c.Messages {
				var m map[string]any
				if json.Unmarshal(raw, &m) != nil || m["type"] != "response.create" {
					continue
				}
				if resp, _ := m["response"].(map[string]any); resp != nil && resp["conversation"] == "none" {
					req = m
					return true
				}
			}
		}
		return false
	})
	resp, _ := req["response"].(map[string]any)
	if _, billed := req["transcription"]; billed {
		r.t.Fatalf("out-of-band request enables billed transcription: %v", req)
	}
	meta, _ := resp["metadata"].(map[string]any)
	if meta["callharbor_purpose"] != "caller_transcript" {
		r.t.Fatalf("out-of-band purpose = %v, want caller_transcript", meta["callharbor_purpose"])
	}
	const respID = "resp_oob_1"
	r.pushEvent(conn, map[string]any{"type": "response.created", "event_id": "ev_oc",
		"response": map[string]any{"id": respID, "status": "in_progress", "metadata": meta, "output": []any{}}})
	r.pushEvent(conn, map[string]any{"type": "response.output_text.done", "event_id": "ev_odn",
		"response_id": respID, "item_id": "oob_item", "output_index": 0, "content_index": 0, "text": text})
	r.pushEvent(conn, map[string]any{"type": "response.done", "event_id": "ev_rd",
		"response": map[string]any{"id": respID, "status": "completed", "metadata": meta, "output": []any{}}})
}

// agentTurnDone completes the agent's turn the way the provider does: the
// output transcript done event, then response.done carrying the final message
// for the agent item. Realtime only. Live closes its turn through its own
// output events, so this is a no-op there.
func (r *journeyRun) agentTurnDone(conn VoiceConn, text string) {
	r.t.Helper()
	if r.protocol != "realtime_ws" {
		return
	}
	r.pushEvent(conn, map[string]any{"type": "response.output_audio_transcript.done",
		"event_id": "ev_at_done2", "response_id": "resp_a", "item_id": "asst_1",
		"output_index": 0, "content_index": 0, "transcript": text})
	r.pushEvent(conn, map[string]any{"type": "response.done", "event_id": "ev_rd_a",
		"response": map[string]any{"id": "resp_a", "status": "completed", "output": []any{
			map[string]any{"id": "asst_1", "type": "message", "status": "completed", "role": "assistant",
				"content": []any{map[string]any{"type": "output_audio", "transcript": text}}},
		}}})
}

// reportOutcome pushes the report_task_outcome function call (realtime), then
// the completed response.done of its response. The report is stored only once
// its own response completes. It returns after the assessment is stored, so
// the caller may close media and hang up without racing the response.done.
func (r *journeyRun) reportOutcome(user *Session, conn VoiceConn, args string) {
	r.t.Helper()
	before := assessmentsStored(r.t, user, r.callID)
	r.pushEvent(conn, map[string]any{"type": "response.function_call_arguments.done",
		"event_id": "ev_fc", "response_id": "resp_r", "item_id": "fc_1", "output_index": 0,
		"call_id": "call_1", "name": "report_task_outcome", "arguments": args})
	r.pushEvent(conn, map[string]any{"type": "response.done", "event_id": "ev_rd_r",
		"response": map[string]any{"id": "resp_r", "status": "completed", "output": []any{}}})
	waitAssessmentStored(r.t, user, r.callID, before+1)
}

// waitAssessmentStored polls the owner's call timeline until it holds n
// assessment.reported events, or fails at callTimeout. The recorder stores the
// report only when its completed response.done is read, so this is the sync
// point that proves the response.done was processed.
func waitAssessmentStored(t *testing.T, user *Session, callID string, n int) {
	t.Helper()
	deadline := time.Now().Add(callTimeout)
	for {
		got := assessmentsStored(t, user, callID)
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("call %s stored %d assessment.reported events after %s, want %d", callID, got, callTimeout, n)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// assessmentsStored counts the call's assessment.reported events across every
// page of GET /api/v1/calls/{id}/events. The endpoint returns at most 100 events
// per page, so the walk follows next_cursor until it is empty, bounded at 50
// pages like the other e2e walkers.
func assessmentsStored(t *testing.T, user *Session, callID string) int {
	t.Helper()
	var page struct {
		Events []struct {
			Kind string `json:"kind"`
		} `json:"events"`
		NextCursor string `json:"next_cursor"`
	}
	n, cursor := 0, ""
	for i := 0; i < 50; i++ { // a bounded page walk
		target := "/api/v1/calls/" + callID + "/events"
		if cursor != "" {
			target += "?cursor=" + cursor
		}
		code, body := user.Call(http.MethodGet, target, nil)
		expectStatus(t, "list call events", code, http.StatusOK, body)
		page.Events, page.NextCursor = nil, ""
		mustJSON(t, body, &page)
		for _, e := range page.Events {
			if e.Kind == "assessment.reported" {
				n++
			}
		}
		if page.NextCursor == "" {
			return n
		}
		cursor = page.NextCursor
	}
	t.Fatal("call events did not end within 50 pages")
	return 0
}

// liveCallerTranscript pushes the Live caller transcript delta (live only).
func (r *journeyRun) liveCallerTranscript(conn VoiceConn, text string) {
	r.t.Helper()
	r.pushEvent(conn, map[string]any{"type": "session.input_transcript.delta",
		"event_id": "ev_i_live", "delta": text, "start_ms": 1200, "end_ms": 1900})
}

// liveAgentTranscript pushes the Live agent transcript delta.
func (r *journeyRun) liveAgentTranscript(conn VoiceConn, text string) {
	r.t.Helper()
	r.pushEvent(conn, map[string]any{"type": "session.output_transcript.delta",
		"event_id": "ev_ot_live", "delta": text, "start_ms": 0, "end_ms": 900})
}

// agentAudioDelta pushes one agent audio delta in the protocol's shape.
func (r *journeyRun) agentAudioDelta(conn VoiceConn, i int) []byte {
	r.t.Helper()
	payload := agentPayload(i)
	enc := base64.StdEncoding.EncodeToString(payload)
	if r.firstAgentPushAt.IsZero() {
		r.firstAgentPushAt = time.Now()
	}
	if r.protocol == "live_ws" {
		r.pushEvent(conn, map[string]any{"type": "session.output_audio.delta",
			"event_id": fmt.Sprintf("ev_ao_%d", i), "delta": enc, "start_ms": i * 20, "end_ms": (i + 1) * 20})
	} else {
		r.pushEvent(conn, map[string]any{"type": "response.output_audio.delta",
			"event_id": fmt.Sprintf("ev_ao_%d", i), "response_id": "resp_a",
			"item_id": "asst_1", "content_index": 0, "delta": enc})
	}
	return payload
}

// continuationFirst is the payload index of the first continuation chunk, so
// the continuation reply's bytes never equal the cut reply's (indexes 0..29).
const continuationFirst = 100

// continuationSpeaks pushes a new agent reply after the cut: n deltas that are
// distinct from the cut reply and, on realtime, carry a new output item, so the
// continuation is never mistaken for the cut item. It returns the bytes the
// Telnyx stream must carry, in order.
func (r *journeyRun) continuationSpeaks(conn VoiceConn, n int) []byte {
	r.t.Helper()
	var want []byte
	for i := continuationFirst; i < continuationFirst+n; i++ {
		payload := agentPayload(i)
		enc := base64.StdEncoding.EncodeToString(payload)
		if r.protocol == "live_ws" {
			r.pushEvent(conn, map[string]any{"type": "session.output_audio.delta",
				"event_id": fmt.Sprintf("ev_ct_%d", i), "delta": enc, "start_ms": i * 20, "end_ms": (i + 1) * 20})
		} else {
			r.pushEvent(conn, map[string]any{"type": "response.output_audio.delta",
				"event_id": fmt.Sprintf("ev_ct_%d", i), "response_id": "resp_ct",
				"item_id": "asst_2", "content_index": 0, "delta": enc})
		}
		want = append(want, payload...)
	}
	return want
}

// pacedCallerAudio sends n chunks of payload on the media stream, one per
// 20 ms, so the app's VAD sees continuous caller audio in real time. The pace
// is a fixed frame interval, not a wait for an event.
func (r *journeyRun) pacedCallerAudio(n int, payload []byte) {
	r.t.Helper()
	for i := 0; i < n; i++ {
		r.sendCallerAudio(payload)
		time.Sleep(20 * time.Millisecond)
	}
}

// agentTranscript pushes the agent's spoken text in the protocol's shape.
func (r *journeyRun) agentTranscript(conn VoiceConn, text string) {
	r.t.Helper()
	if r.protocol == "live_ws" {
		r.liveAgentTranscript(conn, text)
		return
	}
	r.pushEvent(conn, map[string]any{"type": "response.output_audio_transcript.delta",
		"event_id": "ev_at_d", "response_id": "resp_a", "item_id": "asst_1", "content_index": 0, "delta": text})
	r.pushEvent(conn, map[string]any{"type": "response.output_audio_transcript.done",
		"event_id": "ev_at_done", "response_id": "resp_a", "item_id": "asst_1", "content_index": 0, "transcript": text})
}

// agentSpeaks pushes n deterministic agent deltas starting at index first and
// returns the concatenated payload bytes the Telnyx stream must carry.
func (r *journeyRun) agentSpeaks(conn VoiceConn, first, n int) []byte {
	r.t.Helper()
	var want []byte
	for i := first; i < first+n; i++ {
		want = append(want, r.agentAudioDelta(conn, i)...)
	}
	return want
}
