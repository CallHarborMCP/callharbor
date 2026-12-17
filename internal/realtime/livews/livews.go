// Package livews implements the GPT-Live primary WebSocket protocol: connect
// to /v1/live/sessions without a model query, send session.start first and
// wait for session.started before any audio.
package livews

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// Config configures one GPT-Live session.
type Config struct {
	Endpoint     string // e.g. wss://api.openai.com/v1/live/sessions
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
}

func formatJSON(f audio.Format) (map[string]any, error) {
	switch {
	case f.Encoding == audio.L16 && f.LittleEndian && (f.SampleRate == 24000 || f.SampleRate == 16000):
		return map[string]any{"type": "audio/pcm", "rate": f.SampleRate}, nil
	case f == audio.Format{Encoding: audio.PCMU, SampleRate: 8000}:
		return map[string]any{"type": "audio/pcmu", "rate": 8000}, nil
	case f == audio.Format{Encoding: audio.PCMA, SampleRate: 8000}:
		return map[string]any{"type": "audio/pcma", "rate": 8000}, nil
	}
	return nil, fmt.Errorf("%w: live_ws does not support %v", realtime.ErrCapability, f)
}

// SessionStart builds the session.start client event. Client delegation is
// declared explicitly so the server never selects a paid Responses backend.
func SessionStart(c Config) ([]byte, error) {
	if c.Model == "" {
		return nil, errors.New("livews: model is required")
	}
	fj, err := formatJSON(c.Format)
	if err != nil {
		return nil, err
	}
	a := map[string]any{"format": fj}
	if c.Voice != "" {
		a["output"] = map[string]any{"voice": c.Voice}
	}
	return json.Marshal(map[string]any{
		"type":     "session.start",
		"event_id": "ch_session_start",
		"session": map[string]any{
			"model":        c.Model,
			"instructions": c.Instructions,
			"audio":        a,
			"delegation":   map[string]any{"type": "client"},
		},
	})
}

// Session is a started GPT-Live session.
type Session struct {
	conn   *websocket.Conn
	format audio.Format
	wmu    sync.Mutex
	ready  bool
	// notes numbers the interruption notes so each event_id is unique.
	notes atomic.Uint64
	// SessionID is the provider session id from session.started.
	SessionID string
}

// Connect dials and performs the client-first startup handshake. It fails
// closed unless session.started carries the session id, echoes the requested
// model and audio format exactly, has no delegation other than client (absent
// or null is the client), and has no triggers. Status, expiry and voice are
// not checked. A handshake cannot prove that audio will be produced or that
// the session will stay client-delegated after startup.
func Connect(ctx context.Context, c Config) (*Session, error) {
	u, err := realtime.ValidateEndpoint(c.Endpoint)
	if err != nil {
		return nil, err
	}
	if u.RawQuery != "" {
		return nil, errors.New("livews: endpoint must not contain query parameters")
	}
	start, err := SessionStart(c)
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
		return nil, fmt.Errorf("livews: dial: %w", err)
	}
	conn.SetReadLimit(realtime.MaxServerMessage)
	s := &Session{conn: conn, format: c.Format}
	if err := s.write(ctx, start); err != nil {
		return nil, s.fail(err)
	}
	typ, b, err := s.read(ctx)
	if err != nil {
		return nil, s.fail(err)
	}
	switch typ {
	case "session.started":
	case "error":
		ev, _ := ParseServerEvent(b)
		return nil, s.fail(fmt.Errorf("livews: session.start rejected: %s: %s: %w", ev.ErrCode, ev.ErrMessage, realtime.ErrProviderRejected))
	case "session.closed":
		return nil, s.fail(errors.New("livews: session closed before startup"))
	default:
		return nil, s.fail(fmt.Errorf("%w: first server event %q, want session.started", realtime.ErrProtocol, typ))
	}
	id, err := checkStarted(b, c)
	if err != nil {
		return nil, s.fail(err)
	}
	s.SessionID = id
	s.ready = true
	return s, nil
}

// checkStarted validates a session.started event against the negotiated
// startup and returns the provider session id. The model and audio format
// were requested explicitly, so both must be echoed exactly. Delegation is
// client-only: an absent or null delegation selects the application, and any
// other type, or any trigger, would route work to a backend we never
// requested. Status, expiry and voice are not checked, since the adapter does
// not depend on them.
func checkStarted(b []byte, c Config) (string, error) {
	var st struct {
		Session struct {
			ID      string            `json:"id"`
			Model   *string           `json:"model"`
			Audio   json.RawMessage   `json:"audio"`
			Deleg   json.RawMessage   `json:"delegation"`
			Trigger []json.RawMessage `json:"triggers"`
		} `json:"session"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return "", fmt.Errorf("%w: session.started: %v", realtime.ErrProtocol, err) //nolint:errorlint // intentional: the JSON decode error is not exposed as a matchable cause
	}
	if st.Session.ID == "" {
		return "", fmt.Errorf("%w: session.started without session.id", realtime.ErrProtocol)
	}
	if st.Session.Model == nil {
		return "", fmt.Errorf("%w: session.started without model", realtime.ErrProtocol)
	}
	if *st.Session.Model != c.Model {
		return "", fmt.Errorf("%w: server started model %q, requested %q", realtime.ErrCapability, *st.Session.Model, c.Model)
	}
	want, _ := formatJSON(c.Format)
	var audioEcho struct {
		Format map[string]any `json:"format"`
	}
	if len(st.Session.Audio) == 0 || json.Unmarshal(st.Session.Audio, &audioEcho) != nil || audioEcho.Format == nil {
		return "", fmt.Errorf("%w: session.started without audio format, requested %v", realtime.ErrCapability, want)
	}
	if audioEcho.Format["type"] != want["type"] || fmt.Sprint(audioEcho.Format["rate"]) != fmt.Sprint(want["rate"]) {
		return "", fmt.Errorf("%w: server audio format %v, requested %v", realtime.ErrCapability, audioEcho.Format, want)
	}
	if d := st.Session.Deleg; len(d) > 0 && string(d) != "null" {
		var deleg struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(d, &deleg); err != nil || deleg.Type != "client" {
			return "", fmt.Errorf("%w: server delegation %s, requested client", realtime.ErrCapability, d)
		}
	}
	if len(st.Session.Trigger) > 0 {
		return "", fmt.Errorf("%w: server started triggers, requested none", realtime.ErrCapability)
	}
	return st.Session.ID, nil
}

func (s *Session) read(ctx context.Context) (string, []byte, error) {
	typ, b, err := s.conn.Read(ctx)
	if err != nil {
		return "", nil, err
	}
	if typ != websocket.MessageText {
		return "", nil, fmt.Errorf("%w: binary frame", realtime.ErrProtocol)
	}
	var h struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(b, &h); err != nil || h.Type == "" {
		return "", nil, fmt.Errorf("%w: message without type", realtime.ErrProtocol)
	}
	return h.Type, b, nil
}

func (s *Session) write(ctx context.Context, b []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.conn.Write(ctx, websocket.MessageText, b)
}

func (s *Session) fail(err error) error {
	_ = s.conn.Close(websocket.StatusPolicyViolation, "protocol error")
	return err
}

// AppendAudio sends caller audio in the startup format.
func (s *Session) AppendAudio(ctx context.Context, b []byte) error {
	if !s.ready {
		return realtime.ErrNotReady
	}
	if _, err := s.format.Duration(len(b)); err != nil || len(b) == 0 {
		return fmt.Errorf("livews: invalid audio chunk of %d bytes", len(b))
	}
	msg, _ := json.Marshal(map[string]string{"type": "session.input_audio.append", "audio": base64.StdEncoding.EncodeToString(b)})
	return s.write(ctx, msg)
}

// DeclineDelegation answers a client delegation without any backend: the
// model is told the action is unavailable and speaks that, never a fabricated
// result. GPT-Live has no explicit decline event.
func (s *Session) DeclineDelegation(ctx context.Context, delegationID string) error {
	if !s.ready {
		return realtime.ErrNotReady
	}
	if delegationID == "" {
		return errors.New("livews: delegation id required")
	}
	msg, _ := json.Marshal(map[string]any{
		"type":          "session.commentary.append",
		"delegation_id": delegationID,
		"content":       "That action is not available on this call. Continue the conversation without it.",
	})
	return s.write(ctx, msg)
}

// interruptionNote is the silent context sent after an audible cut. It is
// application-authored and constant: it never carries caller or model text.
const interruptionNote = "The caller interrupted you while you were speaking, so playback of your current reply was stopped. " +
	"The caller did not hear the rest of that reply. Do not assume the unheard part was said or heard. " +
	"Repeat it briefly only if it is still relevant."

// NoteInterruption appends interruptionNote as silent session context
// (session.thinking.append, delegation_id null). Live has no truncate, so
// discarded reply text stays in the model's context; this note corrects what
// the model may assume. The acknowledgement is ignored. A provider rejection
// is an ordinary error event and ends the call.
func (s *Session) NoteInterruption(ctx context.Context) error {
	if !s.ready {
		return realtime.ErrNotReady
	}
	msg, _ := json.Marshal(map[string]any{
		"type":          "session.thinking.append",
		"event_id":      fmt.Sprintf("ch_interrupt_%d", s.notes.Add(1)),
		"delegation_id": nil,
		"content":       interruptionNote,
	})
	return s.write(ctx, msg)
}

// Next returns the next normalized server event.
func (s *Session) Next(ctx context.Context) (realtime.Event, error) {
	_, b, err := s.read(ctx)
	if err != nil {
		return realtime.Event{}, realtime.Transport(err)
	}
	return ParseServerEvent(b)
}

// Close tears down the socket without the protocol close. Usage is then
// unconfirmed; use CloseGracefully whenever the provider is still reachable.
func (s *Session) Close() error {
	return s.conn.Close(websocket.StatusNormalClosure, "")
}

// RequestClose sends session.close without reading. The session's single
// reader then observes session.closed, so usage is confirmed without a second
// concurrent reader on the socket.
func (s *Session) RequestClose(ctx context.Context) error {
	return s.write(ctx, []byte(`{"type":"session.close","event_id":"ch_close"}`))
}

// CloseGracefully sends session.close and waits for session.closed so final
// usage is confirmed; the caller bounds ctx. It must not run concurrently with
// another reader. The socket is closed on every return: a failed request or a
// missing acknowledgement drops it, so no failure path leaves it open.
func (s *Session) CloseGracefully(ctx context.Context) (realtime.Event, error) {
	if err := s.RequestClose(ctx); err != nil {
		return realtime.Event{}, s.abort(err)
	}
	for {
		ev, err := s.Next(ctx)
		if err != nil {
			return realtime.Event{}, s.abort(fmt.Errorf("livews: closed without session.closed, usage unconfirmed: %w", err))
		}
		if ev.Kind == realtime.EventClosed {
			_ = s.conn.Close(websocket.StatusNormalClosure, "")
			return ev, nil
		}
	}
}

// abort drops the socket without the close handshake, which would wait on a
// provider that has already failed or stopped answering. It returns err.
func (s *Session) abort(err error) error {
	_ = s.conn.CloseNow()
	return err
}
