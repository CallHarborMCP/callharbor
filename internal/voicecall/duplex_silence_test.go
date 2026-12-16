package voicecall_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/realtime/livews"
	"github.com/CallHarborMCP/callharbor/internal/realtime/realtimews"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
	"github.com/CallHarborMCP/callharbor/internal/voice"
)

// dxSilenceTimeout is the caller-silence bound for (j). It is small so the
// test is quick, and the test drives it on the shared media clock, not wall time.
const dxSilenceTimeout = 2 * time.Second

// awaitSilenceRun waits for the engine to return on the caller-silence path. It
// advances the media clock in steps so the watchdog's ticker observes the deadline.
func awaitSilenceRun(t *testing.T, clk *dxClock, errs <-chan error, ctx context.Context) error {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case err := <-errs:
			return err
		case <-ctx.Done():
			t.Fatal("engine did not end on caller silence")
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("engine did not end on caller silence within the test bound")
		}
		clk.advance(dxSilenceTimeout / 4)
		time.Sleep(time.Millisecond)
	}
}

// TestDuplexRealtimeCallerSilenceEnds checks (j) for realtime_ws: with no
// caller speech and no agent playout past the timeout, the run ends with
// voice.ErrCallerSilence and closes the provider session.
func TestDuplexRealtimeCallerSilenceEnds(t *testing.T) {
	prov := &dxRealtime{t: t, agent: nil, started: make(chan time.Time, 1), truncs: make(chan dxTruncate, 1)}
	srv := httptest.NewServer(prov)
	t.Cleanup(srv.Close)
	endpoint := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/realtime"

	clk := newDxClock()
	s, errs, ctx, _ := dxStart(t, func(ctx context.Context) (realtime.Session, error) {
		return realtimews.Connect(ctx, realtimews.Config{Endpoint: endpoint, APIKey: "sk-test", Model: "gpt-realtime-2.1", Voice: "marin", Instructions: "Test.", Format: dxLeg})
	}, realtime.RealtimeCapabilities, clk, dxSilenceTimeout)

	// Telnyx streams inbound silence for the whole silent call.
	feed := startDxFeeder(t, ctx, s, dxFeedPace, dxSilence())
	err := awaitSilenceRun(t, clk, errs, ctx)
	feed.stop()
	if !errors.Is(err, voice.ErrCallerSilence) {
		t.Fatalf("run returned %v, want voice.ErrCallerSilence", err)
	}
}

// TestDuplexLiveCallerSilenceEnds checks (j) for live_ws: the run ends with
// voice.ErrCallerSilence and the Live fake receives session.close.
func TestDuplexLiveCallerSilenceEnds(t *testing.T) {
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

	// Telnyx streams inbound silence for the whole silent call.
	feed := startDxFeeder(t, ctx, s, dxFeedPace, dxSilence())
	err := awaitSilenceRun(t, clk, errs, ctx)
	feed.stop()
	if !errors.Is(err, voice.ErrCallerSilence) {
		t.Fatalf("run returned %v, want voice.ErrCallerSilence", err)
	}
	select {
	case <-prov.closeEv:
	case <-ctx.Done():
		t.Fatal("Live fake never received session.close")
	}
}

// TestDuplexLiveVoicemailThenSilenceEnds checks the Live voicemail path end to
// end on the emulator. The greeting is the caller's tone turn. SIMULATED: the
// scripted provider stands in for the model's decision. Its reply is the
// requested message, or none. The model would hear the greeting and follow the
// brief; this test does not show that.
//
// In both cases the run ends on the existing caller-silence watchdog, not on a
// voicemail end. With a message, the watchdog must not start before the message
// has fully played out, and must not fire before playout end plus the timeout.
func TestDuplexLiveVoicemailThenSilenceEnds(t *testing.T) {
	cases := []struct {
		name         string
		instructions string
		reply        [][]byte
	}{
		{name: "requested message", instructions: "If the call reaches voicemail, leave a short message asking for a callback.", reply: dxChunks(10, 3)},
		{name: "no message", instructions: "If the call reaches voicemail, leave no message."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dxLiveVoicemailSilence(t, tc.instructions, tc.reply)
		})
	}
}

// dxLiveVoicemailSilence runs one Live voicemail case. It checks that the
// session.start instructions carry the rendered voicemail notice, and that the
// silence end comes only after the reply (if any) has played out plus the timeout.
func dxLiveVoicemailSilence(t *testing.T, instructions string, reply [][]byte) {
	t.Helper()
	brief, err := json.Marshal(map[string]any{"version": 1, "objective": "Confirm the table.", "instructions": instructions})
	if err != nil {
		t.Fatal(err)
	}
	instr, err := service.RenderInstructions("", string(brief), 64*1024)
	if err != nil {
		t.Fatal(err)
	}
	prov := &dxLive{
		t:       t,
		closeEv: make(chan struct{}, 1),
		turnEnd: make(chan int, 4),
		speech:  make(chan time.Time, 4),
	}
	if reply != nil {
		prov.turns = [][][]byte{reply}
	}
	srv := httptest.NewServer(prov)
	t.Cleanup(srv.Close)
	endpoint := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/live/sessions"

	clk := newDxClock()
	s, errs, ctx, _ := dxStart(t, func(ctx context.Context) (realtime.Session, error) {
		return livews.Connect(ctx, livews.Config{Endpoint: endpoint, APIKey: "sk-test", Model: "gpt-live-1.1", Voice: "marin", Instructions: instr, Format: dxLeg})
	}, realtime.LiveCapabilities, clk, dxSilenceTimeout)

	// Greeting: tone frames, then the silence that ends the caller's turn. The
	// clock is not advanced until the reply is queued, so t0 is the caller's
	// last speech edge and the moment any reply starts playing.
	seq := 0
	for i := 0; i < 3; i++ {
		seq++
		if err := s.Send(ctx, dxInbound(t, dxTone(), seq)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < dxHangoverFrames; i++ {
		seq++
		if err := s.Send(ctx, dxInbound(t, dxSilence(), seq)); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-prov.turnEnd:
	case <-ctx.Done():
		t.Fatal("greeting turn never ended at the provider")
	}
	t0 := clk.Now()
	pl := telnyxfake.NewPlayout(8000, t0)

	// Telnyx streams inbound silence for the rest of the call.
	feed := startDxFeeder(t, ctx, s, dxFeedPace, dxSilence())
	defer feed.stop()

	// Each 20 ms chunk plays for 20 ms, so the reply ends at t0 plus its length.
	playEnd := t0.Add(time.Duration(len(reply)) * dxFeedPace)
	var want []byte
	if len(reply) > 0 {
		// Every reply frame and mark reaches Telnyx, in order, byte-exact.
		dxReceiveReply(t, s, ctx, pl, reply, "voicemail message")
		for _, c := range reply {
			want = append(want, dxExpect(t, c)...)
		}
	}
	// advanceTo moves the shared clock and the Telnyx playout emulator together,
	// echoing each mark the emulator reaches.
	advanceTo := func(target time.Time) {
		t.Helper()
		for clk.Now().Before(target) {
			step := target.Sub(clk.Now())
			if step > dxFeedPace {
				step = dxFeedPace
			}
			dxAdvance(clk, pl, step)
			dxEcho(t, s, ctx, pl, &seq)
			time.Sleep(time.Millisecond)
		}
	}

	advanceTo(playEnd)
	if !bytes.Equal(pl.Played(), want) {
		t.Fatalf("played %d bytes at playout end, want the full %d-byte reply", len(pl.Played()), len(want))
	}

	// 100 ms before the silence deadline, the run must still be going. The
	// deadline is measured from playout end, not from the reply's start.
	advanceTo(playEnd.Add(dxSilenceTimeout - 100*time.Millisecond))
	select {
	case err := <-errs:
		t.Fatalf("run ended with %v before playout end plus the silence timeout", err)
	default:
	}

	err = awaitSilenceRun(t, clk, errs, ctx)
	feed.stop()
	if !errors.Is(err, voice.ErrCallerSilence) {
		t.Fatalf("run returned %v, want voice.ErrCallerSilence", err)
	}
	select {
	case <-prov.closeEv:
	case <-ctx.Done():
		t.Fatal("Live fake never received session.close")
	}
	if got := prov.startInstructions(); !strings.Contains(got, service.VoicemailNotice) || !strings.Contains(got, "Instructions: "+instructions) {
		t.Fatalf("session.start instructions missing the voicemail notice or the brief:\n%s", got)
	}
}
