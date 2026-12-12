package voicecall_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/realtime/livews"
	"github.com/CallHarborMCP/callharbor/internal/realtime/realtimews"
	"github.com/CallHarborMCP/callharbor/internal/voice"
)

// SIMULATED model decisions. The fakes below script the voice model's task
// report and response.done events. They are not model recognition of a
// voicemail: the test checks what the engine does with a model's report, and
// nothing here shows that a real callee was a voicemail.

// dxVoicemailRealtime is a scripted realtime_ws provider for the voicemail
// cases. On the caller's first loud frame it streams one agent reply, then
// emits the model's own report_task_outcome call and its response.done.
// responseStatus sets the status the response.done carries.
type dxVoicemailRealtime struct {
	t              *testing.T
	reportArgs     string
	responseStatus string
	// reply is the agent audio streamed before the report, in order.
	reply [][]byte
	// closed receives one value when the connection handler returns.
	closed chan struct{}
	// reported receives one value after the report and response.done are sent.
	reported chan struct{}
	// acked receives the call id of each function_call_output the engine sends.
	acked chan string
	// quietCh is signalled once the report and response.done are sent, so the
	// harness can stop the caller's tone. It is optional (nil means no signal).
	quietCh chan struct{}
	// streamAgent keeps the agent streaming audio deltas after the report, one
	// per caller frame, so agent audio is still in flight when a stop fires.
	streamAgent bool
}

const dxVMResp = "resp_vm_dx"

func (p *dxVoicemailRealtime) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer p.signalClosed()
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	ctx := r.Context()
	var wmu sync.Mutex
	send := func(v map[string]any) {
		b, _ := json.Marshal(v)
		wmu.Lock()
		defer wmu.Unlock()
		_ = c.Write(ctx, websocket.MessageText, b)
	}
	send(map[string]any{"type": "session.created", "event_id": "evt_created", "session": map[string]any{"id": "sess_vm", "type": "realtime"}})
	heard := false
	for {
		_, raw, err := c.Read(ctx)
		if err != nil {
			return
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			p.t.Errorf("provider got invalid JSON: %v", err)
			return
		}
		switch m["type"] {
		case "session.update":
			send(map[string]any{"type": "session.updated", "event_id": "evt_updated", "session": map[string]any{
				"id": "sess_vm", "type": "realtime", "audio": m["session"].(map[string]any)["audio"]}})
		case "input_audio_buffer.append":
			audioB64, _ := m["audio"].(string)
			frame, err := base64.StdEncoding.DecodeString(audioB64)
			if err != nil {
				p.t.Errorf("provider got bad base64: %v", err)
				return
			}
			if heard || !dxLoud(frame) {
				continue
			}
			heard = true
			for _, ch := range p.reply {
				send(map[string]any{"type": "response.output_audio.delta", "event_id": "evt_vm_a", "response_id": dxVMResp,
					"item_id": "item_vm", "output_index": 0, "content_index": 0,
					"delta": base64.StdEncoding.EncodeToString(ch)})
			}
			send(map[string]any{"type": "response.function_call_arguments.done", "event_id": "evt_vm_fc",
				"response_id": dxVMResp, "item_id": "fc_vm", "output_index": 0,
				"call_id": "call_vm", "name": "report_task_outcome", "arguments": p.reportArgs})
			send(map[string]any{"type": "response.done", "event_id": "evt_vm_d", "response": map[string]any{
				"id": dxVMResp, "status": p.responseStatus, "output": []any{}}})
			if p.streamAgent {
				// Agent audio keeps arriving on the socket after the report, so the
				// downlink is reading when a stop fires.
				go func() {
					t := time.NewTicker(time.Millisecond)
					defer t.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-t.C:
							send(map[string]any{"type": "response.output_audio.delta", "event_id": "evt_vm_s", "response_id": dxVMResp,
								"item_id": "item_vm", "output_index": 0, "content_index": 0,
								"delta": base64.StdEncoding.EncodeToString(p.reply[0])})
						}
					}
				}()
			}
			select {
			case p.reported <- struct{}{}:
			default:
			}
			if p.quietCh != nil {
				select {
				case p.quietCh <- struct{}{}:
				default:
				}
			}
		case "conversation.item.create":
			if item, ok := m["item"].(map[string]any); ok && item["type"] == "function_call_output" {
				if id, ok := item["call_id"].(string); ok {
					select {
					case p.acked <- id:
					default:
					}
				}
			}
		}
	}
}

func (p *dxVoicemailRealtime) signalClosed() {
	if p.closed != nil {
		select {
		case p.closed <- struct{}{}:
		default:
		}
	}
}

// dxVMArgs is a usable voicemail report, as the model would send it. The
// report's reason is the only field the engine reads for the hangup decision.
const dxVMArgs = `{"outcome":"failed","reason":"voicemail","criteria":[],"constraints":[],"evidence_quotes":["leave a message after the tone"]}`

// dxVMRun starts a realtime_ws voicemail run with the given scripted provider
// and returns its stream, result channel and bounding context.
// silence is the caller-silence timeout for the run. A test whose media window
// is longer than the default must pass a larger value, so the silence watchdog
// cannot end the run while the test is still advancing the clock.
func dxVMRun(t *testing.T, prov *dxVoicemailRealtime, silence time.Duration) (<-chan error, context.Context, *dxClock, func()) {
	t.Helper()
	srv := httptest.NewServer(prov)
	t.Cleanup(srv.Close)
	endpoint := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/realtime"
	clk := newDxClock()
	s, errs, ctx, stop := dxStart(t, func(ctx context.Context) (realtime.Session, error) {
		return realtimews.Connect(ctx, realtimews.Config{Endpoint: endpoint, APIKey: "sk-test", Model: "gpt-realtime-2.1", Voice: "marin", Instructions: "Test.", Format: dxLeg})
	}, realtime.RealtimeCapabilities, clk, silence)
	// The caller talks until the model has reported. After the report the caller
	// is quiet, so the only thing that can end the run is the voicemail end
	// itself. Caller speech after a confirmed report would cancel the end (see
	// the caller-speech rule in internal/voice/voicemail.go), which is a
	// different behaviour and is tested separately.
	feed := startDxFeeder(t, ctx, s, dxFeedPace, dxTone())
	// The provider's report is observed through prov.reported by the tests that
	// need it. This goroutine waits on the same signal through a separate hook,
	// so both can run without competing for one value.
	var mu sync.Mutex
	var quiet *dxFeeder
	go func() {
		select {
		case <-prov.quietCh:
		case <-ctx.Done():
			return
		}
		feed.stop()
		mu.Lock()
		quiet = startDxFeeder(t, ctx, s, dxFeedPace, dxSilence())
		mu.Unlock()
	}()
	return errs, ctx, clk, func() {
		feed.stop()
		mu.Lock()
		q := quiet
		mu.Unlock()
		if q != nil {
			q.stop()
		}
		stop()
	}
}

// awaitVoicemailRun advances the media clock while waiting, so the engine's
// timers run, and returns the run's error once it ends.
func awaitVoicemailRun(t *testing.T, clk *dxClock, errs <-chan error, ctx context.Context) error {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case err := <-errs:
			return err
		case <-ctx.Done():
			t.Fatal("voicemail run did not end")
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("voicemail run did not end within the test bound")
		}
		clk.advance(dxFeedPace)
		time.Sleep(time.Millisecond)
	}
}

// SIMULATED: on realtime_ws, a completed response carrying the model's voicemail
// report ends the run with voice.ErrVoicemailReported, and the report is acked.
func TestDuplexRealtimeVoicemailReportEndsRun(t *testing.T) {
	prov := &dxVoicemailRealtime{t: t, reportArgs: dxVMArgs, responseStatus: "completed",
		reply: dxChunks(3, 1), closed: make(chan struct{}, 1), reported: make(chan struct{}, 1), acked: make(chan string, 4), quietCh: make(chan struct{}, 1)}
	errs, ctx, clk, cleanup := dxVMRun(t, prov, dxSilenceTimeout)
	defer cleanup()

	err := awaitVoicemailRun(t, clk, errs, ctx)
	if !errors.Is(err, voice.ErrVoicemailReported) {
		t.Fatalf("run returned %v, want voice.ErrVoicemailReported", err)
	}
	select {
	case id := <-prov.acked:
		if id != "call_vm" {
			t.Fatalf("acked call %q, want call_vm", id)
		}
	case <-ctx.Done():
		t.Fatal("report was never acknowledged")
	}
}

// SIMULATED regression, realtime_ws socket level. The agent keeps streaming audio
// after a completed voicemail report. The drain cap then fires while that audio
// is still arriving, so the stop cancels the read with audio in flight. The
// socket fails as the read is cancelled, and that closed-connection error is
// the stop's own doing, not a provider failure. The run must end as voicemail.
// Before the fix this was recorded as media failure about 6 times in 60 runs.
func TestDuplexRealtimeVoicemailStopWithAudioInFlightEndsAsVoicemail(t *testing.T) {
	prov := &dxVoicemailRealtime{t: t, reportArgs: dxVMArgs, responseStatus: "completed",
		reply: dxChunks(1, 3), closed: make(chan struct{}, 1), reported: make(chan struct{}, 1), acked: make(chan string, 4), quietCh: make(chan struct{}, 1),
		streamAgent: true}
	// The silence timeout is far above the drain window, so only the voicemail
	// stop can end the run. The caller goes quiet after the report, so with the
	// default timeout the silence watchdog could fire first and mask the result.
	errs, ctx, clk, cleanup := dxVMRun(t, prov, 60*time.Second)
	defer cleanup()

	err := awaitVoicemailRun(t, clk, errs, ctx)
	if !errors.Is(err, voice.ErrVoicemailReported) {
		t.Fatalf("run returned %v with agent audio in flight, want voice.ErrVoicemailReported", err)
	}
}

// SIMULATED: a cancelled response with a voicemail report does not end the
// run. The model's response was not completed, so the report is not confirmed.
func TestDuplexRealtimeVoicemailCancelledResponseDoesNotEnd(t *testing.T) {
	prov := &dxVoicemailRealtime{t: t, reportArgs: dxVMArgs, responseStatus: "cancelled",
		reply: dxChunks(1, 2), closed: make(chan struct{}, 1), reported: make(chan struct{}, 1), acked: make(chan string, 4), quietCh: make(chan struct{}, 1)}
	// The silence timeout is far above the 3.5 s media window, so the caller's
	// speech-end edge (real-time hangover) cannot start the silence watchdog
	// during the window. The test's question is only whether the voicemail end
	// fires, not whether silence does.
	errs, ctx, clk, cleanup := dxVMRun(t, prov, 30*time.Second)
	defer cleanup()

	// Wait until the report has been sent, then give the engine a bounded
	// chance to (wrongly) end the run before the test stops the feed.
	select {
	case <-prov.reported:
	case <-ctx.Done():
		t.Fatal("provider never sent the report")
	}
	// Advance media time past the 2 s grace plus margin, to 3.5 s in total. Steps
	// are spaced in real time so the watcher observes each one.
	const window = 3500 * time.Millisecond
	for moved := time.Duration(0); moved < window; moved += dxFeedPace {
		clk.advance(dxFeedPace)
		time.Sleep(2 * time.Millisecond)
	}
	select {
	case err := <-errs:
		t.Fatalf("run ended with %v after a cancelled response, want it to continue", err)
	default:
	}
	cleanup()
	if err := <-errs; errors.Is(err, voice.ErrVoicemailReported) {
		t.Fatal("cancelled response still ended the run as voicemail")
	}
}

// SIMULATED: a live_ws session never ends early on a voicemail report, because
// its engine capability is unavailable. The scripted provider cannot produce a
// task report on live_ws, so this test checks the capability and that a
// Live session with no report keeps running until the caller's silence ends it.
func TestDuplexLiveNeverEndsEarlyAsVoicemail(t *testing.T) {
	if realtime.LiveCapabilities.VoicemailEndCall != realtime.Unavailable {
		t.Fatal("live_ws must not claim a native voicemail end")
	}
	prov := &dxLive{
		t:       t,
		closeEv: make(chan struct{}, 1),
		turnEnd: make(chan int, 4),
		speech:  make(chan time.Time, 4),
	}
	srv := httptest.NewServer(prov)
	t.Cleanup(srv.Close)
	endpoint := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/live/sessions"

	clk := newDxClock()
	s, errs, ctx, _ := dxStart(t, func(ctx context.Context) (realtime.Session, error) {
		return livews.Connect(ctx, livews.Config{Endpoint: endpoint, APIKey: "sk-test", Model: "gpt-live-1.1", Voice: "marin", Instructions: "Test.", Format: dxLeg})
	}, realtime.LiveCapabilities, clk, dxSilenceTimeout)
	feed := startDxFeeder(t, ctx, s, dxFeedPace, dxSilence())
	err := awaitSilenceRun(t, clk, errs, ctx)
	feed.stop()
	if errors.Is(err, voice.ErrVoicemailReported) {
		t.Fatal("live_ws ended as voicemail with no voicemail report")
	}
	if !errors.Is(err, voice.ErrCallerSilence) {
		t.Fatalf("run returned %v, want voice.ErrCallerSilence", err)
	}
}
