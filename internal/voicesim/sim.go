// Package voicesim is a loopback-only stand-in for the AI voice providers. It
// speaks the startup handshakes of the production primary adapters, so the
// connectivity probe and the call path can be exercised without a paid
// provider. It is test tooling, not a provider.
//
// Endpoints:
//
//	/v1/realtime            Realtime GA: server-first session.created, then
//	                        session.update answered by session.updated. The
//	                        model query is required; without it the session is
//	                        closed after session.created.
//	/v1/live/sessions       GPT-Live: client-first session.start answered by
//	                        session.started. Any query string is refused with
//	                        400 before any upgrade.
//	/v1/text-only           plain HTTP 200 JSON, never a WebSocket.
//	/v1/stall               accepts the upgrade, then sends nothing, so a
//	                        client handshake runs out of time.
//	GET  /_sim/observations recorded connections, without secrets
//	PUT  /_sim/reset        clears recorded connections
//
// Every route requires the simulator key as a Bearer token, compared in
// constant time. A mismatch is refused with 401 before any upgrade. After the
// handshake the simulator records event types. A Live session.close is the one
// client event it answers: with session.closed and reason close_requested, in
// every mode. It never answers any event with audio or a response.
package voicesim

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Protocol labels recorded for each route.
const (
	ProtocolRealtime = "realtime"
	ProtocolLive     = "live"
	ProtocolText     = "text"
)

// minKeyLen bounds the simulator key so a trivially guessable value is refused.
const minKeyLen = 16

// sessionID is the fixed provider session id the simulator reports.
const sessionID = "sim_session_1"

// ErrKeyRequired reports a simulator started without a usable key.
var ErrKeyRequired = errors.New("voicesim: an api key of at least 16 bytes is required")

// ErrKeysShared refuses a control key equal to the provider key.
var ErrKeysShared = errors.New("voicesim: the control key must differ from the provider key")

// Observation is one recorded connection. It carries the route, the protocol,
// the requested model, whether the key matched and the client event types in
// arrival order. It never carries the key, headers or any payload.
type Observation struct {
	Path     string   `json:"path"`
	Protocol string   `json:"protocol"`
	Model    string   `json:"model"`
	AuthOK   bool     `json:"auth_ok"`
	Events   []string `json:"events"`
}

// Sim is the simulator. Build it with New and serve Handler.
type Sim struct {
	key []byte
	// controlKey, when set, guards /_sim/* instead of key. Only the scripted
	// e2e simulators set it; the default simulator uses one key everywhere.
	controlKey []byte

	mu  sync.Mutex
	obs []Observation

	// scripted is set only by NewScripted. It enables the control routes and
	// per-connection capture in scripted.go. Default simulators never touch
	// the fields below.
	scripted bool
	cmu      sync.Mutex
	connSeq  int
	conns    []*liveConn
}

// New builds a simulator that accepts the given key.
func New(apiKey string) (*Sim, error) {
	if len(apiKey) < minKeyLen {
		return nil, ErrKeyRequired
	}
	return &Sim{key: []byte(apiKey)}, nil
}

// Handler returns the HTTP surface of the simulator.
func (s *Sim) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/realtime", s.realtime)
	mux.HandleFunc("/v1/live/sessions", s.live)
	mux.HandleFunc("/v1/text-only", s.text)
	mux.HandleFunc("/v1/stall", s.stall)
	mux.HandleFunc("GET /_sim/observations", s.observations)
	mux.HandleFunc("PUT /_sim/reset", s.reset)
	if s.scripted {
		s.mountScripted(mux)
	}
	return mux
}

// authorized reports whether the request carries the provider key. It guards
// the /v1 routes, which are the surface callharbor sends its AI secret to.
func (s *Sim) authorized(r *http.Request) bool {
	return bearerMatches(r, s.key)
}

// controlAuthorized reports whether the request may use the /_sim control
// routes. In a simulator built with a separate control key only that key
// passes, so the provider key the app stores cannot read or reset the sim. In
// a single-key simulator the control routes accept the provider key, as before.
func (s *Sim) controlAuthorized(r *http.Request) bool {
	if s.controlKey == nil {
		return bearerMatches(r, s.key)
	}
	return bearerMatches(r, s.controlKey)
}

// bearerMatches compares the request's Bearer token with want in constant time.
func bearerMatches(r *http.Request, want []byte) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), want) == 1
}

// begin records a connection and returns its index. The index stays valid for
// the connection's life, even if the simulator is reset while it is open.
func (s *Sim) begin(path, protocol string, authOK bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.obs = append(s.obs, Observation{Path: path, Protocol: protocol, AuthOK: authOK, Events: []string{}})
	return len(s.obs) - 1
}

func (s *Sim) setModel(idx int, model string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx < len(s.obs) {
		s.obs[idx].Model = model
	}
}

func (s *Sim) addEvent(idx int, typ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx < len(s.obs) {
		s.obs[idx].Events = append(s.obs[idx].Events, typ)
	}
}

// refuse answers before any upgrade. The body is a fixed message and never
// echoes the request.
func refuse(w http.ResponseWriter, code int, msg string) {
	http.Error(w, msg, code)
}

// realtime serves the Realtime GA handshake.
func (s *Sim) realtime(w http.ResponseWriter, r *http.Request) {
	authOK := s.authorized(r)
	idx := s.begin(r.URL.Path, ProtocolRealtime, authOK)
	if !authOK {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	model := r.URL.Query().Get("model")
	s.setModel(idx, model)

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	ctx := r.Context()
	lc := s.track(r.URL.Path, ProtocolRealtime, conn)
	defer lc.finish()
	lc.setModel(model)

	// Server-first: Realtime announces the session before the client speaks.
	// A request without the model query still gets session.created, so a
	// client speaking another protocol sees a protocol mismatch, not a refused
	// upgrade. The session is then closed.
	if err := writeJSON(ctx, conn, map[string]any{
		"type":    "session.created",
		"session": map[string]any{"id": sessionID, "type": "realtime"},
	}); err != nil {
		return
	}
	if model == "" {
		_ = conn.Close(websocket.StatusPolicyViolation, "model query is required")
		return
	}
	typ, msg, err := readEvent(ctx, conn)
	if err != nil {
		return
	}
	s.addEvent(idx, typ)
	lc.record(typ, msg)
	if typ != "session.update" {
		_ = conn.Close(websocket.StatusPolicyViolation, "expected session.update")
		return
	}
	in, out := audioFormats(msg)
	if err := writeJSON(ctx, conn, map[string]any{
		"type": "session.updated",
		"session": map[string]any{
			"type":  "realtime",
			"audio": map[string]any{"input": map[string]any{"format": in}, "output": map[string]any{"format": out}},
		},
	}); err != nil {
		return
	}
	s.drainWith(ctx, conn, idx, ProtocolRealtime, lc)
}

// live serves the GPT-Live handshake.
func (s *Sim) live(w http.ResponseWriter, r *http.Request) {
	authOK := s.authorized(r)
	idx := s.begin(r.URL.Path, ProtocolLive, authOK)
	if !authOK {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if r.URL.RawQuery != "" {
		refuse(w, http.StatusBadRequest, "query string not allowed")
		return
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	ctx := r.Context()
	lc := s.track(r.URL.Path, ProtocolLive, conn)
	defer lc.finish()

	typ, msg, err := readEvent(ctx, conn)
	if err != nil {
		return
	}
	s.addEvent(idx, typ)
	lc.record(typ, msg)
	if typ != "session.start" {
		_ = conn.Close(websocket.StatusPolicyViolation, "expected session.start")
		return
	}
	model, format := startFields(msg)
	s.setModel(idx, model)
	lc.setModel(model)
	if err := writeJSON(ctx, conn, map[string]any{
		"type": "session.started",
		"session": map[string]any{
			"id":         sessionID,
			"model":      model,
			"audio":      map[string]any{"format": format},
			"delegation": map[string]any{"type": "client"},
		},
	}); err != nil {
		return
	}
	s.drainWith(ctx, conn, idx, ProtocolLive, lc)
}

// text serves a plain JSON route that is not a WebSocket.
func (s *Sim) text(w http.ResponseWriter, r *http.Request) {
	authOK := s.authorized(r)
	s.begin(r.URL.Path, ProtocolText, authOK)
	if !authOK {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// stall accepts the WebSocket upgrade and then sends nothing, so a client's
// handshake waits until its own timeout fires. It is the wire-level case for
// the timeout reason. It returns once the client goes away or the server
// closes.
func (s *Sim) stall(w http.ResponseWriter, r *http.Request) {
	authOK := s.authorized(r)
	idx := s.begin(r.URL.Path, ProtocolRealtime, authOK)
	if !authOK {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	// Read until the client closes, so the connection stays open and silent.
	s.drain(r.Context(), conn, idx)
}

func (s *Sim) observations(w http.ResponseWriter, r *http.Request) {
	if !s.controlAuthorized(r) {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	s.mu.Lock()
	out := make([]Observation, len(s.obs))
	copy(out, s.obs)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Sim) reset(w http.ResponseWriter, r *http.Request) {
	if !s.controlAuthorized(r) {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	s.mu.Lock()
	s.obs = nil
	s.mu.Unlock()
	if s.scripted {
		s.pruneClosed()
	}
	w.WriteHeader(http.StatusNoContent)
}

// drain records client events on the stall route until the connection ends. It
// never answers them.
func (s *Sim) drain(ctx context.Context, conn *websocket.Conn, idx int) {
	s.drainWith(ctx, conn, idx, ProtocolRealtime, nil)
}

// drainWith records client events until the connection ends, with per-connection
// capture when lc is set (scripted mode). A GPT-Live session.close is answered
// with the documented session.closed and reason close_requested, in every mode,
// so a validation's close is confirmed without waiting for the caller's timeout.
// Realtime never sends session.close, and its route passes protocol realtime,
// so it is never answered here.
func (s *Sim) drainWith(ctx context.Context, conn *websocket.Conn, idx int, protocol string, lc *liveConn) {
	for {
		typ, msg, err := readEvent(ctx, conn)
		if err != nil {
			return
		}
		// Stamp the receive time before any work, so an append's arrival is
		// not inflated by the capture lock.
		at := time.Now().UnixNano()
		s.addEvent(idx, typ)
		lc.recordAt(typ, msg, at)
		if protocol == ProtocolLive && typ == "session.close" {
			if err := writeJSON(ctx, conn, map[string]any{"type": "session.closed", "reason": "close_requested"}); err != nil {
				return
			}
		}
	}
}

// readEvent reads one text JSON event and returns its type.
func readEvent(ctx context.Context, conn *websocket.Conn) (string, []byte, error) {
	typ, b, err := conn.Read(ctx)
	if err != nil {
		return "", nil, err
	}
	if typ != websocket.MessageText {
		return "", nil, errors.New("voicesim: binary frame")
	}
	var h struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(b, &h); err != nil || h.Type == "" {
		return "", nil, errors.New("voicesim: message without type")
	}
	return h.Type, b, nil
}

func writeJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, b)
}

// audioFormats returns the input and output formats a session.update asked for,
// so the simulator echoes them exactly.
func audioFormats(msg []byte) (in, out any) {
	var u struct {
		Session struct {
			Audio struct {
				Input struct {
					Format any `json:"format"`
				} `json:"input"`
				Output struct {
					Format any `json:"format"`
				} `json:"output"`
			} `json:"audio"`
		} `json:"session"`
	}
	_ = json.Unmarshal(msg, &u)
	return u.Session.Audio.Input.Format, u.Session.Audio.Output.Format
}

// startFields returns the model and audio format a session.start asked for.
func startFields(msg []byte) (string, any) {
	var s struct {
		Session struct {
			Model string `json:"model"`
			Audio struct {
				Format any `json:"format"`
			} `json:"audio"`
		} `json:"session"`
	}
	_ = json.Unmarshal(msg, &s)
	return s.Session.Model, s.Session.Audio.Format
}
