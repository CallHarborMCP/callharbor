package voicesim

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func newScriptedServer(t *testing.T) (*Sim, *httptest.Server) {
	t.Helper()
	sim, err := NewScripted(testKey)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(sim.Handler())
	t.Cleanup(srv.Close)
	return sim, srv
}

func controlReq(t *testing.T, method, url, key string, body []byte) (int, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func listConns(t *testing.T, srv *httptest.Server) []ConnectionView {
	t.Helper()
	code, b := controlReq(t, http.MethodGet, srv.URL+"/_sim/connections", testKey, nil)
	if code != http.StatusOK {
		t.Fatalf("list: %d %s", code, b)
	}
	var views []ConnectionView
	if err := json.Unmarshal(b, &views); err != nil {
		t.Fatal(err)
	}
	return views
}

// waitConn polls the control API until a connection with the given path
// exists, bounded by a deadline.
func waitConn(t *testing.T, srv *httptest.Server, path string) ConnectionView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, v := range listConns(t, srv) {
			if v.Path == path {
				return v
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no connection on %s", path)
	return ConnectionView{}
}

func TestDefaultSimHasNoControlRoutes(t *testing.T) {
	_, srv := newServer(t)
	code, _ := controlReq(t, http.MethodGet, srv.URL+"/_sim/connections", testKey, nil)
	if code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
		t.Fatalf("default sim served /_sim/connections with %d", code)
	}
}

func TestNewScriptedChecksKey(t *testing.T) {
	if _, err := NewScripted("short"); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestScriptedControlRequiresKey(t *testing.T) {
	_, srv := newScriptedServer(t)
	for _, key := range []string{"", strings.Repeat("z", 32)} {
		code, _ := controlReq(t, http.MethodGet, srv.URL+"/_sim/connections", key, nil)
		if code != http.StatusUnauthorized {
			t.Fatalf("key %q: got %d", key, code)
		}
	}
	code, _ := controlReq(t, http.MethodPost, srv.URL+"/_sim/connections/1/drop", "", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("drop without key: %d", code)
	}
}

func TestScriptedRealtimeCaptureAndAudio(t *testing.T) {
	_, srv := newScriptedServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/realtime?model=gpt-realtime-2.1"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	readJSON(t, c) // session.created
	writeText(t, c, map[string]any{"type": "session.update", "session": map[string]any{
		"audio": map[string]any{"input": map[string]any{"format": map[string]any{"type": "audio/pcmu"}}, "output": map[string]any{"format": map[string]any{"type": "audio/pcmu"}}},
	}})
	readJSON(t, c) // session.updated

	audio := base64.StdEncoding.EncodeToString([]byte("0123456789"))
	writeText(t, c, map[string]any{"type": "input_audio_buffer.append", "audio": audio})
	writeText(t, c, map[string]any{"type": "response.create", "response": map[string]any{"instructions": "x"}})

	v := waitMessages(t, srv, "/v1/realtime", 3)
	if v.Protocol != ProtocolRealtime || v.Model != "gpt-realtime-2.1" || !v.Open {
		t.Fatalf("view: %+v", v)
	}
	if v.AudioAppends != 1 || v.AudioBytes != 10 {
		t.Fatalf("audio counters: appends=%d bytes=%d", v.AudioAppends, v.AudioBytes)
	}
	if v.TranscriptionSeen {
		t.Fatal("transcription flagged without a transcription key")
	}
	if len(v.Messages) != 3 || len(v.Events) != 3 || v.Events[0] != "session.update" {
		t.Fatalf("captured: %v", v.Events)
	}
}

// waitMessages polls until the named connection has captured at least n
// messages.
func waitMessages(t *testing.T, srv *httptest.Server, path string, n int) ConnectionView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, v := range listConns(t, srv) {
			if v.Path == path && len(v.Messages) >= n {
				return v
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s did not capture %d messages", path, n)
	return ConnectionView{}
}

func TestScriptedTranscriptionKeyFlagged(t *testing.T) {
	_, srv := newScriptedServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/realtime?model=m"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	readJSON(t, c)
	writeText(t, c, map[string]any{"type": "session.update", "session": map[string]any{
		"audio": map[string]any{"input": map[string]any{"transcription": map[string]any{"model": "x"}}},
	}})
	readJSON(t, c)
	v := waitMessages(t, srv, "/v1/realtime", 1)
	if !v.TranscriptionSeen {
		t.Fatal("nested transcription key not flagged")
	}
}

func TestScriptedLiveCaptureAndCloseAnswer(t *testing.T) {
	_, srv := newScriptedServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/live/sessions"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	writeText(t, c, map[string]any{"type": "session.start", "session": map[string]any{
		"model": "gpt-live-1.1", "audio": map[string]any{"format": map[string]any{"type": "audio/pcmu", "rate": 8000}},
	}})
	if got := readJSON(t, c); got["type"] != "session.started" {
		t.Fatalf("first: %v", got)
	}
	audio := base64.StdEncoding.EncodeToString([]byte("abcd"))
	writeText(t, c, map[string]any{"type": "session.input_audio.append", "audio": audio})
	writeText(t, c, map[string]any{"type": "session.close", "event_id": "ch_close"})
	if got := readJSON(t, c); got["type"] != "session.closed" || got["reason"] != "close_requested" {
		t.Fatalf("close answer: %v", got)
	}
	v := waitMessages(t, srv, "/v1/live/sessions", 3)
	if v.Model != "gpt-live-1.1" || v.AudioAppends != 1 || v.AudioBytes != 4 {
		t.Fatalf("live view: %+v", v)
	}
}

// The default simulator answers a Live session.close with the documented
// session.closed and reason close_requested, so validation confirms its close.
func TestDefaultLiveAnswersCloseWithDocumentedReason(t *testing.T) {
	_, srv := newServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/live/sessions"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	writeText(t, c, map[string]any{"type": "session.start", "session": map[string]any{"model": "m"}})
	readJSON(t, c)
	writeText(t, c, map[string]any{"type": "session.close"})
	got := readJSON(t, c)
	if got["type"] != "session.closed" || got["reason"] != "close_requested" {
		t.Fatalf("close answer: %v", got)
	}
}

func TestScriptedPushDeliversEvent(t *testing.T) {
	_, srv := newScriptedServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/realtime?model=m"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	readJSON(t, c) // session.created
	v := waitConn(t, srv, "/v1/realtime")

	pushURL := srv.URL + "/_sim/connections/" + itoa(v.Index) + "/events"
	code, body := controlReq(t, http.MethodPost, pushURL, testKey, []byte(`{"type":"response.done","response":{"status":"completed"}}`))
	if code != http.StatusNoContent {
		t.Fatalf("push: %d %s", code, body)
	}
	got := readJSON(t, c)
	if got["type"] != "response.done" {
		t.Fatalf("pushed event: %v", got)
	}
}

func TestScriptedPushRejectsBadInput(t *testing.T) {
	_, srv := newScriptedServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/realtime?model=m"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	readJSON(t, c)
	v := waitConn(t, srv, "/v1/realtime")
	base := srv.URL + "/_sim/connections/"
	cases := []struct {
		name string
		url  string
		body string
		want int
	}{
		{"not json", base + itoa(v.Index) + "/events", `nope`, http.StatusBadRequest},
		{"no type", base + itoa(v.Index) + "/events", `{"a":1}`, http.StatusBadRequest},
		{"bad index", base + "abc/events", `{"type":"x"}`, http.StatusBadRequest},
		{"unknown index", base + "999999/events", `{"type":"x"}`, http.StatusNotFound},
		{"too large", base + itoa(v.Index) + "/events", `{"type":"x","p":"` + strings.Repeat("a", maxPushedEvent) + `"}`, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		code, _ := controlReq(t, http.MethodPost, tc.url, testKey, []byte(tc.body))
		if code != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, code, tc.want)
		}
	}
}

func TestScriptedDropClosesSocket(t *testing.T) {
	_, srv := newScriptedServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/realtime?model=m"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	readJSON(t, c)
	v := waitConn(t, srv, "/v1/realtime")

	code, _ := controlReq(t, http.MethodPost, srv.URL+"/_sim/connections/"+itoa(v.Index)+"/drop", testKey, nil)
	if code != http.StatusNoContent {
		t.Fatalf("drop: %d", code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); err == nil {
		t.Fatal("socket still readable after drop")
	}
	// The connection is no longer open, so a push is refused.
	code, _ = controlReq(t, http.MethodPost, srv.URL+"/_sim/connections/"+itoa(v.Index)+"/events", testKey, []byte(`{"type":"x"}`))
	if code != http.StatusConflict {
		t.Fatalf("push after drop: %d", code)
	}
	if got := waitClosed(t, srv, v.Index); got.Open {
		t.Fatal("view still reports open after drop")
	}
}

func waitClosed(t *testing.T, srv *httptest.Server, idx int) ConnectionView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, v := range listConns(t, srv) {
			if v.Index == idx && !v.Open {
				return v
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("connection %d never reported closed", idx)
	return ConnectionView{}
}

func TestScriptedResetKeepsOpenPrunesClosed(t *testing.T) {
	_, srv := newScriptedServer(t)
	open, _, err := dial(t, wsURL(srv, "/v1/realtime?model=m"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = open.CloseNow() }()
	readJSON(t, open)
	gone, _, err := dial(t, wsURL(srv, "/v1/realtime?model=m"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	readJSON(t, gone)
	_ = gone.CloseNow()
	waitClosed(t, srv, 2)

	code, _ := controlReq(t, http.MethodPut, srv.URL+"/_sim/reset", testKey, nil)
	if code != http.StatusNoContent {
		t.Fatalf("reset: %d", code)
	}
	views := listConns(t, srv)
	if len(views) != 1 || !views[0].Open {
		t.Fatalf("after reset: %+v", views)
	}
}

func TestScriptedSessionUpdatedPassesRealtimeCheck(t *testing.T) {
	// The echo must keep the requested audio formats, so the production adapter
	// accepts it. This is the same contract the default sim already meets.
	_, srv := newScriptedServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/realtime?model=m"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	readJSON(t, c)
	writeText(t, c, map[string]any{"type": "session.update", "session": map[string]any{
		"audio": map[string]any{"input": map[string]any{"format": map[string]any{"type": "audio/pcm", "rate": 24000}}, "output": map[string]any{"format": map[string]any{"type": "audio/pcm", "rate": 24000}}},
	}})
	got := readJSON(t, c)
	if got["type"] != "session.updated" {
		t.Fatalf("got %v", got)
	}
}

func TestScriptedCloseOnNonJSONStopsRead(t *testing.T) {
	_, srv := newScriptedServer(t)
	c, _, err := dial(t, wsURL(srv, "/v1/realtime?model=m"), authHeader(testKey))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.CloseNow() }()
	readJSON(t, c)
	if err := c.Write(context.Background(), websocket.MessageBinary, []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, srv, 1)
}

func TestHasKeyAndDecodedLen(t *testing.T) {
	if !hasKey([]byte(`{"a":{"b":[{"transcription":null}]}}`), "transcription") {
		t.Fatal("nested key missed")
	}
	if hasKey([]byte(`{"a":"transcription"}`), "transcription") {
		t.Fatal("value treated as key")
	}
	if hasKey([]byte(`not json`), "transcription") {
		t.Fatal("invalid json reported a key")
	}
	if got := decodedAudioLen([]byte(`{"audio":"` + base64.StdEncoding.EncodeToString([]byte("xyz")) + `"}`)); got != 3 {
		t.Fatalf("decoded length %d", got)
	}
	if got := decodedAudioLen([]byte(`{"audio":"!!!"}`)); got != 0 {
		t.Fatalf("bad base64 length %d", got)
	}
	if got := decodedAudioLen([]byte(`not json`)); got != 0 {
		t.Fatalf("bad json length %d", got)
	}
}

func TestNilLiveConnIsNoop(t *testing.T) {
	var c *liveConn
	c.setModel("m")
	c.record("x", []byte(`{}`))
	c.finish()
}

func TestCaptureBoundsTruncate(t *testing.T) {
	c := &liveConn{}
	for i := 0; i < maxCapturedMessages+2; i++ {
		c.record("x", []byte(`{"type":"x"}`))
	}
	v := c.view()
	if len(v.Messages) != maxCapturedMessages || !v.MessagesTruncated || v.EventCount != maxCapturedMessages+2 {
		t.Fatalf("messages=%d truncated=%v count=%d", len(v.Messages), v.MessagesTruncated, v.EventCount)
	}
}

func TestCaptureByteBoundTruncates(t *testing.T) {
	c := &liveConn{}
	big := []byte(`{"type":"x","p":"` + strings.Repeat("a", maxCapturedBytes) + `"}`)
	c.record("x", big)
	v := c.view()
	if len(v.Messages) != 0 || !v.MessagesTruncated {
		t.Fatalf("oversize message kept: %d truncated=%v", len(v.Messages), v.MessagesTruncated)
	}
}

func TestPushToClosedConnFails(t *testing.T) {
	c := &liveConn{closed: true}
	if err := c.push(context.Background(), []byte(`{}`)); err == nil {
		t.Fatal("push to closed conn succeeded")
	}
}

func TestContainsKeyWalksArrays(t *testing.T) {
	var v any
	_ = json.Unmarshal([]byte(`[1,[{"x":{"transcription":1}}]]`), &v)
	if !containsKey(v, "transcription") {
		t.Fatal("key inside array not found")
	}
	if containsKey(7, "transcription") {
		t.Fatal("scalar contains key")
	}
}

func readJSON(t *testing.T, c *websocket.Conn) map[string]any {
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
	return m
}

func itoa(i int) string { return strconv.Itoa(i) }

// TestScriptedWithControlSplitsKeys checks the two keys do different jobs. The
// provider key opens /v1 and is refused on /_sim; the control key is the
// reverse. A default simulator keeps one key for both, as before.
func TestScriptedWithControlSplitsKeys(t *testing.T) {
	const providerKey = "provider-key-0123456789abcdef"
	const controlKey = "control-key-0123456789abcdef0"
	sim, err := NewScriptedWithControl(providerKey, controlKey)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(sim.Handler())
	t.Cleanup(srv.Close)

	if code, _ := controlReq(t, http.MethodGet, srv.URL+"/_sim/connections", providerKey, nil); code != http.StatusUnauthorized {
		t.Fatalf("provider key on /_sim/connections = %d, want 401", code)
	}
	if code, _ := controlReq(t, http.MethodGet, srv.URL+"/_sim/observations", providerKey, nil); code != http.StatusUnauthorized {
		t.Fatalf("provider key on /_sim/observations = %d, want 401", code)
	}
	if code, _ := controlReq(t, http.MethodPut, srv.URL+"/_sim/reset", providerKey, nil); code != http.StatusUnauthorized {
		t.Fatalf("provider key on /_sim/reset = %d, want 401", code)
	}
	if code, _ := controlReq(t, http.MethodGet, srv.URL+"/_sim/connections", controlKey, nil); code != http.StatusOK {
		t.Fatalf("control key on /_sim/connections = %d, want 200", code)
	}
	if code, _ := controlReq(t, http.MethodGet, srv.URL+"/_sim/observations", controlKey, nil); code != http.StatusOK {
		t.Fatalf("control key on /_sim/observations = %d, want 200", code)
	}
	if code, _ := controlReq(t, http.MethodPut, srv.URL+"/_sim/reset", controlKey, nil); code != http.StatusNoContent {
		t.Fatalf("control key on /_sim/reset = %d, want 204", code)
	}
}

func TestNewScriptedWithControlRefusesBadKeys(t *testing.T) {
	const providerKey = "provider-key-0123456789abcdef"
	if _, err := NewScriptedWithControl(providerKey, "short"); err == nil {
		t.Fatal("short control key accepted")
	}
	if _, err := NewScriptedWithControl(providerKey, providerKey); err == nil {
		t.Fatal("control key equal to the provider key accepted")
	}
	if _, err := NewScriptedWithControl("short", "control-key-0123456789abcdef0"); err == nil {
		t.Fatal("short provider key accepted")
	}
}
