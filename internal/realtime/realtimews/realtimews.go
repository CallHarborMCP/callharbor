// Package realtimews implements the OpenAI-compatible Realtime GA WebSocket
// protocol: model in the connect URL, server-first session.created, then
// session.update/session.updated before audio.
package realtimews

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/outcome"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// Config configures one Realtime session.
type Config struct {
	Endpoint     string // e.g. wss://api.openai.com/v1/realtime
	APIKey       string
	Model        string
	Voice        string
	Instructions string
	Format       audio.Format
	Headers      map[string]string
	HTTPClient   *http.Client
	// HandshakeTimeout bounds the startup exchange. Zero means the shared
	// default.
	HandshakeTimeout time.Duration
	// Now is the clock for out-of-band timeouts. Nil means time.Now.
	Now func() time.Time
}

func formatJSON(f audio.Format) (map[string]any, error) {
	switch f {
	case audio.Format{Encoding: audio.L16, SampleRate: 24000, LittleEndian: true}:
		return map[string]any{"type": "audio/pcm", "rate": 24000}, nil
	case audio.Format{Encoding: audio.PCMU, SampleRate: 8000}:
		return map[string]any{"type": "audio/pcmu"}, nil
	case audio.Format{Encoding: audio.PCMA, SampleRate: 8000}:
		return map[string]any{"type": "audio/pcma"}, nil
	}
	return nil, fmt.Errorf("%w: realtime_ws does not support %v", realtime.ErrCapability, f)
}

// SessionUpdate builds the GA session.update client event. Input
// transcription is deliberately never set: upstream bills it separately via a
// transcription model, which V1 forbids as a hidden paid fallback.
func SessionUpdate(c Config) ([]byte, error) {
	fj, err := formatJSON(c.Format)
	if err != nil {
		return nil, err
	}
	in := map[string]any{
		"format":         fj,
		"turn_detection": map[string]any{"type": "server_vad", "create_response": true, "interrupt_response": true},
	}
	out := map[string]any{"format": fj}
	if c.Voice != "" {
		out["voice"] = c.Voice
	}
	return json.Marshal(map[string]any{
		"type":     "session.update",
		"event_id": "ch_session_update",
		"session": map[string]any{
			"type":              "realtime",
			"output_modalities": []string{"audio"},
			"instructions":      c.Instructions,
			"audio":             map[string]any{"input": in, "output": out},
			// The one declared tool is the self-report. tool_choice auto lets
			// the model call it, or not, as the instructions direct.
			"tools":       []any{outcome.ReportTool()},
			"tool_choice": "auto",
		},
	})
}

// Session is a connected Realtime session.
type Session struct {
	conn   *websocket.Conn
	format audio.Format
	wmu    sync.Mutex
	ready  bool
	// oob is the out-of-band caller transcription coordinator. Only Next uses
	// it.
	oob *oobState
	// SessionID is the provider session id from session.created.
	SessionID string
}

// Connect dials, validates the server-first handshake and applies the session
// configuration. It fails closed unless the session.updated echo confirms the
// realtime session type, the requested audio formats, and, where the echo
// states them, audio output, server_vad with responses created and
// interrupted, the report tool and tool_choice auto. It does not check the
// model, which the server may resolve from an alias. A handshake cannot prove
// that audio will be produced or that the model will call the report tool.
func Connect(ctx context.Context, c Config) (*Session, error) {
	if c.Model == "" {
		return nil, errors.New("realtimews: model is required")
	}
	u, err := realtime.ValidateEndpoint(c.Endpoint)
	if err != nil {
		return nil, err
	}
	if u.Query().Has("model") {
		return nil, errors.New("realtimews: endpoint must not already contain model")
	}
	q := u.Query()
	q.Set("model", c.Model)
	u.RawQuery = q.Encode()
	update, err := SessionUpdate(c)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, realtime.EffectiveHandshakeTimeout(c.HandshakeTimeout))
	defer cancel()
	h, err := realtime.ValidateHeaders(c.Headers)
	if err != nil {
		return nil, err
	}
	h.Set("Authorization", "Bearer "+c.APIKey)
	conn, resp, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPHeader: h, HTTPClient: c.HTTPClient})
	if err != nil {
		if resp != nil {
			return nil, &realtime.HandshakeError{Status: resp.StatusCode}
		}
		return nil, fmt.Errorf("realtimews: dial: %w", err)
	}
	conn.SetReadLimit(realtime.MaxServerMessage)
	now := c.Now
	if now == nil {
		now = time.Now
	}
	s := &Session{conn: conn, format: c.Format, oob: newOOBState(now)}
	first, err := s.readRaw(ctx)
	if err != nil {
		return nil, s.fail(err)
	}
	if first.Type != "session.created" {
		return nil, s.fail(fmt.Errorf("%w: first server event %q, want session.created", realtime.ErrProtocol, first.Type))
	}
	var created struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	_ = json.Unmarshal(first.raw, &created)
	s.SessionID = created.Session.ID
	if err := s.write(ctx, update); err != nil {
		return nil, s.fail(err)
	}
	for {
		m, err := s.readRaw(ctx)
		if err != nil {
			return nil, s.fail(err)
		}
		switch m.Type {
		case "session.updated":
			if err := checkUpdated(m.raw, c.Format); err != nil {
				return nil, s.fail(err)
			}
			s.ready = true
			return s, nil
		case "error":
			ev, _ := ParseServerEvent(m.raw)
			return nil, s.fail(fmt.Errorf("realtimews: session.update rejected: %s: %s: %w", ev.ErrCode, ev.ErrMessage, realtime.ErrProviderRejected))
		}
	}
}

// checkUpdated validates the session.updated echo against the GA schema and
// the negotiated settings. It requires session.type realtime and the requested
// audio formats. Every other echoed setting is checked only when present,
// because the schema defaults cover an absent field: output must include
// audio, turn detection must be server_vad that creates and interrupts
// responses, a tool list must include the report tool, and tool_choice must
// be auto. Explicit incompatible values fail closed.
func checkUpdated(raw []byte, f audio.Format) error {
	want, _ := formatJSON(f)
	var u struct {
		Session struct {
			Type             string   `json:"type"`
			OutputModalities []string `json:"output_modalities"`
			Tools            []struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"tools"`
			ToolChoice json.RawMessage `json:"tool_choice"`
			Audio      struct {
				Input struct {
					Format        map[string]any  `json:"format"`
					TurnDetection json.RawMessage `json:"turn_detection"`
				} `json:"input"`
				Output struct {
					Format map[string]any `json:"format"`
				} `json:"output"`
			} `json:"audio"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return fmt.Errorf("%w: session.updated: %v", realtime.ErrProtocol, err) //nolint:errorlint // intentional: the JSON decode error is not exposed as a matchable cause
	}
	if u.Session.Type != "realtime" {
		return fmt.Errorf("%w: session.updated type %q, want realtime", realtime.ErrProtocol, u.Session.Type)
	}
	for _, got := range []map[string]any{u.Session.Audio.Input.Format, u.Session.Audio.Output.Format} {
		if got["type"] != want["type"] {
			return fmt.Errorf("%w: server audio format %v, requested %v", realtime.ErrCapability, got, want)
		}
		// The rate is optional for pcm, so an absent rate is accepted. A
		// present rate must match the requested one.
		if r, ok := want["rate"]; ok {
			if gr, has := got["rate"]; has && fmt.Sprint(gr) != fmt.Sprint(r) {
				return fmt.Errorf("%w: server audio rate %v, requested %v", realtime.ErrCapability, gr, r)
			}
		}
	}
	if om := u.Session.OutputModalities; om != nil && !slices.Contains(om, "audio") {
		return fmt.Errorf("%w: server output_modalities %v, requested audio", realtime.ErrCapability, om)
	}
	if td := u.Session.Audio.Input.TurnDetection; string(td) == "null" {
		return fmt.Errorf("%w: server turn detection disabled, requested server_vad", realtime.ErrCapability)
	} else if len(td) > 0 {
		var vad struct {
			Type              string `json:"type"`
			CreateResponse    *bool  `json:"create_response"`
			InterruptResponse *bool  `json:"interrupt_response"`
		}
		if err := json.Unmarshal(td, &vad); err != nil {
			return fmt.Errorf("%w: session.updated turn_detection: %v", realtime.ErrProtocol, err) //nolint:errorlint // intentional: the JSON decode error is not exposed as a matchable cause
		}
		if vad.Type != "server_vad" {
			return fmt.Errorf("%w: server turn detection %q, requested server_vad", realtime.ErrCapability, vad.Type)
		}
		if (vad.CreateResponse != nil && !*vad.CreateResponse) || (vad.InterruptResponse != nil && !*vad.InterruptResponse) {
			return fmt.Errorf("%w: server_vad must create and interrupt responses", realtime.ErrCapability)
		}
	}
	if tools := u.Session.Tools; tools != nil {
		found := false
		for _, t := range tools {
			found = found || (t.Type == "function" && t.Name == outcome.ReportToolName)
		}
		if !found {
			return fmt.Errorf("%w: server tools lack %s", realtime.ErrCapability, outcome.ReportToolName)
		}
	}
	if tc := u.Session.ToolChoice; len(tc) > 0 && string(tc) != `"auto"` {
		return fmt.Errorf("%w: server tool_choice %s, requested auto", realtime.ErrCapability, tc)
	}
	return nil
}

type rawMsg struct {
	Type string
	raw  []byte
}

func (s *Session) readRaw(ctx context.Context) (rawMsg, error) {
	typ, b, err := s.conn.Read(ctx)
	if err != nil {
		return rawMsg{}, err
	}
	if typ != websocket.MessageText {
		return rawMsg{}, fmt.Errorf("%w: binary frame", realtime.ErrProtocol)
	}
	var h struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(b, &h); err != nil || h.Type == "" {
		return rawMsg{}, fmt.Errorf("%w: message without type", realtime.ErrProtocol)
	}
	// Every id the out-of-band path stores is bounded here, before any message
	// is handled, so an oversized id never reaches a map. The lenient decode
	// ignores type mismatches: those are left to the handler that owns the field.
	var ids struct {
		EventID    string `json:"event_id"`
		ItemID     string `json:"item_id"`
		ResponseID string `json:"response_id"`
		Response   struct {
			ID string `json:"id"`
		} `json:"response"`
		Item struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	_ = json.Unmarshal(b, &ids)
	if err := realtime.CheckIDs(ids.EventID, ids.ItemID, ids.ResponseID, ids.Response.ID, ids.Item.ID); err != nil {
		return rawMsg{}, err
	}
	return rawMsg{Type: h.Type, raw: b}, nil
}

func (s *Session) write(ctx context.Context, b []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.conn.Write(ctx, websocket.MessageText, b)
}

// writeTimeout bounds one protocol write made by the downlink reader.
//
// coder/websocket v1.8.15 closes the connection when a write context is
// cancelled, even mid-frame. A cancelled read context must therefore not reach
// a write: the frame would be cut and the socket torn down while the reader is
// still shutting down. The write context keeps the values of the read context
// but not its cancellation, and is bounded by writeTimeout instead. A frame
// is either written whole or the write fails at the timeout.
const writeTimeout = 5 * time.Second

func (s *Session) writeBounded(ctx context.Context, b []byte) error {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	return s.write(wctx, b)
}

func (s *Session) fail(err error) error {
	_ = s.conn.Close(websocket.StatusPolicyViolation, "protocol error")
	return err
}

// AppendAudio sends caller audio in the negotiated format.
func (s *Session) AppendAudio(ctx context.Context, b []byte) error {
	if !s.ready {
		return realtime.ErrNotReady
	}
	if _, err := s.format.Duration(len(b)); err != nil || len(b) == 0 {
		return fmt.Errorf("realtimews: invalid audio chunk of %d bytes", len(b))
	}
	msg, _ := json.Marshal(map[string]string{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(b)})
	return s.write(ctx, msg)
}

// Truncate reports how much of an assistant item was actually played.
func (s *Session) Truncate(ctx context.Context, itemID string, contentIndex int, audioEndMS int64) error {
	if !s.ready {
		return realtime.ErrNotReady
	}
	if itemID == "" || audioEndMS < 0 {
		return errors.New("realtimews: truncate requires item id and non-negative audio_end_ms")
	}
	msg, _ := json.Marshal(map[string]any{"type": "conversation.item.truncate", "item_id": itemID, "content_index": contentIndex, "audio_end_ms": audioEndMS})
	return s.write(ctx, msg)
}

// AckTaskReport returns the function output for one task report. status is
// "recorded" or "invalid", and any other value is refused. It is a conversation
// item only: it never sends response.create, so the model does not speak in
// reply and the call's conversation is unchanged. It goes through the same write
// mutex as every other client message, bounded by writeBounded so a cancelled
// read context cannot cut the frame.
func (s *Session) AckTaskReport(ctx context.Context, callID, status string) error {
	if !s.ready {
		return realtime.ErrNotReady
	}
	if callID == "" || len(callID) > realtime.MaxTaskReportCallID {
		return errors.New("realtimews: task report ack requires a bounded call id")
	}
	var output string
	switch status {
	case "recorded":
		output = `{"status":"recorded"}`
	case "invalid":
		output = `{"status":"invalid"}`
	default:
		return errors.New("realtimews: task report ack status must be recorded or invalid")
	}
	msg, _ := json.Marshal(map[string]any{
		"type": "conversation.item.create",
		"item": map[string]string{
			"type":    "function_call_output",
			"call_id": callID,
			"output":  output,
		},
	})
	return s.writeBounded(ctx, msg)
}

// Cancel cancels the in-progress response.
func (s *Session) Cancel(ctx context.Context) error {
	if !s.ready {
		return realtime.ErrNotReady
	}
	return s.write(ctx, []byte(`{"type":"response.cancel"}`))
}

// Next returns the next normalized server event.
func (s *Session) Next(ctx context.Context) (realtime.Event, error) {
	for {
		if ev, ok := s.oob.pop(); ok {
			return ev, nil
		}
		s.oob.expire()
		if ev, ok := s.oob.pop(); ok {
			return ev, nil
		}
		m, err := s.readRaw(ctx)
		if err != nil {
			return realtime.Event{}, realtime.Transport(err)
		}
		sends, consumed, err := s.oob.handleOOB(m.Type, m.raw)
		if err != nil {
			return realtime.Event{}, err
		}
		for _, b := range sends {
			if err := s.writeBounded(ctx, b); err != nil {
				return realtime.Event{}, realtime.Transport(err)
			}
		}
		if consumed {
			continue
		}
		ev, err := ParseServerEvent(m.raw)
		if err != nil {
			return ev, err
		}
		if len(s.oob.fifo) > 0 {
			s.oob.fifo = append(s.oob.fifo, ev)
			continue
		}
		return ev, nil
	}
}

// Close closes the socket. Realtime has no close handshake event.
func (s *Session) Close() error {
	return s.conn.Close(websocket.StatusNormalClosure, "")
}
