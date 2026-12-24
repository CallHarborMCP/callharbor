//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// concurrentCall is one call driven by one goroutine. The driver never calls
// t.Fatal or t.Error: every failure is returned, and the test goroutine reports
// it after the goroutines finish. Each call's agent payload is built from its
// own tag byte, so its bytes differ from every other call's.
type concurrentCall struct {
	name       string // subtest label, e.g. "A-realtime"
	protocol   string // realtime_ws or live_ws
	tag        byte   // unique per call; salts the agent payload
	callID     string
	objective  string     // unique per call; carried in the brief the sim records
	transcript string     // the agent's words for this call
	controlID  string     // filled by drive
	sent       []byte     // agent bytes pushed, in order; filled by drive
	received   [][]byte   // outbound frames read from this call's Telnyx stream
	mu         sync.Mutex // guards received and recvAt while the reader runs

	// tagCaller and callerFrames are opt-in: only the performance test sets them.
	// Other callers leave them zero, and drive sends 25 untagged frames as before.
	tagCaller    bool // stamp each caller frame with its sequence tag
	callerFrames int  // caller frames to send; 0 means 25
	// The timing fields below are recorded for every call that drive runs, not
	// only the performance test. They are slices of time.Time, one entry per
	// caller frame, agent chunk or received outbound frame, so their size grows
	// with the call. The existing callers send 25 frames and a few dozen outbound
	// frames, so this is small there. Only the 1000-frame perf calls are large.
	startAt  time.Time   // when the media start frame was sent
	sentAt   []time.Time // send time of each caller frame, in order
	agentAt  []time.Time // push time of each agent chunk, in order
	recvAt   []time.Time // arrival time of each received frame, parallel to received
	simIndex int         // the simulator connection index drive used; set once found
}

// concurrencyChunks is the number of agent audio chunks per call.
const concurrencyChunks = 12

// taggedPayload returns the i-th agent chunk for a call. The tag makes the
// whole chunk unique to that call, so a cross-stream delivery cannot match.
func taggedPayload(tag byte, i int) []byte {
	b := make([]byte, agentChunkBytes)
	for j := range b {
		b[j] = byte(0x80 + ((int(tag)*13 + i*7 + j) % 32))
	}
	return b
}

// drive runs the media path for one call: dial, call.initiated, call.answered,
// media start, caller audio, agent audio on the sim, transcript, close media,
// signed hangup. It returns the first error.
func drive(ctx context.Context, cfg Config, signer *Signer, tel *TelnyxControl, c *concurrentCall) error {
	hc := cfg.httpClient()
	voice := NewVoiceControl(hc, voiceBase(cfg, c.protocol), cfg.VoiceControlKey)

	d, err := waitDial(ctx, tel, c.callID, callTimeout)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	ctl, streamURL := d.controlID, d.streamURL
	c.controlID = ctl
	if err := signer.Webhook(ctx, hc, cfg.BaseURL, c.callID, "call.initiated", "evt-init-"+c.callID, ctl); err != nil {
		return fmt.Errorf("call.initiated: %w", err)
	}
	if err := signer.Webhook(ctx, hc, cfg.BaseURL, c.callID, "call.answered", "evt-ans-"+c.callID, ctl); err != nil {
		return fmt.Errorf("call.answered: %w", err)
	}
	stream, err := signer.MediaStream(ctx, cfg, streamURL)
	if err != nil {
		return fmt.Errorf("media stream: %w", err)
	}
	defer func() { _ = stream.Close() }()
	readCtx, stopRead := context.WithCancel(ctx)
	defer stopRead()
	frames := startStreamReader(readCtx, stream)
	// closing is set before the driver closes its own stream. A read error
	// after that point is the expected end of the reader, not a failure.
	var closing atomic.Bool
	readErr := make(chan error, 1)
	go func() {
		for it := range frames {
			if it.err != nil {
				if closing.Load() {
					readErr <- nil
				} else {
					readErr <- it.err
				}
				return
			}
			c.mu.Lock()
			c.received = append(c.received, it.frame)
			c.recvAt = append(c.recvAt, it.at)
			c.mu.Unlock()
		}
		readErr <- nil
	}()
	c.startAt = time.Now()
	if err := stream.Send(ctx, streamStart(ctl)); err != nil {
		return fmt.Errorf("send start: %w", err)
	}
	callerN := 25
	if c.callerFrames > 0 {
		callerN = c.callerFrames
	}
	for seq := 1; seq <= callerN; seq++ {
		payload := loudPayload()
		if c.tagCaller {
			// A long perf call is loud for its first burst and quiet after, so
			// the caller's VAD does not stay in speech for the whole call.
			if seq > perfSpeechFrames {
				payload = quietPayload()
			}
			payload = callerFrame(seq, payload)
		}
		c.sentAt = append(c.sentAt, time.Now())
		if err := stream.Send(ctx, streamMedia(seq, base64.StdEncoding.EncodeToString(payload))); err != nil {
			return fmt.Errorf("caller audio %d: %w", seq, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	conn, err := pollConnByObjective(ctx, voice, c.protocol, c.objective)
	if err != nil {
		return err
	}
	c.simIndex = conn.Index
	for i := 0; i < concurrencyChunks; i++ {
		p := taggedPayload(c.tag, i)
		c.sent = append(c.sent, p...)
		c.agentAt = append(c.agentAt, time.Now())
		if err := pushAgentChunk(ctx, voice, conn.Index, c.protocol, c.tag, i, p); err != nil {
			return fmt.Errorf("agent chunk %d: %w", i, err)
		}
	}
	if err := pushTranscript(ctx, voice, conn.Index, c.protocol, c.tag, c.transcript); err != nil {
		return fmt.Errorf("agent transcript: %w", err)
	}
	// Wait until the agent bytes this call sent have all arrived on its stream
	// before closing it, so a close cannot drop frames still in flight. The
	// wait is bounded by the same poll limit as every other wait.
	if err := waitStreamHas(ctx, c, callTimeout); err != nil {
		return err
	}
	// The driver closes the stream itself, so the reader's read ends with the
	// close error. That end is expected; only a read error before this point is
	// a failure, and the reader is joined after the close.
	closing.Store(true)
	if err := stream.Close(); err != nil {
		return fmt.Errorf("close media: %w", err)
	}
	stopRead()
	if err := <-readErr; err != nil {
		return fmt.Errorf("media read before close: %w", err)
	}
	if err := signer.Webhook(ctx, hc, cfg.BaseURL, c.callID, "call.hangup", "evt-hup-"+c.callID, ctl); err != nil {
		return fmt.Errorf("call.hangup: %w", err)
	}
	return nil
}

// pollConnByObjective waits for the voice connection whose recorded brief
// carries this call's objective. Each call has its own objective, so two calls
// on the same sim cannot claim each other's connection.
func pollConnByObjective(ctx context.Context, voice *VoiceControl, protocol, objective string) (VoiceConn, error) {
	deadline := time.Now().Add(callTimeout)
	for {
		conns, err := voice.Connections(ctx)
		if err == nil {
			for _, c := range conns {
				if c.Protocol == simLabel(protocol) && bytes.Contains([]byte(instructionsOf(c)), []byte(objective)) {
					return c, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return VoiceConn{}, fmt.Errorf("no voice connection carries objective %q", objective)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// pushAgentChunk sends one tagged agent audio chunk in the protocol's shape.
func pushAgentChunk(ctx context.Context, voice *VoiceControl, index int, protocol string, tag byte, i int, payload []byte) error {
	enc := base64.StdEncoding.EncodeToString(payload)
	id := fmt.Sprintf("ev_ao_%02x_%d", tag, i)
	if protocol == "live_ws" {
		return voice.Push(ctx, index, map[string]any{"type": "session.output_audio.delta",
			"event_id": id, "delta": enc, "start_ms": i * 20, "end_ms": (i + 1) * 20})
	}
	return voice.Push(ctx, index, map[string]any{"type": "response.output_audio.delta",
		"event_id": id, "response_id": "resp_a", "item_id": "asst_1", "content_index": 0, "delta": enc})
}

// pushTranscript sends the agent's words in the protocol's shape.
func pushTranscript(ctx context.Context, voice *VoiceControl, index int, protocol string, tag byte, text string) error {
	if protocol == "live_ws" {
		return voice.Push(ctx, index, map[string]any{"type": "session.output_transcript.delta",
			"event_id": fmt.Sprintf("ev_ot_%02x", tag), "delta": text, "start_ms": 0, "end_ms": 900})
	}
	if err := voice.Push(ctx, index, map[string]any{"type": "response.output_audio_transcript.delta",
		"event_id": fmt.Sprintf("ev_at_%02x", tag), "response_id": "resp_a", "item_id": "asst_1", "content_index": 0, "delta": text}); err != nil {
		return err
	}
	return voice.Push(ctx, index, map[string]any{"type": "response.output_audio_transcript.done",
		"event_id": fmt.Sprintf("ev_atd_%02x", tag), "response_id": "resp_a", "item_id": "asst_1",
		"output_index": 0, "content_index": 0, "transcript": text})
}

// streamAudioFor decodes the outbound media bytes a Telnyx stream received.
// It reads only what the stream saw, so it is the ground truth for cross-talk.
func streamAudioFor(frames [][]byte) []byte {
	var out bytes.Buffer
	for _, f := range frames {
		var m struct {
			Event string `json:"event"`
			Media struct {
				Payload string `json:"payload"`
			} `json:"media"`
		}
		if json.Unmarshal(f, &m) != nil || m.Event != "media" {
			continue
		}
		if b, err := base64.StdEncoding.DecodeString(m.Media.Payload); err == nil {
			out.Write(b)
		}
	}
	return out.Bytes()
}

// waitStreamHas polls until every agent byte the call pushed has arrived on its
// own Telnyx stream, or the bound passes. It reads received under the lock.
func waitStreamHas(ctx context.Context, c *concurrentCall, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		c.mu.Lock()
		got := streamAudioFor(c.received)
		c.mu.Unlock()
		if bytes.Contains(got, c.sent) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("agent bytes did not reach own stream within %s (got %d of %d)", timeout, len(got), len(c.sent))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// perfSpeechFrames is the loud caller prefix of a perf call. The rest is quiet.
const perfSpeechFrames = 25
