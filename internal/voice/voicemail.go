package voice

import (
	"context"
	"sync"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/outcome"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// voicemailHangup decides when a voicemail report from the voice model ends the
// call. It is the engine's only voicemail logic, and it is protocol-neutral: it
// reads normalized events, and never a provider's JSON.
//
// The lifecycle is:
//   - armed: a usable voicemail report with a response id arrived.
//   - confirmed: a response.done with the same response id and status
//     "completed" arrived. A cancelled or incomplete response disarms the report.
//   - cancelled: a later usable report whose reason is not voicemail arrived
//     (the model corrected itself, for example because a person answered during
//     the greeting), or a caller speech Start edge that was not audible over
//     agent audio arrived. Either clears both armed and confirmed. Neither has
//     any effect once the call has ended, and the model's own replies never
//     cancel. Speech that starts while agent audio is audible does not cancel:
//     it may be echo of the agent's own message.
//   - due: queued agent audio has finished playing, no agent audio event has
//     arrived for the grace period, or the drain cap has passed since the
//     confirmation, whichever ends the wait first. The drain cap can cut a
//     longer message that is still playing.
//
// The model's report is a claim. Nothing here confirms that the callee is a
// voicemail; the end reason says "reported", not "confirmed".
//
// A disabled hangup (the protocol does not declare VoicemailEndCall as Native)
// ignores every event and never becomes due.
type voicemailHangup struct {
	mu sync.Mutex
	// now is the engine clock (Options.Now), so the grace and cap are testable.
	now      func() time.Time
	grace    time.Duration
	drainMax time.Duration
	disabled bool

	armed       bool
	responseID  string
	confirmed   bool
	confirmedAt time.Time
	lastAudio   time.Time
	ended       bool
}

func newVoicemailHangup(now func() time.Time, grace, drainMax time.Duration, enabled bool) *voicemailHangup {
	if grace == 0 {
		grace = DefaultVoicemailHangupGrace
	}
	if drainMax == 0 {
		drainMax = DefaultVoicemailDrainMax
	}
	return &voicemailHangup{now: now, grace: grace, drainMax: drainMax, disabled: !enabled}
}

// callerSpeech applies a caller speech Start edge. An edge that is not audible
// over agent audio cancels a pending end, like a correction does. An audible edge
// is ignored, since it may be the agent's own message echoing back.
func (v *voicemailHangup) callerSpeech(ev SpeechEvent) {
	if !ev.Started || ev.Audible {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.disabled || v.ended {
		return
	}
	v.armed, v.confirmed = false, false
}

// reportSeen applies one task report to the pending hangup. An unusable report
// (flagged by the adapter, or failing the outcome parser) changes nothing. A
// usable report whose reason is not voicemail cancels a pending hangup. A usable
// voicemail report arms it, but only when it names the response it came from.
func (v *voicemailHangup) reportSeen(ev realtime.Event) {
	if ev.Kind != realtime.EventTaskReport || ev.ReportInvalid {
		return
	}
	r, err := outcome.ParseReport([]byte(ev.Arguments))
	if err != nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.disabled || v.ended {
		return
	}
	if r.Reason != outcome.ReasonVoicemail {
		v.armed, v.confirmed = false, false
		return
	}
	if ev.ResponseID == "" || v.confirmed {
		return
	}
	v.armed, v.responseID = true, ev.ResponseID
}

// responseDone confirms the armed report when its own response completed, and
// disarms it when that response ended in any other status. A response.done for
// any other response is ignored.
func (v *voicemailHangup) responseDone(responseID, status string, at time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.disabled || !v.armed || v.confirmed || responseID != v.responseID {
		return
	}
	v.armed = false
	if status != "completed" {
		return
	}
	v.confirmed = true
	v.confirmedAt = at
}

// status reports whether a voicemail end is confirmed and not yet cancelled or
// ended, and whether it is armed. Tests use it to wait on the state, not sleep.
func (v *voicemailHangup) status() (armed, confirmed bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.armed, v.confirmed
}

// audio records an agent audio event, which restarts the quiet period.
func (v *voicemailHangup) audio(at time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.disabled {
		return
	}
	if at.After(v.lastAudio) {
		v.lastAudio = at
	}
}

// takeDue reports whether the confirmed hangup may end the call now, and if so
// marks it ended. It is called by the watcher, which then stops the run. The
// playout end is read before the lock, because the clock is the bridge's own
// and must not be called while the hangup's mutex is held.
func (v *voicemailHangup) takeDue(now time.Time, clock PlayoutClock) bool {
	var playoutEnd time.Time
	if clock != nil {
		playoutEnd = clock.PlayoutEnd()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.disabled || !v.confirmed || v.ended {
		return false
	}
	if now.Sub(v.confirmedAt) < v.drainMax {
		quietFrom := v.confirmedAt
		if v.lastAudio.After(quietFrom) {
			quietFrom = v.lastAudio
		}
		if now.Sub(quietFrom) < v.grace {
			return false
		}
		if clock != nil && playoutEnd.After(now) {
			return false
		}
	}
	v.ended = true
	return true
}

// watchVoicemail polls the confirmed hangup until it is due, then stops the run
// through fire, the same local-stop path the silence watchdog uses. Before a
// confirmation it does nothing.
func watchVoicemail(ctx context.Context, v *voicemailHangup, clock PlayoutClock, fire func()) {
	period := v.grace / 4
	if period > 100*time.Millisecond {
		period = 100 * time.Millisecond
	}
	if period <= 0 {
		period = time.Millisecond
	}
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if v.takeDue(v.now(), clock) {
				fire()
				return
			}
		}
	}
}
