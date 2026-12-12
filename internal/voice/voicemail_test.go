package voice

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// SIMULATED model decisions. Every test in this file scripts the voice model's
// task report and response.done events. The events stand in for a model's own
// decision; none of them is model recognition of a voicemail, and none is a
// confirmed call outcome. The engine's job under test is what it does with
// those events.

// vmClock is a manual clock for the engine's Options.Now.
type vmClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *vmClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *vmClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// vmSession is an acknowledging session whose protocol close is graceful: a
// RequestClose yields session.closed, as the Live and Realtime protocols do.
type vmSession struct {
	*ackSession
}

func (s *vmSession) RequestClose(context.Context) error {
	s.events <- realtime.Event{Kind: realtime.EventClosed}
	return nil
}

// vmReport is a simulated task report with the given reason, tied to a response.
func vmReport(responseID, reason string) realtime.Event {
	args := fmt.Sprintf(`{"outcome":"failed","reason":%q,"criteria":[],"constraints":[]}`, reason)
	return realtime.Event{Kind: realtime.EventTaskReport, FunctionCallID: "call_1", ResponseID: responseID, Arguments: args}
}

const vmVoicemail = "voicemail"

// The state machine's rules, checked with explicit times and no goroutines.
// Grace is 2 s and the drain cap 20 s, so the cases below are unambiguous.
func TestVoicemailHangupStateMachine(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	const grace, drainMax = 2 * time.Second, 20 * time.Second
	fresh := func() *voicemailHangup {
		return newVoicemailHangup(func() time.Time { return t0 }, grace, drainMax, true)
	}

	t.Run("no report never ends the call", func(t *testing.T) {
		v := fresh()
		v.responseDone("resp_1", "completed", t0)
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("hangup due without any report")
		}
	})

	t.Run("report without a response id does not arm", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("", vmVoicemail))
		v.responseDone("", "completed", t0)
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("hangup armed by a report with no response id")
		}
	})

	t.Run("invalid report does not arm", func(t *testing.T) {
		v := fresh()
		ev := vmReport("resp_1", vmVoicemail)
		ev.ReportInvalid = true
		v.reportSeen(ev)
		v.responseDone("resp_1", "completed", t0)
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("hangup armed by an invalid report")
		}
	})

	t.Run("non-voicemail report does not arm", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", "callee_refused"))
		v.responseDone("resp_1", "completed", t0)
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("hangup armed by a callee_refused report")
		}
	})

	t.Run("confirmed report waits for the quiet grace", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.responseDone("resp_1", "completed", t0)
		if v.takeDue(t0.Add(time.Second), nil) {
			t.Fatal("hangup due before the quiet grace")
		}
		if !v.takeDue(t0.Add(grace), nil) {
			t.Fatal("hangup not due after the quiet grace")
		}
	})

	t.Run("agent audio restarts the quiet period", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.responseDone("resp_1", "completed", t0)
		v.audio(t0.Add(1500 * time.Millisecond))
		if v.takeDue(t0.Add(2500*time.Millisecond), nil) {
			t.Fatal("hangup due while audio was recent")
		}
		if !v.takeDue(t0.Add(3500*time.Millisecond), nil) {
			t.Fatal("hangup not due one grace after the last audio")
		}
	})

	t.Run("queued playout must end before the hangup", func(t *testing.T) {
		v := fresh()
		p := &fixedPlayout{end: t0.Add(10 * time.Second)}
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.responseDone("resp_1", "completed", t0)
		if v.takeDue(t0.Add(5*time.Second), p) {
			t.Fatal("hangup due while queued audio was still playing")
		}
		if !v.takeDue(t0.Add(11*time.Second), p) {
			t.Fatal("hangup not due after playout ended")
		}
	})

	t.Run("drain cap ends the call while audio keeps arriving", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.responseDone("resp_1", "completed", t0)
		for s := 1; s <= 19; s++ {
			v.audio(t0.Add(time.Duration(s) * time.Second))
		}
		if v.takeDue(t0.Add(19*time.Second), nil) {
			t.Fatal("hangup due before the drain cap with audio still arriving")
		}
		if !v.takeDue(t0.Add(drainMax), nil) {
			t.Fatal("drain cap did not end the call")
		}
	})

	t.Run("cancelled response disarms the report", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.responseDone("resp_1", "cancelled", t0)
		// A later completed response.done for the same id must not revive it.
		v.responseDone("resp_1", "completed", t0)
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("hangup due after the response was cancelled")
		}
	})

	t.Run("response.done for another response is ignored", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.responseDone("resp_2", "completed", t0)
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("hangup confirmed by a different response")
		}
		v.responseDone("resp_1", "completed", t0)
		if !v.takeDue(t0.Add(grace), nil) {
			t.Fatal("hangup not confirmed by its own response")
		}
	})

	// The model may correct a voicemail report, for example when a person
	// answers during the greeting. A usable non-voicemail report cancels the
	// pending hangup, whether it is only armed or already confirmed.
	t.Run("correction cancels an armed report", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.reportSeen(vmReport("resp_1", "callee_refused"))
		v.responseDone("resp_1", "completed", t0)
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("hangup survived a non-voicemail correction of an armed report")
		}
	})

	t.Run("correction cancels a confirmed report", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.responseDone("resp_1", "completed", t0)
		// The person picked up after the model's voicemail report was confirmed.
		v.reportSeen(vmReport("resp_2", "callee_refused"))
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("hangup survived a non-voicemail correction of a confirmed report")
		}
	})

	t.Run("a correction after the call ended has no effect", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.responseDone("resp_1", "completed", t0)
		if !v.takeDue(t0.Add(grace), nil) {
			t.Fatal("hangup not due")
		}
		v.reportSeen(vmReport("resp_2", "callee_refused"))
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("hangup ended twice")
		}
	})

	t.Run("a new voicemail report after a correction re-arms", func(t *testing.T) {
		v := fresh()
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.reportSeen(vmReport("resp_1", "callee_refused"))
		v.reportSeen(vmReport("resp_2", vmVoicemail))
		v.responseDone("resp_2", "completed", t0)
		if !v.takeDue(t0.Add(grace), nil) {
			t.Fatal("a fresh voicemail report after a correction did not re-arm")
		}
	})
}

// runVM runs the engine with a bounded wait so a missing stop fails the test
// instead of hanging it.
func runVM(t *testing.T, sess realtime.Session, opts Options) (Result, error) {
	t.Helper()
	type out struct {
		res Result
		err error
	}
	ch := make(chan out, 1)
	go func() {
		res, err := RunWith(context.Background(), sess, newFakeBridge(), nil, opts)
		ch <- out{res, err}
	}()
	select {
	case o := <-ch:
		return o.res, o.err
	case <-time.After(10 * time.Second):
		t.Fatal("RunWith did not return")
		return Result{}, nil
	}
}

// SIMULATED: a confirmed voicemail report ends the call through the same
// graceful local stop as the silence watchdog. The report is acknowledged once.
func TestEngineVoicemailReportEndsCallAfterCompletedResponse(t *testing.T) {
	sess := &vmSession{newAckSession(nil)}
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "completed"}

	res, err := runVM(t, sess, Options{Caps: realtime.RealtimeCapabilities, VoicemailHangupGrace: 20 * time.Millisecond})
	if !errors.Is(err, ErrVoicemailReported) {
		t.Fatalf("err = %v, want ErrVoicemailReported", err)
	}
	if !res.Closed {
		t.Fatal("Closed = false, want the graceful close after the voicemail stop")
	}
	if got := sess.ackedIDs(); len(got) != 1 || got[0] != "call_1" {
		t.Fatalf("acks = %v, want exactly [call_1]", got)
	}
	select {
	case <-sess.closed:
	default:
		t.Fatal("session not closed after the voicemail stop")
	}
}

// SIMULATED: a report whose response was cancelled never ends the call. The
// manual clock moves well past the grace and the drain cap before the provider
// closes, so a wrongly armed hangup would have fired by then. The run must end
// with the provider's close and no error.
func TestEngineVoicemailReportWithoutCompletedResponseDoesNotEnd(t *testing.T) {
	clock := &vmClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	sess := &vmSession{newAckSession(nil)}
	seen := make(chan struct{}, 4)
	sink := func(ev realtime.Event) {
		if ev.Kind == realtime.EventResponseDone {
			seen <- struct{}{}
		}
	}
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "cancelled"}

	type out struct {
		res Result
		err error
	}
	ch := make(chan out, 1)
	go func() {
		res, err := RunWith(context.Background(), sess, newFakeBridge(), sink, Options{
			Caps:                 realtime.RealtimeCapabilities,
			Now:                  clock.Now,
			VoicemailHangupGrace: 2 * time.Second,
			VoicemailDrainMax:    20 * time.Second,
		})
		ch <- out{res, err}
	}()
	<-seen
	// Past the grace and the drain cap. The watcher polls every grace/4 (500 ms
	// here, capped at 100 ms), so real time must pass between steps for it to
	// observe the clock. A wrongly armed hangup would have fired by then.
	for i := 0; i < 10; i++ {
		clock.Advance(5 * time.Second)
		time.Sleep(150 * time.Millisecond)
	}
	sess.events <- realtime.Event{Kind: realtime.EventClosed, CloseReason: "done"}

	select {
	case o := <-ch:
		if errors.Is(o.err, ErrVoicemailReported) {
			t.Fatal("a cancelled response ended the call as voicemail")
		}
		if o.err != nil {
			t.Fatalf("err = %v, want nil: a cancelled response must not end the call as voicemail", o.err)
		}
		if !o.res.Closed {
			t.Fatal("Closed = false, want the provider's own close")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end on the provider's close")
	}
}

// SIMULATED: a silence stop while a voicemail report is confirmed but not yet
// due. The hangup's grace and cap are an hour, so only the silence watchdog can
// fire here. The result is ErrCallerSilence, and not ErrVoicemailReported. This
// covers silence ending a pending voicemail. It does not test the precedence
// when both stops are due in the same run.
func TestEngineSilenceEndsCallWhileVoicemailPending(t *testing.T) {
	clock := &vmClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	sess := &vmSession{newAckSession(nil)}
	seen := make(chan struct{}, 4)
	sink := func(ev realtime.Event) {
		if ev.Kind == realtime.EventResponseDone {
			seen <- struct{}{}
		}
	}
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "completed"}

	type out struct {
		res Result
		err error
	}
	ch := make(chan out, 1)
	go func() {
		res, err := RunWith(context.Background(), sess, newFakeBridge(), sink, Options{
			Caps:                 realtime.RealtimeCapabilities,
			SilenceTimeout:       30 * time.Second,
			Now:                  clock.Now,
			VoicemailHangupGrace: time.Hour,
			VoicemailDrainMax:    time.Hour,
		})
		ch <- out{res, err}
	}()
	<-seen
	clock.Advance(2 * time.Minute)

	select {
	case o := <-ch:
		if !errors.Is(o.err, ErrCallerSilence) {
			t.Fatalf("err = %v, want ErrCallerSilence (silence keeps priority)", o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("silence watchdog did not end the run")
	}
}

// SIMULATED: state-machine rules for caller speech. A non-audible Start edge
// cancels a confirmed end, as a correction does. An audible one (agent echo)
// does not.
func TestVoicemailCallerSpeechCancelsOnlyWhenNotAudible(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	confirm := func() *voicemailHangup {
		v := newVoicemailHangup(func() time.Time { return t0 }, 2*time.Second, 20*time.Second, true)
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.responseDone("resp_1", "completed", t0)
		return v
	}

	t.Run("non-audible start after confirmation cancels", func(t *testing.T) {
		v := confirm()
		v.callerSpeech(SpeechEvent{Started: true, Audible: false})
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("a non-audible caller start did not cancel the confirmed end")
		}
	})

	t.Run("audible start does not cancel", func(t *testing.T) {
		v := confirm()
		v.callerSpeech(SpeechEvent{Started: true, Audible: true})
		if !v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("an audible start (possible agent echo) cancelled the end")
		}
	})

	t.Run("speech end edge does not cancel", func(t *testing.T) {
		v := confirm()
		v.callerSpeech(SpeechEvent{Started: false, Audible: false})
		if !v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("a caller end edge cancelled the end")
		}
	})

	t.Run("non-audible start cancels an armed end too", func(t *testing.T) {
		v := newVoicemailHangup(func() time.Time { return t0 }, 2*time.Second, 20*time.Second, true)
		v.reportSeen(vmReport("resp_1", vmVoicemail))
		v.callerSpeech(SpeechEvent{Started: true, Audible: false})
		v.responseDone("resp_1", "completed", t0)
		if v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("a non-audible start did not cancel an armed end")
		}
	})

	t.Run("a cancelled end after the call ended has no effect", func(t *testing.T) {
		v := confirm()
		if !v.takeDue(t0.Add(time.Hour), nil) {
			t.Fatal("end not due")
		}
		v.callerSpeech(SpeechEvent{Started: true, Audible: false})
		if v.takeDue(t0.Add(2*time.Hour), nil) {
			t.Fatal("end fired twice")
		}
	})
}

// SIMULATED: a disabled hangup (protocol without a Native voicemail end) ignores
// every event and never becomes due.
func TestVoicemailDisabledHangupIgnoresEverything(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	v := newVoicemailHangup(func() time.Time { return t0 }, 2*time.Second, 20*time.Second, false)
	v.reportSeen(vmReport("resp_1", vmVoicemail))
	v.responseDone("resp_1", "completed", t0)
	if v.takeDue(t0.Add(time.Hour), nil) {
		t.Fatal("disabled hangup became due")
	}
}

// vmRunAsync starts RunWith on a goroutine and returns its outcome channel. The
// sink signals on each response.done, so a test can wait for the report and
// its completion before it moves the clock.
func vmRunAsync(sess realtime.Session, br AudioBridge, opts Options, seen chan<- struct{}) <-chan vmOutcome {
	sink := func(ev realtime.Event) {
		if ev.Kind == realtime.EventResponseDone {
			select {
			case seen <- struct{}{}:
			default:
			}
		}
	}
	ch := make(chan vmOutcome, 1)
	go func() {
		res, err := RunWith(context.Background(), sess, br, sink, opts)
		ch <- vmOutcome{res, err}
	}()
	return ch
}

type vmOutcome struct {
	res Result
	err error
}

// SIMULATED: M1. On a protocol whose VoicemailEndCall is not Native (live_ws),
// a usable voicemail report followed by a completed response must not end the
// run as voicemail. The clock moves well past the grace and the drain cap, in
// real-time steps the watcher would observe, so a wrongly enabled watcher would
// have fired. The run ends only by the provider's close.
func TestEngineVoicemailEndDisabledWithoutNativeCapability(t *testing.T) {
	clock := &vmClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	sess := &vmSession{newAckSession(nil)}
	seen := make(chan struct{}, 4)
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "completed"}

	ch := vmRunAsync(sess, newFakeBridge(), Options{
		Caps:                 realtime.LiveCapabilities,
		Now:                  clock.Now,
		VoicemailHangupGrace: 2 * time.Second,
		VoicemailDrainMax:    20 * time.Second,
	}, seen)
	<-seen
	for i := 0; i < 10; i++ {
		clock.Advance(5 * time.Second)
		time.Sleep(150 * time.Millisecond)
	}
	select {
	case o := <-ch:
		t.Fatalf("live_ws run ended before the provider closed: %v", o.err)
	default:
	}
	sess.events <- realtime.Event{Kind: realtime.EventClosed, CloseReason: "done"}

	select {
	case o := <-ch:
		if errors.Is(o.err, ErrVoicemailReported) {
			t.Fatal("live_ws (no native voicemail end) ended as voicemail")
		}
		if o.err != nil {
			t.Fatalf("err = %v, want nil: the provider closed", o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end on the provider's close")
	}
}

// waitVoicemailStatus polls the run's voicemail state until ok reports true, and
// fails after a bounded deadline. It waits on the state itself, not on the clock
// or a fixed sleep.
func waitVoicemailStatus(t *testing.T, vm *voicemailHangup, what string, ok func(armed, confirmed bool) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		armed, confirmed := vm.status()
		if ok(armed, confirmed) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("voicemail state never reached %s (armed=%v confirmed=%v)", what, armed, confirmed)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// SIMULATED: M2 engine path. After a confirmed voicemail report, a caller speech
// Start edge that is not audible over agent audio cancels the pending end. The
// test waits until the end is confirmed, sends the edge, and waits until the
// state shows it cancelled, all before the clock moves. The clock then moves
// far past grace and cap, and the run ends only by the provider's close.
func TestEngineCallerSpeechCancelsConfirmedVoicemail(t *testing.T) {
	clock := &vmClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	sess := &vmSession{newAckSession(nil)}
	br := &speechBridge{cutBridge: &cutBridge{fakeBridge: newFakeBridge()}, speech: make(chan SpeechEvent, 8), now: clock.Now}
	seen := make(chan struct{}, 4)
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "completed"}

	vmCh := make(chan *voicemailHangup, 1)
	ch := vmRunAsync(sess, br, Options{
		Caps:                 realtime.RealtimeCapabilities,
		Now:                  clock.Now,
		VoicemailHangupGrace: 2 * time.Second,
		VoicemailDrainMax:    20 * time.Second,
		voicemailState:       func(v *voicemailHangup) { vmCh <- v },
	}, seen)
	vm := <-vmCh
	<-seen
	// The end must be confirmed before the speech, or the cancel would prove
	// nothing: a state that was never armed would also read as cancelled.
	waitVoicemailStatus(t, vm, "confirmed", func(_, confirmed bool) bool { return confirmed })
	// A non-audible Start edge is caller speech, not echo of the agent's message.
	br.speech <- SpeechEvent{Started: true, At: clock.Now(), Turn: 1, Audible: false}
	waitVoicemailStatus(t, vm, "cancelled", func(armed, confirmed bool) bool { return !armed && !confirmed })
	for i := 0; i < 10; i++ {
		clock.Advance(5 * time.Second)
		time.Sleep(150 * time.Millisecond)
	}
	select {
	case o := <-ch:
		if errors.Is(o.err, ErrVoicemailReported) {
			t.Fatal("caller speech did not cancel the pending voicemail end")
		}
		t.Fatalf("run ended before the provider closed: %v", o.err)
	default:
	}
	sess.events <- realtime.Event{Kind: realtime.EventClosed, CloseReason: "done"}

	select {
	case o := <-ch:
		if errors.Is(o.err, ErrVoicemailReported) {
			t.Fatal("caller speech did not cancel the pending voicemail end")
		}
		if o.err != nil {
			t.Fatalf("err = %v, want nil: the provider closed", o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end on the provider's close")
	}
}

// SIMULATED: M2 control. With no caller speech, the same confirmed report does
// end the run as voicemail once the grace passes. This proves the M2 test above
// would detect a missing cancellation: the end does fire when nothing cancels it.
func TestEngineConfirmedVoicemailEndsWithoutCallerSpeech(t *testing.T) {
	clock := &vmClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	sess := &vmSession{newAckSession(nil)}
	seen := make(chan struct{}, 4)
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "completed"}

	ch := vmRunAsync(sess, newFakeBridge(), Options{
		Caps:                 realtime.RealtimeCapabilities,
		Now:                  clock.Now,
		VoicemailHangupGrace: 200 * time.Millisecond,
		VoicemailDrainMax:    20 * time.Second,
	}, seen)
	<-seen
	// Move the clock past the grace in real-time steps, so the watcher observes it.
	for i := 0; i < 5; i++ {
		clock.Advance(5 * time.Second)
		time.Sleep(150 * time.Millisecond)
	}
	select {
	case o := <-ch:
		if !errors.Is(o.err, ErrVoicemailReported) {
			t.Fatalf("err = %v, want ErrVoicemailReported without caller speech", o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("confirmed voicemail did not end the run within the bound")
	}
}

// vmFailClose is a session whose graceful close is answered by a provider error
// instead of session.closed. It is the provider failing during the stop.
type vmFailClose struct {
	*ackSession
}

func (s *vmFailClose) RequestClose(context.Context) error {
	s.events <- realtime.Event{Kind: realtime.EventError, ErrCode: "server_error", ErrMessage: "boom"}
	return nil
}

// SIMULATED: m1. A real provider failure during a voicemail stop must not be
// reported as voicemail. The report is confirmed and the grace is short, so the
// voicemail stop fires. Its graceful close then gets a provider error instead of
// session.closed. The run must return that provider error, not ErrVoicemailReported.
func TestEngineProviderErrorDuringVoicemailStopIsNotVoicemail(t *testing.T) {
	clock := &vmClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	sess := &vmFailClose{newAckSession(nil)}
	seen := make(chan struct{}, 4)
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "completed"}

	ch := vmRunAsync(sess, newFakeBridge(), Options{
		Caps:                 realtime.RealtimeCapabilities,
		Now:                  clock.Now,
		VoicemailHangupGrace: 200 * time.Millisecond,
		VoicemailDrainMax:    20 * time.Second,
	}, seen)
	<-seen
	// The confirmed end becomes due, so the voicemail stop runs and requests the
	// graceful close. The provider answers that close with an error.
	for i := 0; i < 5; i++ {
		clock.Advance(5 * time.Second)
		time.Sleep(150 * time.Millisecond)
	}

	select {
	case o := <-ch:
		if errors.Is(o.err, ErrVoicemailReported) {
			t.Fatal("a provider error during a voicemail stop was recorded as voicemail")
		}
		if !errors.Is(o.err, ErrProviderError) {
			t.Fatalf("err = %v, want ErrProviderError", o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end on the provider error")
	}
}

// noCloseFailRead is a session without a close handshake (it has no RequestClose,
// so the stop takes the non-Closer branch). Once the stop cancels the read
// context, its Next returns a real provider error instead of the cancellation.
// That is a provider failure racing the stop.
type noCloseFailRead struct {
	*ackSession
	stopped chan struct{}
}

func (s *noCloseFailRead) Next(ctx context.Context) (realtime.Event, error) {
	ev, err := s.ackSession.Next(ctx)
	if err == nil {
		return ev, nil
	}
	if errors.Is(err, context.Canceled) {
		// The stop has cancelled the read: the provider fails at this moment.
		select {
		case s.stopped <- struct{}{}:
		default:
		}
		return realtime.Event{}, ErrProviderError
	}
	return ev, err
}

// SIMULATED: item 1. A voicemail stop on a session with no close handshake, where
// the provider fails as the stop cancels the read. The run must return the
// provider error, not voicemail. The stop's own cancellation is the only error
// that may be read as the stop.
func TestEngineProviderErrorDuringVoicemailStopWithoutCloserIsNotVoicemail(t *testing.T) {
	clock := &vmClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	sess := &noCloseFailRead{ackSession: newAckSession(nil), stopped: make(chan struct{}, 1)}
	seen := make(chan struct{}, 4)
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "completed"}

	ch := vmRunAsync(sess, newFakeBridge(), Options{
		Caps:                 realtime.RealtimeCapabilities,
		Now:                  clock.Now,
		VoicemailHangupGrace: 200 * time.Millisecond,
		VoicemailDrainMax:    20 * time.Second,
	}, seen)
	<-seen
	for i := 0; i < 5; i++ {
		clock.Advance(5 * time.Second)
		time.Sleep(150 * time.Millisecond)
	}

	select {
	case o := <-ch:
		if errors.Is(o.err, ErrVoicemailReported) {
			t.Fatal("a provider failure racing a voicemail stop (no close handshake) was recorded as voicemail")
		}
		if !errors.Is(o.err, ErrProviderError) {
			t.Fatalf("err = %v, want ErrProviderError", o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end")
	}
}

// teardownSession has no close handshake. Its read blocks until the stop
// cancels it, and then fails the way a socket torn down by that cancel does: a
// closed-connection error wrapped as a disconnect. The stop is the cause, so
// the voicemail run must end as voicemail, not as a provider failure.
type teardownSession struct {
	*ackSession
}

func (s *teardownSession) Next(ctx context.Context) (realtime.Event, error) {
	ev, err := s.ackSession.Next(ctx)
	if err == nil {
		return ev, nil
	}
	if errors.Is(err, context.Canceled) {
		return realtime.Event{}, fmt.Errorf("%w: use of closed network connection", realtime.ErrDisconnected)
	}
	return ev, err
}

// SIMULATED: a voicemail stop on a session with no close handshake. The stop
// cancels the read, and the socket's teardown then surfaces as a disconnect. That
// failure is the stop's own, so the run must end as voicemail.
func TestEngineVoicemailStopTeardownIsNotProviderFailure(t *testing.T) {
	clock := &vmClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	sess := &teardownSession{newAckSession(nil)}
	seen := make(chan struct{}, 4)
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "completed"}

	vmCh := make(chan *voicemailHangup, 1)
	ch := vmRunAsync(sess, newFakeBridge(), Options{
		Caps:                 realtime.RealtimeCapabilities,
		Now:                  clock.Now,
		VoicemailHangupGrace: 200 * time.Millisecond,
		VoicemailDrainMax:    20 * time.Second,
		voicemailState:       func(v *voicemailHangup) { vmCh <- v },
	}, seen)
	vm := <-vmCh
	<-seen
	waitVoicemailStatus(t, vm, "confirmed", func(_, confirmed bool) bool { return confirmed })
	clock.Advance(5 * time.Second)

	select {
	case o := <-ch:
		if !errors.Is(o.err, ErrVoicemailReported) {
			t.Fatalf("err = %v, want ErrVoicemailReported: the stop's own teardown was read as a provider failure", o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end")
	}
}

// closeFailSession has a close handshake whose request fails. The stop then
// cancels the read, and the provider's disconnect is what that read returns: a
// real provider failure that is not the stop's own teardown.
type closeFailSession struct {
	*ackSession
}

func (s *closeFailSession) RequestClose(context.Context) error {
	return fmt.Errorf("%w: close request refused", realtime.ErrDisconnected)
}

func (s *closeFailSession) Next(ctx context.Context) (realtime.Event, error) {
	ev, err := s.ackSession.Next(ctx)
	if err == nil {
		return ev, nil
	}
	if errors.Is(err, context.Canceled) {
		return realtime.Event{}, fmt.Errorf("%w: provider dropped the connection", realtime.ErrDisconnected)
	}
	return ev, err
}

// SIMULATED: a voicemail stop where the close request fails and the provider
// then drops. The disconnect is a real provider failure, so the run must return
// it, not voicemail.
func TestEngineCloseRequestFailureIsNotVoicemail(t *testing.T) {
	clock := &vmClock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	sess := &closeFailSession{newAckSession(nil)}
	seen := make(chan struct{}, 4)
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "completed"}

	vmCh := make(chan *voicemailHangup, 1)
	ch := vmRunAsync(sess, newFakeBridge(), Options{
		Caps:                 realtime.RealtimeCapabilities,
		Now:                  clock.Now,
		VoicemailHangupGrace: 200 * time.Millisecond,
		VoicemailDrainMax:    20 * time.Second,
		voicemailState:       func(v *voicemailHangup) { vmCh <- v },
	}, seen)
	vm := <-vmCh
	<-seen
	// Move the clock only once the end is confirmed, so the watcher sees it due.
	waitVoicemailStatus(t, vm, "confirmed", func(_, confirmed bool) bool { return confirmed })
	clock.Advance(5 * time.Second)

	select {
	case o := <-ch:
		if errors.Is(o.err, ErrVoicemailReported) {
			t.Fatal("a provider disconnect after a failed close request was recorded as voicemail")
		}
		if !errors.Is(o.err, realtime.ErrDisconnected) {
			t.Fatalf("err = %v, want ErrDisconnected", o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end")
	}
}
