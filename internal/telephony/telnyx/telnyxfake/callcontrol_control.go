package telnyxfake

import (
	"encoding/json"
	"io"
	"net/http"
)

// maxScriptBody bounds a PUT /_sim/script body.
const maxScriptBody = 64 << 10

// State is the snapshot served by GET /_sim/state.
type State struct {
	Dials      []Dial       `json:"dials"`
	Hangups    []Hangup     `json:"hangups"`
	Statuses   []StatusRead `json:"status_reads"`
	Requests   []Request    `json:"requests"`
	Unexpected []string     `json:"unexpected"`
}

// ScriptUpdate is the body of PUT /_sim/script. Keys are destination numbers
// for DialScripts and control ids for StatusScripts. Each PUT replaces the
// whole script set, so a test states its intent in one request.
type ScriptUpdate struct {
	DialScripts   map[string]Script `json:"dial_scripts"`
	StatusScripts map[string]Script `json:"status_scripts"`
}

// Control returns the sim's own API. Every route requires the control key as a
// Bearer token. It never answers a Telnyx route.
func (c *CallControl) Control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_sim/state", c.controlAuth(c.state))
	mux.HandleFunc("PUT /_sim/script", c.controlAuth(c.putScript))
	mux.HandleFunc("PUT /_sim/reset", c.controlAuth(c.reset))
	return mux
}

func (c *CallControl) controlAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !bearerMatches(r, c.acct.ControlAPIKey) {
			writeTelnyxError(w, http.StatusUnauthorized, "10009", "Unauthorized")
			return
		}
		next(w, r)
	}
}

func (c *CallControl) state(w http.ResponseWriter, _ *http.Request) {
	c.mu.Lock()
	st := State{
		Dials:      append([]Dial{}, c.dials...),
		Hangups:    append([]Hangup{}, c.hangups...),
		Statuses:   append([]StatusRead{}, c.statuses...),
		Requests:   append([]Request{}, c.requests...),
		Unexpected: append([]string{}, c.unexpect...),
	}
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}

func (c *CallControl) putScript(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxScriptBody+1))
	if err != nil || len(body) > maxScriptBody {
		http.Error(w, "script too large or unreadable", http.StatusBadRequest)
		return
	}
	var up ScriptUpdate
	if err := json.Unmarshal(body, &up); err != nil {
		http.Error(w, "script must be a JSON object", http.StatusBadRequest)
		return
	}
	if up.DialScripts == nil {
		up.DialScripts = map[string]Script{}
	}
	if up.StatusScripts == nil {
		up.StatusScripts = map[string]Script{}
	}
	c.mu.Lock()
	c.dialScripts = up.DialScripts
	c.statusScripts = up.StatusScripts
	c.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// reset clears recorded traffic and scripts. Sequence numbers keep counting so
// a control id is never reused within one simulator's life.
func (c *CallControl) reset(w http.ResponseWriter, _ *http.Request) {
	c.mu.Lock()
	c.dials = nil
	c.hangups = nil
	c.statuses = nil
	c.requests = nil
	c.unexpect = nil
	c.dialScripts = map[string]Script{}
	c.statusScripts = map[string]Script{}
	c.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}
