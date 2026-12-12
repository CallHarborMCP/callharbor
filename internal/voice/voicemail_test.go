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
		return newVoicemailHangup(func() time.Time { return t0 }, grace, drainMax)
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
// provider's own close ends the run, with no error.
func TestEngineVoicemailReportWithoutCompletedResponseDoesNotEnd(t *testing.T) {
	sess := &vmSession{newAckSession(nil)}
	sess.events <- vmReport("resp_1", vmVoicemail)
	sess.events <- realtime.Event{Kind: realtime.EventResponseDone, ResponseID: "resp_1", ResponseStatus: "cancelled"}
	sess.events <- realtime.Event{Kind: realtime.EventClosed, CloseReason: "done"}

	res, err := runVM(t, sess, Options{Caps: realtime.RealtimeCapabilities, VoicemailHangupGrace: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("err = %v, want nil: a cancelled response must not end the call as voicemail", err)
	}
	if !res.Closed {
		t.Fatal("Closed = false, want the provider's own close")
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
