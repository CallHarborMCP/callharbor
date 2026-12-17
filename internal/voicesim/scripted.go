package voicesim

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Scripted mode is opt-in through NewScripted. It keeps the default handshakes
// and adds two things for the end-to-end environment: per-connection capture
// of client messages, and a control API that pushes server events and drops
// sockets. A Live session.close is answered with session.closed and reason
// close_requested in every mode, including New(key), not only scripted mode.
// New(key) has no per-connection capture and no /_sim/connections control routes.
// It keeps the observations and reset routes.
//
// Control routes, all requiring the simulator key as a Bearer token:
//
//	GET  /_sim/connections                  ConnectionView per connection since the last reset
//	POST /_sim/connections/{index}/events   push one raw server event (a JSON object with "type")
//	POST /_sim/connections/{index}/drop     close the socket abruptly, without a close frame

const (
	audioAppendRealtime = "input_audio_buffer.append"
	audioAppendLive     = "session.input_audio.append"
	transcriptionKey    = "transcription"

	// maxCapturedMessages and maxCapturedBytes bound what one connection keeps
	// in full. Counters keep counting past the bound, and MessagesTruncated says
	// so.
	maxCapturedMessages = 4096
	maxCapturedBytes    = 4 << 20
	maxPushedEvent      = 64 << 10
	pushTimeout         = 5 * time.Second
)

var errConnClosed = errors.New("voicesim: connection is closed")

// ConnectionView is the control API's view of one scripted connection. It
// carries client messages but never the simulator key or request headers.
type ConnectionView struct {
	Index             int               `json:"index"`
	Path              string            `json:"path"`
	Protocol          string            `json:"protocol"`
	Model             string            `json:"model"`
	Open              bool              `json:"open"`
	Events            []string          `json:"events"`
	Messages          []json.RawMessage `json:"messages"`
	MessagesTruncated bool              `json:"messages_truncated"`
	EventCount        int               `json:"event_count"`
	AudioAppends      int               `json:"audio_appends"`
	AudioBytes        int64             `json:"audio_bytes"`
	TranscriptionSeen bool              `json:"transcription_seen"`
	// OpenedNS is when the connection was accepted; AppendNS is the receive
	// time of each captured audio append, in arrival order (UnixNano).
	OpenedNS int64   `json:"opened_ns"`
	AppendNS []int64 `json:"append_ns"`
}

// liveConn is one accepted scripted connection. A nil *liveConn is valid and
// means default mode: every method is a no-op on nil.
type liveConn struct {
	id       int
	path     string
	protocol string
	conn     *websocket.Conn

	mu            sync.Mutex
	model         string
	closed        bool
	eventCount    int
	events        []string
	messages      []json.RawMessage
	msgBytes      int
	truncated     bool
	audioAppends  int
	audioBytes    int64
	transcription bool
	// openedNS is when the connection was accepted. appendNS holds the receive
	// time of each captured audio append, in the same order as messages.
	openedNS int64
	appendNS []int64
}

// NewScripted builds a simulator in scripted mode. The key rules match New.
// The one key guards both the provider routes and /_sim/*.
func NewScripted(apiKey string) (*Sim, error) {
	s, err := New(apiKey)
	if err != nil {
		return nil, err
	}
	s.scripted = true
	return s, nil
}

// NewScriptedWithControl builds a scripted simulator with a separate control
// key for /_sim/*. The provider key guards /v1 only, so the key callharbor
// stores as its AI secret cannot read or reset the simulator. Both keys must
// meet the New length rule and differ.
func NewScriptedWithControl(providerKey, controlKey string) (*Sim, error) {
	s, err := NewScripted(providerKey)
	if err != nil {
		return nil, err
	}
	if len(controlKey) < minKeyLen {
		return nil, ErrKeyRequired
	}
	if controlKey == providerKey {
		return nil, ErrKeysShared
	}
	s.controlKey = []byte(controlKey)
	return s, nil
}

// track registers an accepted connection. It returns nil in default mode.
func (s *Sim) track(path, protocol string, conn *websocket.Conn) *liveConn {
	if !s.scripted {
		return nil
	}
	s.cmu.Lock()
	defer s.cmu.Unlock()
	s.connSeq++
	c := &liveConn{id: s.connSeq, path: path, protocol: protocol, conn: conn, openedNS: time.Now().UnixNano()}
	s.conns = append(s.conns, c)
	return c
}

// pruneClosed drops connections that are no longer open. Reset calls it, so
// open sockets keep their index and closed ones stop accumulating.
func (s *Sim) pruneClosed() {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	open := s.conns[:0]
	for _, c := range s.conns {
		c.mu.Lock()
		isOpen := !c.closed
		c.mu.Unlock()
		if isOpen {
			open = append(open, c)
		}
	}
	s.conns = open
}

func (c *liveConn) setModel(model string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.model = model
}

// record captures one client message without a receive time.
func (c *liveConn) record(typ string, raw []byte) {
	c.recordAt(typ, raw, time.Now().UnixNano())
}

// recordAt captures one client message. typ and raw come from readEvent; at is
// the receive time in UnixNano. The time is kept only for audio appends, one
// entry per captured append, so it lines up with the captured messages.
func (c *liveConn) recordAt(typ string, raw []byte, at int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.eventCount++
	if (typ == audioAppendRealtime || typ == audioAppendLive) && len(c.messages) < maxCapturedMessages && c.msgBytes+len(raw) <= maxCapturedBytes {
		c.appendNS = append(c.appendNS, at)
	}
	if len(c.messages) < maxCapturedMessages && c.msgBytes+len(raw) <= maxCapturedBytes {
		c.messages = append(c.messages, append(json.RawMessage(nil), raw...))
		c.events = append(c.events, typ)
		c.msgBytes += len(raw)
	} else {
		c.truncated = true
	}
	if typ == audioAppendRealtime || typ == audioAppendLive {
		c.audioAppends++
		c.audioBytes += decodedAudioLen(raw)
	}
	if hasKey(raw, transcriptionKey) {
		c.transcription = true
	}
}

// finish marks the connection closed once its handler returns.
func (c *liveConn) finish() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
}

// push writes one raw server event to the open socket.
func (c *liveConn) push(ctx context.Context, msg []byte) error {
	c.mu.Lock()
	open := !c.closed
	c.mu.Unlock()
	if !open {
		return errConnClosed
	}
	return c.conn.Write(ctx, websocket.MessageText, msg)
}

// drop marks the connection closed and tears down the socket without a close
// frame, so the client sees an abrupt end.
func (c *liveConn) drop() {
	c.finish()
	_ = c.conn.CloseNow()
}

func (c *liveConn) view() ConnectionView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ConnectionView{
		Index:             c.id,
		Path:              c.path,
		Protocol:          c.protocol,
		Model:             c.model,
		Open:              !c.closed,
		Events:            append([]string{}, c.events...),
		Messages:          append([]json.RawMessage{}, c.messages...),
		MessagesTruncated: c.truncated,
		EventCount:        c.eventCount,
		AudioAppends:      c.audioAppends,
		AudioBytes:        c.audioBytes,
		TranscriptionSeen: c.transcription,
		OpenedNS:          c.openedNS,
		AppendNS:          append([]int64{}, c.appendNS...),
	}
}

// decodedAudioLen returns the decoded byte count of an append's audio field.
// A malformed payload counts as zero bytes; the append is still counted.
func decodedAudioLen(raw []byte) int64 {
	var a struct {
		Audio string `json:"audio"`
	}
	if json.Unmarshal(raw, &a) != nil {
		return 0
	}
	b, err := base64.StdEncoding.DecodeString(a.Audio)
	if err != nil {
		return 0
	}
	return int64(len(b))
}

// hasKey reports whether the JSON message contains key at any depth, as an
// object key. A null value still counts.
func hasKey(raw []byte, key string) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	return containsKey(v, key)
}

func containsKey(v any, key string) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if k == key || containsKey(child, key) {
				return true
			}
		}
	case []any:
		for _, child := range x {
			if containsKey(child, key) {
				return true
			}
		}
	}
	return false
}

// mountScripted adds the control routes. Only scripted simulators serve them,
// so a default simulator answers these paths exactly as it always has.
func (s *Sim) mountScripted(mux *http.ServeMux) {
	mux.HandleFunc("GET /_sim/connections", s.listConnections)
	mux.HandleFunc("POST /_sim/connections/{index}/events", s.pushEvent)
	mux.HandleFunc("POST /_sim/connections/{index}/drop", s.dropConnection)
}

func (s *Sim) listConnections(w http.ResponseWriter, r *http.Request) {
	if !s.controlAuthorized(r) {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	s.cmu.Lock()
	views := make([]ConnectionView, 0, len(s.conns))
	for _, c := range s.conns {
		views = append(views, c.view())
	}
	s.cmu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(views)
}

// connFor authenticates the request and resolves {index}. On failure it has
// already written the response.
func (s *Sim) connFor(w http.ResponseWriter, r *http.Request) (*liveConn, bool) {
	if !s.controlAuthorized(r) {
		refuse(w, http.StatusUnauthorized, "unauthorized")
		return nil, false
	}
	idx, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		refuse(w, http.StatusBadRequest, "index must be a number")
		return nil, false
	}
	s.cmu.Lock()
	defer s.cmu.Unlock()
	for _, c := range s.conns {
		if c.id == idx {
			return c, true
		}
	}
	refuse(w, http.StatusNotFound, "no such connection")
	return nil, false
}

func (s *Sim) pushEvent(w http.ResponseWriter, r *http.Request) {
	c, ok := s.connFor(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPushedEvent+1))
	if err != nil {
		refuse(w, http.StatusBadRequest, "unreadable body")
		return
	}
	if len(body) > maxPushedEvent {
		refuse(w, http.StatusRequestEntityTooLarge, "event too large")
		return
	}
	var h struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(body, &h) != nil || h.Type == "" {
		refuse(w, http.StatusBadRequest, "event must be a JSON object with a type")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pushTimeout)
	defer cancel()
	if err := c.push(ctx, body); err != nil {
		refuse(w, http.StatusConflict, "connection is not open")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Sim) dropConnection(w http.ResponseWriter, r *http.Request) {
	c, ok := s.connFor(w, r)
	if !ok {
		return
	}
	c.drop()
	w.WriteHeader(http.StatusNoContent)
}
