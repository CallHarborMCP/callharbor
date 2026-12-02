//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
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
	objective  string   // unique per call; carried in the brief the sim records
	transcript string   // the agent's words for this call
	controlID  string   // filled by drive
	sent       []byte   // agent bytes pushed, in order; filled by drive
	received   [][]byte // outbound frames read from this call's Telnyx stream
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
	voice := NewVoiceControl(hc, voiceBase(cfg, c.protocol), cfg.VoiceKey)

	ctl, streamURL, err := dialForCtx(ctx, tel, c.callID)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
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
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			f, err := stream.Recv(ctx)
			if err != nil {
				return
			}
			c.received = append(c.received, f)
		}
	}()
	if err := stream.Send(ctx, streamStart(ctl)); err != nil {
		return fmt.Errorf("send start: %w", err)
	}
	for seq := 1; seq <= 25; seq++ {
		if err := stream.Send(ctx, streamMedia(seq, base64.StdEncoding.EncodeToString(loudPayload()))); err != nil {
			return fmt.Errorf("caller audio %d: %w", seq, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	conn, err := pollConnByObjective(ctx, voice, c.protocol, c.objective)
	if err != nil {
		return err
	}
	for i := 0; i < concurrencyChunks; i++ {
		p := taggedPayload(c.tag, i)
		c.sent = append(c.sent, p...)
		if err := pushAgentChunk(ctx, voice, conn.Index, c.protocol, c.tag, i, p); err != nil {
			return fmt.Errorf("agent chunk %d: %w", i, err)
		}
	}
	if err := pushTranscript(ctx, voice, conn.Index, c.protocol, c.tag, c.transcript); err != nil {
		return fmt.Errorf("agent transcript: %w", err)
	}
	if err := stream.Close(); err != nil {
		return fmt.Errorf("close media: %w", err)
	}
	<-readDone
	if err := signer.Webhook(ctx, hc, cfg.BaseURL, c.callID, "call.hangup", "evt-hup-"+c.callID, ctl); err != nil {
		return fmt.Errorf("call.hangup: %w", err)
	}
	return nil
}

// dialForCtx is dialFor without t: it polls the Telnyx sim for the dial whose
// client_state names callID, bounded by callTimeout.
func dialForCtx(ctx context.Context, tel *TelnyxControl, callID string) (string, string, error) {
	deadline := time.Now().Add(callTimeout)
	for {
		st, err := tel.State(ctx)
		if err == nil {
			for _, d := range st.Dials {
				raw, _ := d.Body["client_state"].(string)
				b, derr := base64.StdEncoding.DecodeString(raw)
				if derr != nil || string(b) != callID {
					continue
				}
				streamURL, _ := d.Body["stream_url"].(string)
				if d.CallControlID != "" && streamURL != "" {
					return d.CallControlID, streamURL, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return "", "", fmt.Errorf("no dial for call %s within %s", callID, callTimeout)
		}
		time.Sleep(50 * time.Millisecond)
	}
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
