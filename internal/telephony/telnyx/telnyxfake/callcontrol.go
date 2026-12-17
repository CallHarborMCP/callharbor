// Package telnyxfake's Call Control simulator is a loopback-capable stand-in for
// the Telnyx Call Control REST API used by the end-to-end environment. It serves
// the read-only validation calls, dial, status read and hangup under the /v2
// prefix, and records every request so the suite can assert on the traffic.
//
// It is independent of CallHarbor's adapter: it shares no code with the client
// beyond the documented wire shapes, and it never answers a route it does not
// implement. Such a route is recorded as unexpected and answered 404, so the
// suite can fail on it.
//
// Two handlers are exposed. REST (CallControl.REST) is the Telnyx-facing
// surface. Control (CallControl.Control) is the sim's own authenticated
// observation and scripting API, served on a separate port.
package telnyxfake

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

// Account describes the configured Telnyx account the simulator impersonates.
type Account struct {
	APIKey        string // Bearer key the REST surface accepts
	ConnectionID  string // Call Control application / connection id
	CallerNumber  string // E.164 number the account owns
	AppActive     bool   // reported by GET /call_control_applications/{id}
	ControlAPIKey string // Bearer key for the control surface
}

// Dial is one recorded POST /v2/calls.
type Dial struct {
	CallControlID string         `json:"call_control_id"`
	KeyMatched    bool           `json:"key_matched"`
	Body          map[string]any `json:"body"`
}

// Hangup is one recorded POST /v2/calls/{id}/actions/hangup.
type Hangup struct {
	CallControlID string         `json:"call_control_id"`
	KeyMatched    bool           `json:"key_matched"`
	Body          map[string]any `json:"body"`
}

// StatusRead is one recorded GET /v2/calls/{id}.
type StatusRead struct {
	CallControlID string `json:"call_control_id"`
	KeyMatched    bool   `json:"key_matched"`
}

// Request is one recorded request on the REST surface.
type Request struct {
	Method     string `json:"method"`
	Path       string `json:"path"`
	KeyMatched bool   `json:"key_matched"`
}

// Script is the scripted behaviour of one destination number or call. Zero
// values mean the default: the dial is accepted and the call is alive.
type Script struct {
	// RejectStatus, when non-zero, makes the matching dial answer that HTTP
	// status with a Telnyx error body and no call_control_id.
	RejectStatus int `json:"reject_status,omitempty"`
	// RejectCode is the Telnyx error code in the rejection body, for example
	// "21211" or "10005".
	RejectCode string `json:"reject_code,omitempty"`
	// StatusGone makes the status read for this call answer 404.
	StatusGone bool `json:"status_gone,omitempty"`
	// NotAlive makes the status read report is_alive false.
	NotAlive bool `json:"not_alive,omitempty"`
}

// CallControl is the simulator state. Build it with NewCallControl.
type CallControl struct {
	acct Account

	mu       sync.Mutex
	seq      int
	dials    []Dial
	hangups  []Hangup
	statuses []StatusRead
	requests []Request
	unexpect []string
	// dialScripts is keyed by destination number, statusScripts by control id.
	dialScripts   map[string]Script
	statusScripts map[string]Script
}

// NewCallControl builds a simulator for the given account.
func NewCallControl(acct Account) (*CallControl, error) {
	if acct.APIKey == "" || acct.ControlAPIKey == "" || acct.ConnectionID == "" || acct.CallerNumber == "" {
		return nil, fmt.Errorf("telnyxfake: account needs api key, control key, connection id and caller number")
	}
	if acct.APIKey == acct.ControlAPIKey {
		return nil, fmt.Errorf("telnyxfake: control key must differ from the REST api key")
	}
	return &CallControl{
		acct:          acct,
		dialScripts:   map[string]Script{},
		statusScripts: map[string]Script{},
	}, nil
}

// bearerMatches reports whether the request's Authorization is the given key,
// compared in constant time. It never reveals the expected key.
func bearerMatches(r *http.Request, key string) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(key)) == 1
}

func (c *CallControl) record(method, path string, matched bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, Request{Method: method, Path: path, KeyMatched: matched})
}

// REST returns the Telnyx-facing handler. Every route answers only the Bearer
// REST key, and every request is recorded.
func (c *CallControl) REST() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v2/call_control_applications/{id}", c.guard(c.getApplication))
	mux.HandleFunc("GET /v2/phone_numbers", c.guard(c.listPhoneNumbers))
	mux.HandleFunc("POST /v2/calls", c.guard(c.dial))
	mux.HandleFunc("GET /v2/calls/{id}", c.guard(c.statusRead))
	mux.HandleFunc("POST /v2/calls/{id}/actions/hangup", c.guard(c.hangup))
	mux.HandleFunc("/", c.unexpected)
	return mux
}

// guard records the request, checks the Bearer key and refuses a mismatch with
// the Telnyx error shape. The handler runs only when the key matches.
func (c *CallControl) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		matched := bearerMatches(r, c.acct.APIKey)
		c.record(r.Method, r.URL.Path, matched)
		if !matched {
			writeTelnyxError(w, http.StatusUnauthorized, "10009", "Unauthorized")
			return
		}
		next(w, r)
	}
}

// unexpected records any route the simulator does not implement, then 404s.
func (c *CallControl) unexpected(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.unexpect = append(c.unexpect, r.Method+" "+r.URL.Path)
	c.mu.Unlock()
	writeTelnyxError(w, http.StatusNotFound, "10005", "Resource not found")
}

func writeTelnyxError(w http.ResponseWriter, code int, errCode, title string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]any{{"code": errCode, "title": title}}})
}

func writeData(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": v})
}

func (c *CallControl) getApplication(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("id") != c.acct.ConnectionID {
		writeTelnyxError(w, http.StatusNotFound, "10005", "Resource not found")
		return
	}
	writeData(w, map[string]any{"id": r.PathValue("id"), "active": c.acct.AppActive, "webhook_api_version": "2"})
}

func (c *CallControl) listPhoneNumbers(w http.ResponseWriter, r *http.Request) {
	want := r.URL.Query().Get("filter[phone_number]")
	out := []map[string]any{}
	if want == strings.TrimPrefix(c.acct.CallerNumber, "+") {
		out = append(out, map[string]any{
			"id": "pn-sim-1", "phone_number": c.acct.CallerNumber, "status": "active",
			"connection_id": c.acct.ConnectionID,
		})
	}
	writeData(w, out)
}

// dial accepts POST /v2/calls. A scripted rejection for the destination is
// answered with the scripted status and no call_control_id.
func (c *CallControl) dial(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeTelnyxError(w, http.StatusBadRequest, "10004", "Invalid body")
		return
	}
	to, _ := body["to"].(string)

	c.mu.Lock()
	script := c.dialScripts[to]
	if script.RejectStatus != 0 {
		c.dials = append(c.dials, Dial{KeyMatched: true, Body: body})
		c.mu.Unlock()
		writeTelnyxError(w, script.RejectStatus, script.RejectCode, "Call rejected")
		return
	}
	c.seq++
	id := fmt.Sprintf("v3:sim-%d", c.seq)
	c.dials = append(c.dials, Dial{CallControlID: id, KeyMatched: true, Body: body})
	c.mu.Unlock()

	writeData(w, map[string]any{
		"call_control_id": id, "call_leg_id": fmt.Sprintf("leg-sim-%d", c.seq), "call_session_id": fmt.Sprintf("sess-sim-%d", c.seq),
	})
}

// statusRead answers GET /v2/calls/{id}. Scripts decide 404 and is_alive.
func (c *CallControl) statusRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	c.mu.Lock()
	c.statuses = append(c.statuses, StatusRead{CallControlID: id, KeyMatched: true})
	script := c.statusScripts[id]
	c.mu.Unlock()
	if script.StatusGone {
		writeTelnyxError(w, http.StatusNotFound, "10005", "Resource not found")
		return
	}
	writeData(w, map[string]any{"call_control_id": id, "is_alive": !script.NotAlive})
}

// hangup accepts POST /v2/calls/{id}/actions/hangup.
func (c *CallControl) hangup(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
	c.mu.Lock()
	c.hangups = append(c.hangups, Hangup{CallControlID: r.PathValue("id"), KeyMatched: true, Body: body})
	c.mu.Unlock()
	writeData(w, map[string]any{})
}
