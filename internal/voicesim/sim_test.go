package voicesim

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// testKey is built at run time, not written as a literal, so secret scanners
// do not flag it. It only needs to meet the simulator's minimum length.
var testKey = strings.Repeat("v", 32)

func newServer(t *testing.T) (*Sim, *httptest.Server) {
	t.Helper()
	sim, err := New(testKey)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(sim.Handler())
	t.Cleanup(srv.Close)
	return sim, srv
}

func wsURL(srv *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + path
}

func authHeader(key string) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+key)
	return h
}

func dial(t *testing.T, url string, h http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: h})
}

func writeText(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

func readType(t *testing.T, c *websocket.Conn) (string, map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	typ, _ := m["type"].(string)
	return typ, m
}

func observations(t *testing.T, srv *httptest.Server, key string) []Observation {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/_sim/observations", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out []Observation
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNewRequiresLongKey(t *testing.T) {
	if _, err := New("short"); err == nil {
		t.Fatal("short key accepted")
	}
	if _, err := New(testKey); err != nil {
		t.Fatalf("valid key refused: %v", err)
	}
}

// TestRealtimeHandshake: session.created arrives first, session.update is
// answered with session.updated echoing the formats, and the observation
// records the model and event types without secrets.
func TestRealtimeHandshake(t *testing.T) {
	_, srv := newServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/realtime?model=gpt-realtime"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()

	if typ, _ := readType(t, c); typ != "session.created" {
		t.Fatalf("first event = %q, want session.created", typ)
	}
	writeText(t, c, map[string]any{
		"type": "session.update",
		"session": map[string]any{"audio": map[string]any{
			"input":  map[string]any{"format": map[string]any{"type": "audio/pcmu"}},
			"output": map[string]any{"format": map[string]any{"type": "audio/pcmu"}},
		}},
	})
	typ, m := readType(t, c)
	if typ != "session.updated" {
		t.Fatalf("second event = %q, want session.updated", typ)
	}
	if !strings.Contains(stringify(m), "audio/pcmu") {
		t.Fatalf("session.updated did not echo the format: %v", m)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")

	obs := waitObservation(t, srv, 1)
	if obs[0].Protocol != ProtocolRealtime || obs[0].Model != "gpt-realtime" || !obs[0].AuthOK {
		t.Fatalf("observation = %+v", obs[0])
	}
	if len(obs[0].Events) == 0 || obs[0].Events[0] != "session.update" {
		t.Fatalf("events = %v, want session.update first", obs[0].Events)
	}
}

// TestRealtimeRequiresModel: without the model query the server still sends
// session.created first, then closes. A GPT-Live client therefore sees a
// protocol mismatch rather than a refused upgrade.
func TestRealtimeRequiresModel(t *testing.T) {
	_, srv := newServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/realtime"), authHeader(testKey))
	if err != nil {
		t.Fatalf("model-less upgrade refused: %v", err)
	}
	defer func() { _ = c.CloseNow() }()
	if typ, _ := readType(t, c); typ != "session.created" {
		t.Fatalf("first event = %q, want session.created", typ)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); err == nil {
		t.Fatal("model-less session stayed open")
	}
}

// TestLiveHandshake: session.start is answered with session.started carrying the
// session id, model, audio format and client delegation.
func TestLiveHandshake(t *testing.T) {
	_, srv := newServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/live/sessions"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	writeText(t, c, map[string]any{
		"type": "session.start",
		"session": map[string]any{
			"model":      "gpt-live",
			"audio":      map[string]any{"format": map[string]any{"type": "audio/pcmu", "rate": 8000}},
			"delegation": map[string]any{"type": "client"},
		},
	})
	typ, m := readType(t, c)
	if typ != "session.started" {
		t.Fatalf("event = %q, want session.started", typ)
	}
	body := stringify(m)
	for _, want := range []string{"sim_session_1", "gpt-live", "audio/pcmu", `"type":"client"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("session.started missing %q: %s", want, body)
		}
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
	obs := waitObservation(t, srv, 1)
	if obs[0].Protocol != ProtocolLive || obs[0].Model != "gpt-live" {
		t.Fatalf("observation = %+v", obs[0])
	}
}

// TestLiveRejectsQueryString: any query string on the live route is refused.
func TestLiveRejectsQueryString(t *testing.T) {
	_, srv := newServer(t)
	_, res, err := dial(t, wsURL(srv, "/v1/live/sessions?model=x"), authHeader(testKey))
	if err == nil {
		t.Fatal("live upgrade with a query string succeeded")
	}
	if res == nil || res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %v, want 400", res)
	}
}

// TestWrongKeyRefusedBeforeUpgrade: a mismatched key is 401 on every route, and
// the handshake never starts.
func TestWrongKeyRefusedBeforeUpgrade(t *testing.T) {
	_, srv := newServer(t)
	for _, path := range []string{"/v1/realtime?model=m", "/v1/live/sessions"} {
		_, res, err := dial(t, wsURL(srv, path), authHeader("wrong-key-0000000000"))
		if err == nil {
			t.Fatalf("%s: wrong key upgraded", path)
		}
		if res == nil || res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: status = %v, want 401", path, res)
		}
	}
	res, err := http.Get(srv.URL + "/v1/text-only")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("text-only without key = %d, want 401", res.StatusCode)
	}
}

// TestTextOnlyIsPlainHTTP: the text route answers 200 JSON and is not an upgrade.
func TestTextOnlyIsPlainHTTP(t *testing.T) {
	_, srv := newServer(t)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/text-only", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("Upgrade", "websocket")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("text-only = %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("body = %s", body)
	}
}

// TestObservationsHaveNoSecrets: the observation list never carries the key.
func TestObservationsHaveNoSecrets(t *testing.T) {
	_, srv := newServer(t)
	res, err := http.Get(srv.URL + "/v1/text-only")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/_sim/observations", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	out, _ := http.DefaultClient.Do(req)
	defer func() { _ = out.Body.Close() }()
	body, _ := io.ReadAll(out.Body)
	if strings.Contains(string(body), testKey) || strings.Contains(strings.ToLower(string(body)), "authorization") {
		t.Fatalf("observations leaked a secret: %s", body)
	}
}

// TestResetClearsObservations: PUT /_sim/reset empties the record.
func TestResetClearsObservations(t *testing.T) {
	_, srv := newServer(t)
	res, err := http.Get(srv.URL + "/v1/text-only")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if got := observations(t, srv, testKey); len(got) != 1 {
		t.Fatalf("before reset = %d, want 1", len(got))
	}
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/_sim/reset", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("reset = %d", r.StatusCode)
	}
	if got := observations(t, srv, testKey); len(got) != 0 {
		t.Fatalf("after reset = %d, want 0", len(got))
	}
}

// TestObservationsRequireKey: the control surface is key-gated too.
func TestObservationsRequireKey(t *testing.T) {
	_, srv := newServer(t)
	res, err := http.Get(srv.URL + "/_sim/observations")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("keyless observations = %d, want 401", res.StatusCode)
	}
}

// waitObservation polls until n observations exist. The handler records the
// connection asynchronously, so a bounded wait avoids a race.
func waitObservation(t *testing.T, srv *httptest.Server, n int) []Observation {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		obs := observations(t, srv, testKey)
		if len(obs) >= n || time.Now().After(deadline) {
			if len(obs) < n {
				t.Fatalf("observations = %d, want %d", len(obs), n)
			}
			return obs
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func stringify(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// TestStallAcceptsUpgradeAndSendsNothing: the stall route completes the upgrade
// for a valid key, then sends no event. A client read times out, which is the
// wire condition the timeout reason depends on.
func TestStallAcceptsUpgradeAndSendsNothing(t *testing.T) {
	_, srv := newServer(t)
	c, res, err := dial(t, wsURL(srv, "/v1/stall"), authHeader(testKey))
	if err != nil {
		t.Fatalf("stall upgrade failed: %v (status %v)", err, res)
	}
	defer func() { _ = c.CloseNow() }()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, _, err := c.Read(ctx); err == nil {
		t.Fatal("stall route sent an event")
	}
	obs := waitObservation(t, srv, 1)
	if obs[0].Path != "/v1/stall" || !obs[0].AuthOK {
		t.Fatalf("stall observation = %+v", obs[0])
	}
}

// TestStallRefusesWrongKeyBeforeUpgrade: the stall route applies the same key
// check as the other routes, so a wrong key is refused with 401 and no upgrade.
func TestStallRefusesWrongKeyBeforeUpgrade(t *testing.T) {
	_, srv := newServer(t)
	_, res, err := dial(t, wsURL(srv, "/v1/stall"), authHeader("wrong-key-0000000000"))
	if err == nil {
		t.Fatal("stall upgraded with a wrong key")
	}
	if res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %v, want 401", res)
	}
}
