package livews

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/recording"
)

func upstream(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "upstream", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestUpstreamServerEventsParse(t *testing.T) {
	ev, err := ParseServerEvent(upstream(t, "session.input_transcript.delta"))
	if err != nil || ev.Kind != realtime.EventCallerTranscriptDelta || ev.Text != "A table for two at seven, please." || !ev.HasTiming || ev.StartMS != 1600 || ev.EndMS != 3400 || ev.EventID != "evt_input_transcript_001" {
		t.Fatalf("%+v %v", ev, err)
	}
	ev, err = ParseServerEvent(upstream(t, "session.output_transcript.delta"))
	if err != nil || ev.Kind != realtime.EventAgentTranscriptDelta || ev.StartMS != 5400 || ev.EndMS != 7200 {
		t.Fatalf("%+v %v", ev, err)
	}
	ev, err = ParseServerEvent(upstream(t, "session.output_audio.delta"))
	if err != nil || ev.Kind != realtime.EventAudio || len(ev.Audio) != 16 {
		t.Fatalf("%+v %v", ev, err)
	}
	ev, err = ParseServerEvent(upstream(t, "session.usage.updated"))
	if err != nil || ev.Kind != realtime.EventUsage || ev.UsageSeconds != 32 {
		t.Fatalf("%+v %v", ev, err)
	}
	ev, err = ParseServerEvent(upstream(t, "session.delegation.created"))
	if err != nil || ev.Kind != realtime.EventDelegation || ev.DelegationID != "del_abc123" {
		t.Fatalf("%+v %v", ev, err)
	}
	ev, err = ParseServerEvent(upstream(t, "session.closed"))
	if err != nil || ev.Kind != realtime.EventClosed || ev.CloseReason != "close_requested" || ev.UsageSeconds != 45 {
		t.Fatalf("%+v %v", ev, err)
	}
	ev, err = ParseServerEvent(upstream(t, "error"))
	if err != nil || ev.Kind != realtime.EventError || ev.ErrCode != "unknown_parameter" {
		t.Fatalf("%+v %v", ev, err)
	}
	ev, err = ParseServerEvent([]byte(`{"type":"error","event_id":"e","error":{"type":"server_error","code":null,"message":"x"}}`))
	if err != nil || ev.ErrCode != "" {
		t.Fatalf("null error code (documented in live-conversations) must parse: %+v %v", ev, err)
	}
	ev, err = ParseServerEvent([]byte(`{"type":"future.live.event","marker":42}`))
	if err != nil || ev.Kind != realtime.EventIgnored {
		t.Fatalf("unknown future events must be tolerated: %+v %v", ev, err)
	}
	ev, err = ParseServerEvent([]byte(`{"type":"session.usage.updated","event_id":"u","usage":{"seconds":32.5}}`))
	if err != nil || ev.UsageSeconds != 32.5 {
		t.Fatalf("fractional seconds (python SDK type) must parse: %+v %v", ev, err)
	}
}

func TestSessionStartMatchesUpstreamShape(t *testing.T) {
	b, err := SessionStart(Config{Model: "gpt-live-1.1", Voice: "marin", Instructions: "Help the caller plan a restaurant reservation. Confirm details before booking.", Format: audio.Format{Encoding: audio.L16, SampleRate: 24000, LittleEndian: true}})
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	_ = json.Unmarshal(b, &got)
	_ = json.Unmarshal(upstream(t, "session.start"), &want)
	delete(got, "event_id")
	delete(want, "event_id")
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Fatalf("session.start\n got %s\nwant %s", g, w)
	}
	b, _ = SessionStart(Config{Model: "m", Format: audio.Format{Encoding: audio.PCMU, SampleRate: 8000}})
	if !strings.Contains(string(b), `"format":{"rate":8000,"type":"audio/pcmu"}`) {
		t.Fatalf("pcmu %s", b)
	}
	if _, err := SessionStart(Config{Format: audio.Format{Encoding: audio.PCMU, SampleRate: 8000}}); err == nil {
		t.Fatal("missing model accepted")
	}
	for _, f := range []audio.Format{{Encoding: audio.L16, SampleRate: 8000, LittleEndian: true}, {Encoding: audio.L16, SampleRate: 24000}, {Encoding: "OPUS", SampleRate: 48000}} {
		if _, err := SessionStart(Config{Model: "m", Format: f}); !errors.Is(err, realtime.ErrCapability) {
			t.Errorf("%v accepted: %v", f, err)
		}
	}
}

// event_id and delegation.id accept exactly realtime.MaxProviderID bytes and
// reject one more with ErrProtocol.
func TestProviderIDBoundPerField(t *testing.T) {
	fields := map[string]string{
		"event_id":      `{"type":"session.usage.updated","event_id":%q,"usage":{"seconds":1}}`,
		"delegation.id": `{"type":"session.delegation.created","event_id":"e","delegation":{"id":%q,"type":"delegation","target":"client"}}`,
	}
	for name, tmpl := range fields {
		t.Run(name, func(t *testing.T) {
			ok := strings.Repeat("a", realtime.MaxProviderID)
			if _, err := ParseServerEvent([]byte(fmt.Sprintf(tmpl, ok))); err != nil {
				t.Fatalf("%d-byte %s rejected: %v", len(ok), name, err)
			}
			long := strings.Repeat("a", realtime.MaxProviderID+1)
			if _, err := ParseServerEvent([]byte(fmt.Sprintf(tmpl, long))); !errors.Is(err, realtime.ErrProtocol) {
				t.Fatalf("%d-byte %s: got %v, want ErrProtocol", len(long), name, err)
			}
		})
	}
}

func TestServerEventsNegative(t *testing.T) {
	cases := map[string]string{
		"no type":               `{"event_id":"x"}`,
		"audio not base64":      `{"type":"session.output_audio.delta","delta":"**"}`,
		"audio missing":         `{"type":"session.output_audio.delta"}`,
		"transcript no timing":  `{"type":"session.input_transcript.delta","event_id":"e","delta":"hi"}`,
		"transcript no id":      `{"type":"session.output_transcript.delta","delta":"hi","start_ms":1,"end_ms":2}`,
		"reversed timing":       `{"type":"session.input_transcript.delta","event_id":"e","delta":"hi","start_ms":5,"end_ms":2}`,
		"usage missing":         `{"type":"session.usage.updated","event_id":"e"}`,
		"delegation no id":      `{"type":"session.delegation.created","event_id":"e","delegation":{}}`,
		"delegation no target":  `{"type":"session.delegation.created","event_id":"e","delegation":{"id":"d"}}`,
		"delegation responses":  `{"type":"session.delegation.created","event_id":"e","delegation":{"id":"d","type":"delegation","target":"responses"}}`,
		"delegation decisions":  `{"type":"session.delegation.created","event_id":"e","delegation":{"id":"d","type":"delegation","target":"decisions"}}`,
		"realtime audio":        `{"type":"response.output_audio.delta","response_id":"r","item_id":"i","delta":"AAA="}`,
		"realtime created":      `{"type":"session.created","session":{"id":"s"}}`,
		"realtime truncated":    `{"type":"conversation.item.truncated","item_id":"i","audio_end_ms":1}`,
		"realtime speech start": `{"type":"input_audio_buffer.speech_started","event_id":"e","audio_start_ms":1,"item_id":"i"}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseServerEvent([]byte(raw)); !errors.Is(err, realtime.ErrProtocol) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

// fakeLive is an independent emulator of the documented GPT-Live primary
// WebSocket startup and close: client-first session.start, no audio accepted
// before session.started, session.close answered with session.closed.
type fakeLive struct {
	mu         sync.Mutex
	got        []map[string]any
	path       string
	query      string
	started    func(start map[string]any) []byte
	afterStart []string
}

func (f *fakeLive) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.path, f.query = r.URL.Path, r.URL.RawQuery
		f.mu.Unlock()
		if r.URL.RawQuery != "" {
			http.Error(w, "no query parameters", http.StatusBadRequest)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		ctx := r.Context()
		started := false
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(b, &m) != nil {
				return
			}
			f.mu.Lock()
			f.got = append(f.got, m)
			f.mu.Unlock()
			switch m["type"] {
			case "session.start":
				s, _ := m["session"].(map[string]any)
				if started || s == nil || s["model"] == nil {
					_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"error","event_id":"e","error":{"type":"invalid_request_error","code":"invalid_session_start","message":"bad start"}}`))
					continue
				}
				started = true
				var out []byte
				if f.started != nil {
					out = f.started(m)
				} else {
					s["id"], s["status"] = "live_test", "active"
					out, _ = json.Marshal(map[string]any{"type": "session.started", "event_id": "evt_started", "client_event_id": m["event_id"], "session": s})
				}
				_ = c.Write(ctx, websocket.MessageText, out)
				for _, ev := range f.afterStart {
					_ = c.Write(ctx, websocket.MessageText, []byte(ev))
				}
			case "session.input_audio.append":
				if !started {
					_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"error","event_id":"e","error":{"type":"invalid_request_error","code":"session_not_started","message":"audio before start"}}`))
				}
			case "session.commentary.append":
				b, _ := json.Marshal(map[string]any{"type": "session.commentary.appended", "event_id": "evt_c", "client_event_id": m["event_id"], "start_ms": 1, "end_ms": 2})
				_ = c.Write(ctx, websocket.MessageText, b)
			case "session.thinking.append":
				b, _ := json.Marshal(map[string]any{"type": "session.thinking.appended", "event_id": "evt_t", "client_event_id": m["event_id"], "start_ms": 1, "end_ms": 2})
				_ = c.Write(ctx, websocket.MessageText, b)
			case "session.close":
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"session.closed","event_id":"evt_closed","reason":"close_requested","usage":{"seconds":12}}`))
			}
		}
	}
}

func startFake(t *testing.T, f *fakeLive) string {
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/live/sessions"
}

func cfg(ep string) Config {
	return Config{Endpoint: ep, APIKey: "sk-test", Model: "gpt-live-1.1", Voice: "marin", Instructions: "Book a table.", Format: audio.Format{Encoding: audio.PCMU, SampleRate: 8000}}
}

func TestSessionLifecycleAndTwoPartyTranscript(t *testing.T) {
	pcmu := base64.StdEncoding.EncodeToString(make([]byte, 160))
	f := &fakeLive{afterStart: []string{
		`{"type":"session.output_audio.delta","delta":"` + pcmu + `"}`,
		`{"type":"session.output_transcript.delta","event_id":"o1","delta":"Hello, this is the reservation assistant.","start_ms":0,"end_ms":2100}`,
		`{"type":"session.input_transcript.delta","event_id":"i1","delta":"Hi, I need a table.","start_ms":1800,"end_ms":3000}`,
		`{"type":"session.delegation.created","event_id":"d1","offset_ms":3100,"delegation":{"id":"del_1","type":"delegation","target":"client"}}`,
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Connect(ctx, cfg(startFake(t, f)))
	if err != nil {
		t.Fatal(err)
	}
	if f.path != "/v1/live/sessions" || f.query != "" || s.SessionID != "live_test" {
		t.Fatalf("path=%q query=%q id=%q", f.path, f.query, s.SessionID)
	}
	if err := s.AppendAudio(ctx, make([]byte, 160)); err != nil {
		t.Fatal(err)
	}
	var entries []recording.Entry
	for i := 0; i < 4; i++ {
		ev, err := s.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		switch ev.Kind {
		case realtime.EventAudio:
			if len(ev.Audio) != 160 || ev.HasTiming {
				t.Fatalf("%+v", ev)
			}
		case realtime.EventCallerTranscriptDelta:
			entries = append(entries, recording.CallerEntry(ev.Text, true, []string{ev.EventID}, ev.HasTiming, ev.StartMS, ev.EndMS))
		case realtime.EventAgentTranscriptDelta:
			p := audio.ItemPlayout{Sent: 20 * time.Millisecond, Confirmed: 20 * time.Millisecond, Estimated: 20 * time.Millisecond}
			e, err := recording.AgentEntry(ev.Text, []string{ev.EventID}, p)
			if err != nil {
				t.Fatal(err)
			}
			entries = append(entries, e)
		case realtime.EventDelegation:
			if err := s.DeclineDelegation(ctx, ev.DelegationID); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("unexpected %+v", ev)
		}
	}
	if err := recording.Complete(entries); err != nil {
		t.Fatalf("live_ws two-party transcript incomplete: %v", err)
	}
	if entries[1].Fidelity != recording.FidelityASR || !entries[1].HasProviderTiming {
		t.Fatalf("%+v", entries[1])
	}
	ev, err := s.Next(ctx) // commentary ack is ignored, not a failure
	if err != nil || ev.Kind != realtime.EventIgnored {
		t.Fatalf("%+v %v", ev, err)
	}
	closed, err := s.CloseGracefully(ctx)
	if err != nil || closed.UsageSeconds != 12 {
		t.Fatalf("%+v %v", closed, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.got[0]["type"] != "session.start" {
		t.Fatalf("first client event %v", f.got[0]["type"])
	}
	for _, m := range f.got {
		if m["type"] == "session.commentary.append" && m["delegation_id"] != "del_1" {
			t.Fatalf("%v", m)
		}
		if m["type"] == "response.create" || m["type"] == "session.update" {
			t.Fatalf("no backend/response delegation allowed: %v", m)
		}
	}
	if err := realtime.LiveCapabilities.Check(realtime.Requirements{Format: audio.Format{Encoding: audio.PCMU, SampleRate: 8000}, TwoPartyTranscript: true}); err != nil {
		t.Fatal(err)
	}
}

func TestConnectFailsClosed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	mut := func(change func(s map[string]any)) func(m map[string]any) []byte {
		return func(m map[string]any) []byte {
			s := m["session"].(map[string]any)
			s["id"] = "live_x"
			change(s)
			b, _ := json.Marshal(map[string]any{"type": "session.started", "session": s})
			return b
		}
	}
	cases := map[string]struct {
		started func(m map[string]any) []byte
		want    error
	}{
		"model alias rewritten": {mut(func(s map[string]any) { s["model"] = "other-model" }), realtime.ErrCapability},
		"format changed": {mut(func(s map[string]any) {
			s["audio"] = map[string]any{"format": map[string]any{"type": "audio/pcm", "rate": 24000}}
		}), realtime.ErrCapability},
		"responses delegation":  {mut(func(s map[string]any) { s["delegation"] = map[string]any{"type": "responses"} }), realtime.ErrCapability},
		"decisions delegation":  {mut(func(s map[string]any) { s["delegation"] = map[string]any{"type": "decisions"} }), realtime.ErrCapability},
		"empty delegation type": {mut(func(s map[string]any) { s["delegation"] = map[string]any{} }), realtime.ErrCapability},
		"delegation not object": {mut(func(s map[string]any) { s["delegation"] = "client" }), realtime.ErrCapability},
		"paid triggers":         {mut(func(s map[string]any) { s["triggers"] = []any{map[string]any{"type": "decisions"}} }), realtime.ErrCapability},
		"model missing":         {mut(func(s map[string]any) { delete(s, "model") }), realtime.ErrProtocol},
		"audio format missing":  {mut(func(s map[string]any) { delete(s, "audio") }), realtime.ErrCapability},
		"realtime server reply": {func(map[string]any) []byte { return []byte(`{"type":"session.created","session":{"id":"sess"}}`) }, realtime.ErrProtocol},
		"no session id":         {func(map[string]any) []byte { return []byte(`{"type":"session.started","session":{}}`) }, realtime.ErrProtocol},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Connect(ctx, cfg(startFake(t, &fakeLive{started: tc.started})))
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v", err)
			}
		})
	}
	// Absent or null delegation selects the application, which is client.
	// The upstream session.started fixture is the verbatim shape with a
	// pcm 24 kHz format, so the config matches it.
	t.Run("client delegation accepted when absent or null", func(t *testing.T) {
		for name, deleg := range map[string]func(s map[string]any){
			"absent": func(s map[string]any) { delete(s, "delegation") },
			"null":   func(s map[string]any) { s["delegation"] = nil },
		} {
			s, err := Connect(ctx, cfg(startFake(t, &fakeLive{started: mut(deleg)})))
			if err != nil {
				t.Fatalf("%s delegation rejected: %v", name, err)
			}
			_ = s.Close()
		}
	})
	t.Run("upstream session.started", func(t *testing.T) {
		fixture := upstream(t, "session.started")
		f := &fakeLive{started: func(map[string]any) []byte { return fixture }}
		c := cfg(startFake(t, f))
		c.Format = audio.Format{Encoding: audio.L16, SampleRate: 24000, LittleEndian: true}
		s, err := Connect(ctx, c)
		if err != nil {
			t.Fatalf("upstream session.started rejected: %v", err)
		}
		_ = s.Close()
	})
	t.Run("closed before start", func(t *testing.T) {
		f := &fakeLive{started: func(map[string]any) []byte { return []byte(`{"type":"session.closed","reason":"content"}`) }}
		if _, err := Connect(ctx, cfg(startFake(t, f))); err == nil || !strings.Contains(err.Error(), "before startup") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("error at start", func(t *testing.T) {
		f := &fakeLive{started: func(map[string]any) []byte {
			return []byte(`{"type":"error","event_id":"e","error":{"type":"invalid_request_error","code":"model_not_found","message":"no"}}`)
		}}
		if _, err := Connect(ctx, cfg(startFake(t, f))); err == nil || !strings.Contains(err.Error(), "model_not_found") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("query on endpoint", func(t *testing.T) {
		if _, err := Connect(ctx, cfg("wss://api.example/v1/live/sessions?model=gpt-live-1.1")); err == nil {
			t.Fatal("accepted model query")
		}
	})
	t.Run("realtime emulator is not live", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = c.CloseNow() }()
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.created","event_id":"e","session":{"id":"sess_1"}}`))
			_, _, _ = c.Read(r.Context())
		}))
		defer srv.Close()
		if _, err := Connect(ctx, cfg("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/live/sessions")); !errors.Is(err, realtime.ErrProtocol) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestCloseWithoutClosedIsUnconfirmed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_, _, _ = c.Read(r.Context())
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.started","session":{"id":"live_1","model":"gpt-live-1.1","audio":{"format":{"type":"audio/pcmu","rate":8000}}}}`))
		_, _, _ = c.Read(r.Context())
		_ = c.Close(websocket.StatusGoingAway, "")
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Connect(ctx, cfg("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/live/sessions"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseGracefully(ctx); err == nil || !strings.Contains(err.Error(), "usage unconfirmed") {
		t.Fatalf("got %v", err)
	}
}

// A server event that the Live parser rejects, sent in reply to session.close,
// makes CloseGracefully fail while the server keeps its side open. Only the
// client's abort can end the connection, so the server must observe the client
// dropping the socket.
func TestCloseGracefullyProtocolErrorClosesSocket(t *testing.T) {
	clientGone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_, _, _ = c.Read(r.Context())
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.started","session":{"id":"live_1","model":"gpt-live-1.1","audio":{"format":{"type":"audio/pcmu","rate":8000}}}}`))
		_, _, _ = c.Read(r.Context()) // session.close
		// A Realtime-only event on a Live session: ParseServerEvent rejects it.
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"session.created","event_id":"evt_bad"}`))
		_, _, _ = c.Read(r.Context()) // returns when the client drops the socket
		close(clientGone)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Connect(ctx, cfg("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/live/sessions"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseGracefully(ctx); err == nil || !strings.Contains(err.Error(), "usage unconfirmed") {
		t.Fatalf("got %v", err)
	}
	select {
	case <-clientGone:
	case <-time.After(5 * time.Second):
		t.Fatal("client left the socket open after a failed graceful close")
	}
}

func TestNotReadyGuards(t *testing.T) {
	var s Session
	ctx := context.Background()
	if err := s.AppendAudio(ctx, make([]byte, 160)); !errors.Is(err, realtime.ErrNotReady) {
		t.Fatal(err)
	}
	if err := s.DeclineDelegation(ctx, "d"); !errors.Is(err, realtime.ErrNotReady) {
		t.Fatal(err)
	}
	if err := s.NoteInterruption(ctx); !errors.Is(err, realtime.ErrNotReady) {
		t.Fatal(err)
	}
}

// TestNoteInterruptionShape checks the session.thinking.append frame against the
// documented schema: delegation_id is present and null, content is a constant
// application note, event_id is unique per note, and the ack is ignored.
func TestNoteInterruptionShape(t *testing.T) {
	f := &fakeLive{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Connect(ctx, cfg(startFake(t, f)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for i := 0; i < 2; i++ {
		if err := s.NoteInterruption(ctx); err != nil {
			t.Fatal(err)
		}
		ev, err := s.Next(ctx)
		if err != nil || ev.Kind != realtime.EventIgnored {
			t.Fatalf("ack %d: %+v %v, want ignored", i, ev, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var notes []map[string]any
	for _, m := range f.got {
		if m["type"] == "session.thinking.append" {
			notes = append(notes, m)
		}
	}
	if len(notes) != 2 {
		t.Fatalf("got %d thinking appends, want 2", len(notes))
	}
	ids := map[string]bool{}
	for _, m := range notes {
		if len(m) != 4 {
			t.Fatalf("unexpected keys in %v", m)
		}
		if d, ok := m["delegation_id"]; !ok || d != nil {
			t.Fatalf("delegation_id = %v (present %v), want null", d, ok)
		}
		if c, _ := m["content"].(string); c == "" || !strings.Contains(c, "interrupted") {
			t.Fatalf("content = %q", c)
		}
		id, _ := m["event_id"].(string)
		if id == "" || ids[id] {
			t.Fatalf("event_id %q is empty or repeated", id)
		}
		ids[id] = true
	}
}
