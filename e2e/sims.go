//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// TelnyxState mirrors GET /_sim/state on the Telnyx simulator control port.
type TelnyxState struct {
	Dials []struct {
		CallControlID string         `json:"call_control_id"`
		KeyMatched    bool           `json:"key_matched"`
		Body          map[string]any `json:"body"`
	} `json:"dials"`
	Hangups []struct {
		CallControlID string         `json:"call_control_id"`
		KeyMatched    bool           `json:"key_matched"`
		Body          map[string]any `json:"body"`
	} `json:"hangups"`
	Unexpected []string `json:"unexpected"`
}

// VoiceConn mirrors one ConnectionView from a voice simulator.
type VoiceConn struct {
	Index             int               `json:"index"`
	Path              string            `json:"path"`
	Protocol          string            `json:"protocol"`
	Open              bool              `json:"open"`
	Events            []string          `json:"events"`
	Messages          []json.RawMessage `json:"messages"`
	MessagesTruncated bool              `json:"messages_truncated"`
	AudioAppends      int               `json:"audio_appends"`
	AudioBytes        int64             `json:"audio_bytes"`
	TranscriptionSeen bool              `json:"transcription_seen"`
	// OpenedNS is when the simulator accepted the connection; AppendNS is the
	// receive time of each captured audio append, in arrival order (UnixNano).
	OpenedNS int64   `json:"opened_ns"`
	AppendNS []int64 `json:"append_ns"`
}

// simClient is a bearer-authenticated JSON client for one simulator control
// port. It never follows redirects and never reuses a connection after a
// failure, so a sim that vanished cannot hang the suite.
type simClient struct {
	base string
	key  string
	hc   *http.Client
}

func newSimClient(hc *http.Client, base, key string) *simClient {
	return &simClient{base: strings.TrimRight(base, "/"), key: key, hc: hc}
}

func (c *simClient) do(ctx context.Context, method, path string, in any) (int, []byte, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		body = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, b, nil
}

// TelnyxControl drives the Telnyx simulator's own API.
type TelnyxControl struct{ c *simClient }

// NewTelnyxControl builds the control client for the Telnyx simulator.
func NewTelnyxControl(cfg Config) *TelnyxControl {
	return &TelnyxControl{c: newSimClient(cfg.httpClient(), cfg.TelnyxControl, cfg.TelnyxKey)}
}

// State reads the simulator's recorded traffic.
func (t *TelnyxControl) State(ctx context.Context) (TelnyxState, error) {
	status, b, err := t.c.do(ctx, http.MethodGet, "/_sim/state", nil)
	if err != nil {
		return TelnyxState{}, err
	}
	if status != http.StatusOK {
		return TelnyxState{}, fmt.Errorf("telnyx state = %d", status)
	}
	var st TelnyxState
	if err := json.Unmarshal(b, &st); err != nil {
		return TelnyxState{}, fmt.Errorf("telnyx state decode: %w", err)
	}
	return st, nil
}

// Script replaces the whole script set. Keys are destination numbers for
// dial scripts and control ids for status scripts.
func (t *TelnyxControl) Script(ctx context.Context, dial, status map[string]any) error {
	code, b, err := t.c.do(ctx, http.MethodPut, "/_sim/script",
		map[string]any{"dial_scripts": dial, "status_scripts": status})
	if err != nil {
		return err
	}
	if code != http.StatusNoContent {
		return fmt.Errorf("telnyx script = %d %s", code, b)
	}
	return nil
}

// VoiceControl drives one voice simulator (realtime-sim or live-sim).
type VoiceControl struct{ c *simClient }

// NewVoiceControl builds a control client for a voice simulator base URL.
func NewVoiceControl(hc *http.Client, base, key string) *VoiceControl {
	return &VoiceControl{c: newSimClient(hc, base, key)}
}

// Connections lists every connection since the last reset.
func (v *VoiceControl) Connections(ctx context.Context) ([]VoiceConn, error) {
	status, b, err := v.c.do(ctx, http.MethodGet, "/_sim/connections", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("voice connections = %d", status)
	}
	var out []VoiceConn
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("voice connections decode: %w", err)
	}
	return out, nil
}

// Observation is one request the simulator served, including plain HTTP
// requests that never upgrade to a WebSocket (the text-only route).
type Observation struct {
	Path     string `json:"path"`
	Protocol string `json:"protocol"`
	AuthOK   bool   `json:"auth_ok"`
}

// Observations lists every request served since the last reset.
func (v *VoiceControl) Observations(ctx context.Context) ([]Observation, error) {
	status, b, err := v.c.do(ctx, http.MethodGet, "/_sim/observations", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("voice observations = %d", status)
	}
	var out []Observation
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("voice observations decode: %w", err)
	}
	return out, nil
}

// resetVoiceSim clears one voice simulator's recorded connections. Scripts are
// not part of the reset.
func resetVoiceSim(hc *http.Client, base, key string) error {
	c := newSimClient(hc, base, key)
	status, b, err := c.do(context.Background(), http.MethodPut, "/_sim/reset", nil)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return fmt.Errorf("voice reset = %d %s", status, b)
	}
	return nil
}

// Push sends one raw server event to connection index.
func (v *VoiceControl) Push(ctx context.Context, index int, event map[string]any) error {
	status, b, err := v.c.do(ctx, http.MethodPost, fmt.Sprintf("/_sim/connections/%d/events", index), event)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return fmt.Errorf("push to %d = %d %s", index, status, b)
	}
	return nil
}

// Drop closes connection index without a close frame.
func (v *VoiceControl) Drop(ctx context.Context, index int) error {
	status, b, err := v.c.do(ctx, http.MethodPost, fmt.Sprintf("/_sim/connections/%d/drop", index), nil)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return fmt.Errorf("drop %d = %d %s", index, status, b)
	}
	return nil
}
