package callstream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/transcript"
	"github.com/CallHarborMCP/callharbor/internal/voice"
	"github.com/CallHarborMCP/callharbor/internal/voicebridge"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// Store is the view of storage the media path needs.
type Store interface {
	LoadCallForMedia(ctx context.Context, callID string) (storage.MediaCall, error)
	BeginLocalHangup(ctx context.Context, callID, reasonCode string, now time.Time) (storage.LiveCallLeg, bool, error)
	BindStreamControlID(ctx context.Context, callID, controlID string, now time.Time) (bool, error)
	ClearRecordEffective(ctx context.Context, callID string) (bool, error)
	// LoadLiveLeg reads a live call's leg without changing state, for the
	// grace-time status read.
	LoadLiveLeg(ctx context.Context, callID string) (storage.LiveCallLeg, bool, error)
}

// LegHangup ends one live Telnyx leg with the owner's key. app.go builds it
// from the same resolver shutdown uses, so both paths send the same command id.
type LegHangup func(ctx context.Context, leg storage.LiveCallLeg) error

// WebhookKeys resolves a telephony owner's webhook public key (base64) for one
// secret id. It goes through the secrets service, so the key is decrypted only
// when a verifier is built.
type WebhookKeys func(ctx context.Context, ownerUserID, secretID string) (string, error)

// Media serves per-call media streams. It is built once and shared; each
// stream gets its own telnyx.MediaEndpoint, bound to that call's stream URL.
type Media struct {
	Store    Store
	Tokens   *Tokens
	Resolver *voicecall.Resolver
	Dialers  realtime.Dialers
	// Format is the provider wire format every AI session is dialed with.
	Format   audio.Format
	MaxBytes int
	Now      func() time.Time
	Logger   *slog.Logger
	Keys     WebhookKeys
	// Verifier returns the cached webhook verifier for a public key. The same
	// verifier serves webhooks and media handshakes for one profile key.
	Verifier func(publicKeyB64 string) (*telnyx.Verifier, error)
	// StreamURL builds the exact stream URL the call was dialed with, so the
	// handshake check matches what Telnyx connects to.
	StreamURL func(callID, token string) string
	// Hangup ends the Telnyx leg when CallHarbor ends a call. It is best-effort:
	// a failure is logged and the call stays in ending.
	Hangup LegHangup
	// LegGone reports whether Telnyx says the leg is gone, so the grace check
	// skips the local end and the call.hangup or reconciliation finishes the
	// call. Nil means not gone: the leg is ended. app.go builds it from the
	// owner's client.
	LegGone func(ctx context.Context, leg storage.LiveCallLeg) bool
	// Grace overrides StreamLossGrace. Zero keeps the default. Tests shorten it.
	Grace time.Duration
	// Webhooks is the webhook set sharing this media service. Its orphan
	// hangups are stopped with the media sessions, so none starts after shutdown.
	Webhooks *Webhooks
	// Transcripts persists each call's transcript turns and event timeline.
	// When nil, no transcript is recorded.
	Transcripts transcript.Store
	// Recording enables per-call two-party recording for calls that were
	// accepted with it effective. When nil, no call is recorded.
	Recording *Recording
	// sessions holds the active media sessions: one per call id (m1), and the
	// set shutdown cancels and waits for before the store closes (M2).
	sessions sessions
}

// Handler serves GET /telnyx/calls/{call_id}/media/{token}. A token that does
// not match the call looks like an unknown call. The stream is authenticated by
// the Telnyx handshake, checked against this exact stream URL.
func (m *Media) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callID := r.PathValue("call_id")
		token := r.PathValue("token")
		if callID == "" || !m.Tokens.Valid(callID, token) {
			http.NotFound(w, r)
			return
		}
		ctx := r.Context()
		st, err := m.Store.LoadCallForMedia(ctx, callID)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		keyB64, err := m.Keys(ctx, st.TelephonyOwnerUserID, st.WebhookKeySecretID)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		v, err := m.Verifier(keyB64)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ep, err := telnyx.NewMediaEndpoint(v, m.StreamURL(callID, token), m.sinkFactory(st))
		if err != nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		// Frames that could not be replayed before the AI session was ready are
		// reported by count only. The audio and its content are never logged,
		// and discarded audio never reaches the recorder or transcript.
		ep.OnPreReadyDiscard = func(media, other int) {
			if m.Logger == nil {
				return
			}
			m.Logger.Warn("caller media dropped while the AI session started", "call_id", callID, "media_frames", media, "other_frames", other)
		}
		// The connection is tracked from before the upgrade until its frame
		// loop returns. Shutdown cancels connCtx, which ends the loop and closes
		// the socket whether or not a start frame has arrived yet.
		connCtx, done, err := m.sessions.track(ctx)
		if err != nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		defer done()
		ep.ServeHTTP(w, r.WithContext(connCtx))
	})
}

// sinkFactory runs when a stream's start frame validates. It returns an error,
// which closes the stream, when the call cannot take media. A failure the
// caller should see marks the call failed with a reason code.
//
// frameCtx is the stream's frame-loop context. Shutdown cancels it, so setup
// (the store reads and the AI dial) stops with the connection rather than
// running on a context nothing cancels.
func (m *Media) sinkFactory(upgrade storage.MediaCall) telnyx.SinkFactory {
	return func(frameCtx context.Context, start telnyx.Frame, send telnyx.Send) (telnyx.MediaSink, error) {
		ctx := frameCtx
		// Setup counts as in flight until it returns, so shutdown waits for it
		// before the store closes. A stream that starts after shutdown is refused.
		exit, err := m.sessions.enter()
		if err != nil {
			return nil, err
		}
		defer exit()
		// The upgrade snapshot can be stale: the webhook may have recorded the
		// control id, or the call may have ended, since the upgrade. The start
		// frame is judged against the row as it is now.
		st, err := m.Store.LoadCallForMedia(ctx, upgrade.ID)
		if err != nil {
			return nil, ErrCallUnavailable
		}
		if err := BindControlID(st.ID, st.ControlID, start.CallControlID, start.ClientState); err != nil {
			// A stream that cannot bind is refused. Only a call with no recorded
			// leg is ended here: a stream whose start names a different control id
			// than the recorded leg is not this leg's stream, so it must not end
			// the call (TestMediaRejectsForeignControlIDAndFailsCall). During
			// shutdown the local end is skipped, as for the run's end: shutdown's
			// hangup pass covers every live leg.
			if st.ControlID == "" && isLive(st.Status) && !m.sessions.stopping() {
				m.endLocally(ctx, st.ID, ReasonMediaFailed)
			}
			return nil, err
		}
		if !isLive(st.Status) {
			return nil, ErrCallUnavailable
		}
		// A start frame that bound with no recorded id is the proof Telnyx gave
		// for this leg. Record it, so a later local hangup can end the leg.
		if st.ControlID == "" {
			if _, err := m.Store.BindStreamControlID(ctx, st.ID, start.CallControlID, m.Now()); err != nil {
				m.scheduleSetupLoss(st.ID, err)
				return nil, fmt.Errorf("record stream control id: %w", err)
			}
		}
		// The owner may have opted out since the call was accepted. The stored
		// effective flag is cleared here, after the stream is authenticated and
		// bound, so the read paths before it stay read-only. The recording
		// decision already uses st.RecordEffective, so a failed clear is logged
		// and the stream continues.
		if _, err := m.Store.ClearRecordEffective(ctx, st.ID); err != nil && m.Logger != nil {
			m.Logger.Error("could not clear record_effective", "call_id", st.ID, "error", err.Error())
		}
		release, err := m.sessions.claim(st.ID)
		if err != nil {
			return nil, err
		}
		// buildSink owns release on every error path, so it is not called again.
		sink, err := m.buildSink(ctx, st, start, send, release)
		if err != nil {
			m.scheduleSetupLoss(st.ID, err)
			return nil, err
		}
		return sink, nil
	}
}

// scheduleSetupLoss starts the grace check for a live leg whose stream setup
// failed after the stream bound. The leg is up at Telnyx, so the call must not
// stay live with no media. ErrSessionActive is a second stream for a call that
// already has one, so it must not end the call. During shutdown HangupLive
// covers the leg instead.
func (m *Media) scheduleSetupLoss(callID string, err error) {
	if errors.Is(err, ErrSessionActive) || m.sessions.stopping() {
		return
	}
	m.scheduleStreamLossEnd(callID)
}

// endReason maps the end of a media run to the reason CallHarbor records when
// it hangs up the leg. The duration cap, the caller silence watchdog, any other
// run failure, and a clean provider close are distinct reasons.
func endReason(capped bool, runErr error) string {
	switch {
	case capped:
		return ReasonMaxDuration
	case errors.Is(runErr, voice.ErrCallerSilence):
		return ReasonCallerSilence
	case errors.Is(runErr, voice.ErrVoicemailReported):
		return ReasonVoicemailReported
	case runErr != nil:
		return ReasonMediaFailed
	default:
		return ReasonAISessionClosed
	}
}

// isLive reports whether a call can take media: the leg is placed and not yet
// ended.
func isLive(status string) bool {
	switch status {
	case "initiating", "ringing", "active":
		return true
	}
	return false
}

// buildSink resolves the AI session and attaches the bridge. The caller holds
// the per-call session claim. buildSink releases it on every error path, and on
// success attach releases it when the run ends, so the caller never releases.
func (m *Media) buildSink(ctx context.Context, st storage.MediaCall, start telnyx.Frame, send telnyx.Send, release func()) (telnyx.MediaSink, error) {
	// The provider format is the configured wire format. The leg format is
	// the stream's own start format; the bridge converts between them.
	format := m.Format
	prof, err := m.Resolver.Resolve(ctx, st.OwnerUserID, st.AIProfileID)
	if err != nil {
		release()
		m.failSetup(ctx, st.ID, ReasonAIDialFailed)
		return nil, fmt.Errorf("resolve ai profile: %w", err)
	}
	prof.Instructions, err = Render(prof.Instructions, st.BriefJSON, m.MaxBytes)
	if err != nil {
		release()
		reason := ReasonAIDialFailed
		if errors.Is(err, ErrInstructionsTooLarge) {
			reason = ReasonBriefTooLarge
		}
		m.failSetup(ctx, st.ID, reason)
		return nil, err
	}
	// Capabilities are resolved before any provider connection is opened, so an
	// unsupported protocol fails here without dialing. Setup failures end the
	// call through failSetup and release the claim exactly once.
	caps, err := realtime.For(prof.Protocol)
	if err != nil {
		release()
		m.failSetup(ctx, st.ID, ReasonCapabilityMismatch)
		return nil, err
	}
	// The two-party transcript is mandatory. Both protocols satisfy it: live_ws
	// natively, realtime_ws through out-of-band responses on the same session.
	sess, err := m.Dialers.Dial(ctx, prof, realtime.Requirements{Format: format, TwoPartyTranscript: true})
	if err != nil {
		release()
		reason := ReasonAIDialFailed
		if errors.Is(err, realtime.ErrCapability) {
			reason = ReasonCapabilityMismatch
		}
		m.failSetup(ctx, st.ID, reason)
		return nil, err
	}
	return m.attach(sess, st, start.Format, format, caps, send, release)
}

// attach builds the bridge and runs the voice session over it. Every error
// path closes the session and releases the claim, so no provider connection or
// session claim outlives a refused stream. On success the run owns release and
// calls it after the run's end is handled, so shutdown's wait covers the final
// local hangup too.
func (m *Media) attach(sess realtime.Session, st storage.MediaCall, leg, provider audio.Format, caps realtime.Capabilities, send telnyx.Send, release func()) (telnyx.MediaSink, error) {
	bridge, err := voicebridge.New(leg, provider, 5*time.Millisecond, 2*time.Second)
	if err != nil {
		_ = sess.Close()
		release()
		return nil, err
	}
	bridgeSink, err := telnyx.NewBridgeSink(bridge, send)
	if err != nil {
		_ = sess.Close()
		release()
		return nil, err
	}
	// One clock for the call: the recorder stamps frames with m.Now, so the sink
	// must read the same clock for its own timing and taps to agree.
	bridgeSink.SetClock(m.Now)
	// Every Telnyx error frame is logged with its code and title only. The
	// detail is provider text and is not logged.
	bridgeSink.OnError = func(f telnyx.Frame) {
		if m.Logger != nil {
			m.Logger.Warn("telnyx stream error frame", "call_id", st.ID,
				"code", f.ErrCode, "title", errorTitleClass(f.ErrTitle), "fatal", telnyx.FatalStreamError(f.ErrCode))
		}
	}
	ab, err := voicecall.NewAudioBridge(bridgeSink)
	if err != nil {
		_ = sess.Close()
		release()
		return nil, err
	}
	sink := ab.EventSink(nil)
	var rec *transcript.Recorder
	if m.Transcripts != nil {
		rec, err = transcript.New(transcript.Config{
			CallID: st.ID, OwnerUserID: st.OwnerUserID, Caps: caps, Store: m.Transcripts,
			Playout: ab.Playout, SourceOf: ab.SourceOf, Now: m.Now, Logger: m.Logger,
		})
		if err != nil {
			_ = sess.Close()
			release()
			return nil, err
		}
		ab.OnCut = rec.OnCut
		// The bridge tags audio before the recorder sees it, so both agree on
		// each event's playout source.
		sink = ab.EventSink(rec.Observe)
		rec.Start()
	}
	// The recording starts only after every fallible setup step above, so a
	// later error can never leave a live writer goroutine or a row stuck in
	// 'recording'. It starts before the run, so the first media frame is never
	// before its t0. One recorder per call: a second stream for a call that
	// already has a recording row creates nothing. A recording setup failure
	// never refuses the call: it runs untapped, and the failure is logged
	// without any call content. No media reaches the Tap before this returns,
	// because media is delivered only after the sink is returned.
	recCall, err := startRecording(context.Background(), m.Recording, st, leg, m.Now())
	if err != nil {
		recCall = nil
		if m.Logger != nil {
			m.Logger.Error("recording setup failed; call continues unrecorded", "call_id", st.ID, "error", err.Error())
		}
	}
	if recCall != nil {
		bridgeSink.Tap = recCall.rec
	}
	// The run is bound to the stream. Closing the stream cancels it, and
	// voice.Run always closes the session, so the provider connection ends
	// with the stream.
	runCtx, stop := context.WithCancel(context.Background())
	m.sessions.bindCancel(st.ID, stop)
	// streamClosed is set when the stream closes first: Telnyx closed it, the
	// caller's stream failed, or the endpoint closed it on a fatal frame. A run
	// that ends after that does not end the call at once. It schedules the
	// grace check, which ends a leg still live after the grace.
	stream := &stoppingSink{BridgeSink: bridgeSink, stop: stop}
	go func() {
		// Deferred in this order: stop runs first, then release, so the claim
		// is freed only after the run and its local hangup have finished.
		defer release()
		defer stop()
		if recCall != nil {
			// Deferred before the transcript close, so it runs after it and before
			// the claim is released. The recorder finishes only after the run ends.
			defer func() {
				if err := recCall.Finish(context.Background(), m.Now(), unconfirmedPlayout(bridgeSink), m.Now); err != nil && m.Logger != nil {
					m.Logger.Error("recording finalize failed", "call_id", st.ID, "error", err.Error())
				}
			}()
		}
		if rec != nil {
			// Deferred last, so it runs first: after the run and any local
			// hangup, before the claim is released, so shutdown's wait covers
			// the final transcript write while the store is open. No event or
			// cut reaches the recorder once the run has returned.
			defer func() {
				if err := rec.Close(context.Background()); err != nil && m.Logger != nil {
					// Log without transcript content. The call's transcript
					// stays unfinalized, which the service reports.
					m.Logger.Error("transcript final write failed", "call_id", st.ID, "error", err.Error())
				}
			}()
		}
		// One clock for the call: the engine's silence and voicemail timers and
		// the sink's frame stamps all read m.Now.
		opts := voice.Options{Caps: caps, SilenceTimeout: SilenceTimeout, Now: m.Now}
		res, capped, runErr := Run(runCtx, sess, ab, sink, opts, time.Duration(st.MaxDurationSecs)*time.Second)
		// The classified close reason is diagnostic only. It is a fixed value,
		// never provider text, and it is logged for a provider close even when
		// the close was normal, so an expired session is visible in logs.
		if m.Logger != nil && (runErr != nil || res.Closed) {
			attrs := []any{"call_id", st.ID, "close_reason", res.CloseReason}
			if runErr != nil {
				attrs = append(attrs, "error", runErr.Error())
			}
			m.Logger.Info("call media ended", attrs...)
		}

		// Shutdown cancels the run, so its end is not a call end, and shutdown's
		// HangupLive ends every live leg. The run must not record a reason that
		// is not true.
		if m.sessions.stopping() {
			return
		}
		// The grace check found the leg gone at Telnyx and cancelled this run.
		// Telnyx already reports the leg down, so nothing is recorded and no
		// hangup is sent, and no further check is scheduled.
		if m.sessions.legGone(st.ID) {
			return
		}
		if stream.streamClosed.Load() {
			// The stream closed first, so Telnyx or the caller ended the media. The
			// leg may still be up: a stream the provider closed is not a call end.
			// After the grace the leg is ended unless its webhook has ended it.
			m.scheduleStreamLossEnd(st.ID)
			return
		}
		// Telnyx does not know the AI session ended, so the leg stays up unless
		// CallHarbor hangs it up. Every run end that is not a stream close does.
		m.endLocally(context.WithoutCancel(runCtx), st.ID, endReason(capped, runErr))
	}()
	return stream, nil
}

// errorTitleClass returns the provider error title when it is one of the
// documented titles, and "other" otherwise. Provider text is free text, so an
// unknown title is never logged.
func errorTitleClass(title string) string {
	switch title {
	case "unknown_error", "malformed_frame", "invalid_media", "rate_limit_reached":
		return title
	default:
		return "other"
	}
}

// StreamLossGrace is how long a live leg may stay up after its media stream is
// gone before CallHarbor ends it. Telnyx's own signed events arrive within it:
// call.hangup for a normal end, which then keeps its real outcome. Only a leg
// still live after the grace is ended, with ReasonMediaFailed.
const StreamLossGrace = 3 * time.Second

// graceOrDefault returns the configured grace, or StreamLossGrace when unset.
func (m *Media) graceOrDefault() time.Duration {
	if m.Grace > 0 {
		return m.Grace
	}
	return StreamLossGrace
}

// scheduleStreamLossEnd schedules one delayed local end for callID. It runs in
// its own goroutine, tracked so shutdown waits for it, and it is cancelled by
// shutdown without a hangup, because HangupLive covers the live leg then. The
// delayed check acts only on a call that is still live, so duplicate triggers
// and a late call.hangup make it a no-op.
func (m *Media) scheduleStreamLossEnd(callID string) {
	done, ok := m.sessions.trackTimer()
	if !ok {
		return
	}
	go func() {
		defer done()
		t := time.NewTimer(m.graceOrDefault())
		defer t.Stop()
		select {
		case <-t.C:
		case <-m.sessions.shutdownSignal():
			return
		}
		if m.sessions.stopping() {
			return
		}
		// A late call.hangup keeps its own outcome. If Telnyx says the leg is
		// already gone, the local end is skipped: the call.hangup webhook or the
		// reconciliation path finishes the call. The AI session is cancelled
		// with the gone mark, so the run ends without recording a reason.
		if m.providerReportsLegGone(callID) {
			m.sessions.cancelLegGone(callID)
			return
		}
		if m.sessions.stopping() {
			return
		}
		m.endLocally(context.Background(), callID, ReasonMediaFailed)
		// Once the leg is ended, its AI session must close too. A stream that
		// is still open is cancelled, so no session outlives the ended leg.
		m.sessions.cancelCall(callID)
	}()
}

// legStatusTimeout bounds the grace-time status read at Telnyx.
const legStatusTimeout = 2 * time.Second

// providerReportsLegGone asks Telnyx, through LegGone, whether the leg is
// gone. It loads the live leg first, so a call that is no longer live is not
// read. The read is bounded by legStatusTimeout and cancelled by shutdown.
func (m *Media) providerReportsLegGone(callID string) bool {
	if m.LegGone == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), legStatusTimeout)
	defer cancel()
	go func() {
		select {
		case <-m.sessions.shutdownSignal():
			cancel()
		case <-ctx.Done():
		}
	}()
	leg, ok, err := m.Store.LoadLiveLeg(ctx, callID)
	if err != nil || !ok {
		return false
	}
	return m.LegGone(ctx, leg)
}

// OnStreamEnded is called by the webhook path after a committed streaming.stopped
// or streaming.failed. Telnyx still reports the leg's state, so the media loss
// starts the same grace as a stream the provider closed. It is a no-op for a
// call that is no longer live, through endLocally's conditional move.
func (m *Media) OnStreamEnded(callID string) {
	m.scheduleStreamLossEnd(callID)
}

// stoppingSink is the bridge sink with two extra duties. When the stream closes,
// it cancels the voice run, so the session is torn down with the stream. It
// also records that the stream closed first, so the run's end is not mistaken
// for a CallHarbor-side end.
type stoppingSink struct {
	*telnyx.BridgeSink
	stop         context.CancelFunc
	streamClosed atomic.Bool
}

func (s *stoppingSink) Close() error {
	s.streamClosed.Store(true)
	s.stop()
	return s.BridgeSink.Close()
}

// failSetup ends a call whose AI session could not start. The Telnyx leg is
// already up, so it is ended the same way a running call is: ending, then one
// hangup. This runs on a setup path, which the frame loop may cancel during
// shutdown. During shutdown the local end is skipped, matching the run
// goroutine: HangupLive ends every live leg, and a reason written now would not
// be true. A setup cancelled by the stream ending (a Telnyx stop or a client
// disconnect) is not an AI failure either: its ctx is done, so the local end is
// skipped and the error reaches scheduleSetupLoss, whose grace check ends the
// leg only if Telnyx still reports it live.
func (m *Media) failSetup(ctx context.Context, callID, reason string) {
	if m.sessions.stopping() || ctx.Err() != nil {
		return
	}
	m.endLocally(ctx, callID, reason)
}

// endLocally is the one path by which CallHarbor ends a live call. It moves the
// call to ending with reason, then sends one best-effort Telnyx hangup with the
// owner's key. The call stays in ending if the hangup fails. The later
// call.hangup webhook moves it to ended. Calls that are not live are left alone.
func (m *Media) endLocally(ctx context.Context, callID, reason string) {
	leg, ok, err := m.Store.BeginLocalHangup(ctx, callID, reason, m.Now())
	if err != nil {
		if m.Logger != nil {
			m.Logger.Error("could not end call locally", "call_id", callID, "reason", reason, "error", err.Error())
		}
		return
	}
	if !ok {
		return
	}
	if leg.ControlID == "" || m.Hangup == nil {
		// No control id means Telnyx never connected the leg to this call, so
		// there is nothing to hang up. ending stays, and the call is not left live.
		return
	}
	if err := m.Hangup(ctx, leg); err != nil {
		if m.Logger != nil {
			m.Logger.Warn("local hangup failed; call stays ending", "call_id", callID, "reason", reason, "error", err.Error())
		}
		return
	}
	if m.Logger != nil {
		m.Logger.Info("local hangup sent", "call_id", callID, "reason", reason)
	}
}
