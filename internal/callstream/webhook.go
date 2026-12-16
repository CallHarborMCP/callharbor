package callstream

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/call"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
)

// webhookTolerance bounds how far a signed webhook timestamp may drift.
const webhookTolerance = 5 * time.Minute

// maxVerifiers bounds the verifier cache. Each entry is one profile public key.
// Eviction is safe because a verifier is cheap to rebuild from its key.
const maxVerifiers = 64

// orphanHangupTimeout bounds the best-effort hangup a webhook sends for a leg
// that CallHarbor no longer tracks as live.
const orphanHangupTimeout = 10 * time.Second

// Webhooks serves the per-call Telnyx webhook. The verifier is keyed by the
// telephony profile's public key and cached per key, so many calls on one
// profile share one verifier and its replay state.
type Webhooks struct {
	receipts  ReceiptStore
	now       func() time.Time
	hangup    LegHangup
	logger    *slog.Logger
	mu        sync.Mutex
	verifiers map[string]*telnyx.Verifier
	order     []string

	// MediaEnded is called after a committed streaming.stopped or
	// streaming.failed for callID. It runs outside the transaction and must not
	// block. Media sets it to schedule the grace check that ends a leg whose
	// stream is gone. Nil means no check is scheduled.
	MediaEnded func(callID string)

	// hangupMu guards stopped and inflight. Once stopped, no orphan hangup
	// starts; inflight counts the ones already running.
	hangupMu sync.Mutex
	stopped  bool
	inflight sync.WaitGroup
}

// Refuse stops new orphan hangups from starting. Running ones are not touched:
// Wait waits for them. Shutdown calls Refuse when it begins, so an orphan hangup
// never starts after the shutdown hangup pass has taken over.
func (w *Webhooks) Refuse() {
	w.hangupMu.Lock()
	defer w.hangupMu.Unlock()
	w.stopped = true
}

// Wait waits, up to ctx, for the orphan hangups already running. Shutdown calls
// it before the store closes, so none touches a closed store.
func (w *Webhooks) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		w.inflight.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// enterHangup registers one orphan hangup. It reports false once Refuse has run.
// The check and the registration share hangupMu, so Stop never misses one.
func (w *Webhooks) enterHangup() bool {
	w.hangupMu.Lock()
	defer w.hangupMu.Unlock()
	if w.stopped {
		return false
	}
	w.inflight.Add(1)
	return true
}

func (w *Webhooks) exitHangup() {
	w.inflight.Done()
}

// ReceiptStore is the durable dedupe gate. *storage.Store satisfies it.
type ReceiptStore interface {
	RecordWebhookOnce(ctx context.Context, provider, eventID string, receivedAt time.Time, process func(ctx context.Context, tx *sql.Tx) error) (bool, error)
}

// NewWebhooks returns the webhook handler set. receipts and now are required.
// hangup ends a leg that a webhook finds still alive after its call ended. nil
// disables that step, and the leg is then only logged.
func NewWebhooks(receipts ReceiptStore, now func() time.Time, hangup LegHangup, logger *slog.Logger) (*Webhooks, error) {
	if receipts == nil || now == nil {
		return nil, errors.New("callstream: webhooks require receipts and a clock")
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Webhooks{receipts: receipts, now: now, hangup: hangup, logger: logger,
		verifiers: map[string]*telnyx.Verifier{}}, nil
}

// Verifier returns the cached verifier for one public key (base64, as stored
// on the telephony profile). A key that does not parse is refused. The cache is
// keyed by the raw key bytes and holds at most maxVerifiers keys.
func (w *Webhooks) Verifier(publicKeyB64 string) (*telnyx.Verifier, error) {
	raw, err := telnyx.ParsePublicKey(publicKeyB64)
	if err != nil {
		return nil, err
	}
	cacheKey := string(raw)
	w.mu.Lock()
	defer w.mu.Unlock()
	if v, ok := w.verifiers[cacheKey]; ok {
		return v, nil
	}
	v, err := telnyx.NewVerifier(raw, webhookTolerance, w.now)
	if err != nil {
		return nil, err
	}
	if len(w.order) >= maxVerifiers {
		delete(w.verifiers, w.order[0])
		w.order = w.order[1:]
	}
	w.verifiers[cacheKey] = v
	w.order = append(w.order, cacheKey)
	return v, nil
}

// KeyLookup returns the telephony profile's webhook public key for a call. It
// is read per request, so a rotated key on the profile takes effect.
type KeyLookup func(ctx context.Context, callID string) (string, error)

// Handler returns the webhook handler for one request path. The call id comes
// from the path, and the verifier comes from the call's profile key. Every
// verification happens before any state change.
func (w *Webhooks) Handler(lookup KeyLookup) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		callID := r.PathValue("call_id")
		if callID == "" {
			http.NotFound(rw, r)
			return
		}
		key, err := lookup(r.Context(), callID)
		if err != nil {
			// Before the signature is checked, an unknown call looks the same
			// as any other refusal: no information about which.
			http.Error(rw, "unauthorized", http.StatusUnauthorized)
			return
		}
		v, err := w.Verifier(key)
		if err != nil {
			http.Error(rw, "unauthorized", http.StatusUnauthorized)
			return
		}
		var out dispatchOut
		ingress, err := telnyx.NewWebhookIngress(v, w.receipts, w.dispatch(callID, &out))
		if err != nil {
			http.Error(rw, "unavailable", http.StatusServiceUnavailable)
			return
		}
		// call.cost is a cost write, not a state transition. It gets its own
		// dispatch, with the same binding and receipt dedup.
		ingress.WithCost(w.CostDispatch(callID))
		sr := &statusRecorder{ResponseWriter: rw, status: http.StatusOK}
		ingress.ServeHTTP(sr, r)
		// A 200 means the receipt committed. A 500 means it rolled back, and
		// Telnyx will retry, so no hangup is sent for a write that did not happen.
		if sr.status != http.StatusOK {
			return
		}
		if out.orphan != nil {
			w.hangupOrphan(r, *out.orphan)
		}
		if out.mediaEnded {
			w.logger.Info("telnyx media stream ended", "call_id", callID,
				"event", out.mediaType, "failure_class", out.mediaClass)
			if w.MediaEnded != nil {
				w.MediaEnded(callID)
			}
		}
	})
}

// dispatchOut carries what one committed webhook asks for after its transaction.
// Both fields are decided inside the transaction and acted on only after a 200.
type dispatchOut struct {
	orphan     *storage.LiveCallLeg
	mediaEnded bool
	// mediaType and mediaClass are logged after commit: the event type and a
	// fixed failure class, never the provider's free text.
	mediaType  string
	mediaClass string
}

// statusRecorder remembers the status the ingress wrote, so the handler can
// tell a committed webhook from a rolled-back one.
type statusRecorder struct {
	http.ResponseWriter
	status  int
	written bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.written {
		s.status = code
		s.written = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if !s.written {
		s.status = http.StatusOK
		s.written = true
	}
	return s.ResponseWriter.Write(b)
}

// hangupOrphan sends one best-effort hangup for a leg after its webhook has
// committed. It runs outside the transaction, under a bounded timeout that is
// detached from the request, so a client disconnect does not cancel it.
//
// It is counted in w.inflight, so shutdown can wait for it before the store
// closes. Refuse runs after the HTTP drain, so only a handler still running
// past the drain deadline is refused. The shutdown hangup pass covers live
// legs only, not these terminal calls; such a leg relies on a later Telnyx
// event or its time_limit_secs.
func (w *Webhooks) hangupOrphan(r *http.Request, leg storage.LiveCallLeg) {
	if w.hangup == nil {
		w.logger.Warn("leg ended by webhook but hangup is not configured", "call_id", leg.ID)
		return
	}
	if !w.enterHangup() {
		w.logger.Info("orphan hangup skipped: shutdown passed the drain deadline", "call_id", leg.ID)
		return
	}
	defer w.exitHangup()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), orphanHangupTimeout)
	defer cancel()
	if err := w.hangup(ctx, leg); err != nil {
		w.logger.Warn("hangup of orphaned leg failed", "call_id", leg.ID, "error", err.Error())
		return
	}
	w.logger.Info("hangup sent for orphaned leg", "call_id", leg.ID)
}

// dispatch applies one verified signal to its call. The event's client_state
// must name the URL's call, and the event's control id must match the stored
// one. Those refusals, and an unknown call, are permanent: they return
// ErrRejectedEvent, so nothing is written and Telnyx is answered 200.
//
// Two effects reach past the signal itself, and both are decided here but
// performed after commit:
//   - A leg whose control id is not yet recorded takes this event's id when the
//     call is initiating or failed. A failed call whose dial was never
//     confirmed can still have placed the leg, and the id makes the leg
//     traceable.
//   - A non-hangup event for a call already ended or failed names a leg that
//     is still alive at Telnyx. It is recorded in *orphan for one hangup.
func (w *Webhooks) dispatch(callID string, out *dispatchOut) telnyx.Dispatch {
	inner := w.apply(callID, out)
	return func(ctx context.Context, tx *sql.Tx, ev telnyx.WebhookEvent, sig call.Signal) error {
		err := inner(ctx, tx, ev, sig)
		if err != nil {
			// A failed or rejected write schedules nothing: no orphan hangup and
			// no grace check come from a signal that did not commit.
			*out = dispatchOut{}
		}
		if errors.Is(err, telnyx.ErrRejectedEvent) {
			// Permanent: Telnyx gets 200 and stops retrying. Logged here, with the
			// class only. The message holds no secrets, tokens or brief content.
			w.logger.Warn("webhook event rejected", "call_id", callID, "reason", err.Error())
		} else if err != nil {
			w.logger.Error("webhook dispatch failed; provider will retry", "call_id", callID, "error", err.Error())
		}
		return err
	}
}

// failureClass maps a Telnyx streaming failure reason to a fixed class for the
// log. Unknown and empty reasons map to "other": the provider text itself is
// never logged, because it is free text. Reasons with a parameter, such as
// rtp_streaming_create_failed:..., are matched on their prefix.
func failureClass(reason string) string {
	switch {
	case reason == "":
		return "none"
	case reason == "connection_failed":
		return "connection_failed"
	case reason == "disconnected":
		return "disconnected"
	case reason == "disconnected_no_reconnect":
		return "disconnected_no_reconnect"
	case strings.HasPrefix(reason, "rtp_streaming_create_failed"):
		return "rtp_streaming_create_failed"
	default:
		return "other"
	}
}

// apply is the state change for one verified signal. dispatch wraps it for
// logging.
func (w *Webhooks) apply(callID string, out *dispatchOut) telnyx.Dispatch {
	return func(ctx context.Context, tx *sql.Tx, ev telnyx.WebhookEvent, sig call.Signal) error {
		*out = dispatchOut{}
		cur, err := storage.ReadCallForSignal(ctx, tx, callID)
		if errors.Is(err, storage.ErrCallNotFound) {
			return rejectClass(classUnknownCall, "unknown call")
		}
		if err != nil {
			return err
		}
		// client_state binds the event to this call before a control id is
		// recorded. Once the leg is bound, the control id is the proof, so an
		// event without client_state is still accepted. An event that names
		// another call is refused either way.
		stateCall := clientStateOf(ev.ClientState)
		if stateCall != "" && stateCall != callID {
			return rejectClass(classClientState, "client_state names another call")
		}
		if cur.ProviderCallControlID == "" && stateCall != callID {
			return rejectClass(classClientState, "no recorded control id and client_state does not name this call")
		}
		if cur.Status == string(call.Queued) {
			// A call that was never dialed cannot have a live leg.
			return rejectClass(classNeverDialed, "call was never dialed")
		}
		terminal := cur.Status == string(call.Ended) || cur.Status == string(call.Failed)
		firstControlID := cur.ProviderCallControlID == "" && sig.ProviderCallControlID != ""
		if firstControlID {
			if err := storage.RecordCallControlID(ctx, tx, callID, sig.ProviderCallControlID, w.now()); err != nil {
				return rejectOrFault(err)
			}
			cur.ProviderCallControlID = sig.ProviderCallControlID
		}
		ob := rebuild(cur)
		changed, err := ob.Apply(sig)
		if err != nil {
			return rejectOrFault(fmt.Errorf("apply signal: %w", err))
		}
		if changed {
			if err := storage.WriteCallSignal(ctx, tx, cur, string(ob.State), string(sig.Kind),
				string(ob.Reason), sig.EventID, ob.ProviderCallControlID, w.now()); err != nil {
				return err
			}
		}
		// A media-ended event moves no state. Once it passes dedup and binding it
		// is accepted, and after commit the media service decides whether a
		// still-live leg needs a local end. The orphan rule below applies to it
		// like any non-hangup event on a terminal call.
		if sig.Kind == call.KindMediaEnded {
			out.mediaEnded = true
			out.mediaType = ev.Type
			out.mediaClass = failureClass(ev.FailureReason)
		}
		// An orphan is a leg Telnyx may still carry: its call is terminal, it has
		// a control id, and no call.hangup for it has been seen. A non-hangup
		// event for such a call sends the hangup, so a failed request is retried
		// by the next event (the leg stays orphaned until Telnyx confirms the
		// hangup). A hangup event records that Telnyx has confirmed it, so the
		// marker stops every later hangup.
		cid := cur.ProviderCallControlID
		if terminal && cid != "" && sig.Kind == call.KindHangup && !cur.HangupSeen {
			// The leg is ending. Record that so no later event sends a hangup.
			if err := storage.RecordHangupSeen(ctx, tx, cur, sig.EventID, w.now()); err != nil {
				return err
			}
		}
		if terminal && cid != "" && sig.Kind != call.KindHangup && !cur.HangupSeen {
			out.orphan = &storage.LiveCallLeg{ID: cur.ID, OwnerUserID: cur.OwnerUserID,
				TelephonyProfileID: cur.TelephonyProfileID, TelephonyOwnerUserID: cur.TelephonyOwnerUserID,
				ControlID: cid}
		}
		return nil
	}
}

// Reason classes for a permanent rejection. They are logged with the call id,
// and carry no secrets, tokens or brief content.
const (
	classUnknownCall = "unknown_call"
	classClientState = "client_state_mismatch"
	classNeverDialed = "never_dialed"
	classForeignLeg  = "foreign_control_id"
)

// rejectClass wraps ErrRejectedEvent with a reason class and a short detail.
// The detail is fixed text written in this file, never input from the event.
func rejectClass(class, detail string) error {
	return fmt.Errorf("%w: %s: %s", telnyx.ErrRejectedEvent, class, detail)
}

// rejectOrFault maps a signal refusal to ErrRejectedEvent. A control id that
// belongs to another call or leg is permanent; anything else keeps its error
// and is retried.
func rejectOrFault(err error) error {
	if errors.Is(err, call.ErrForeignProvider) || errors.Is(err, storage.ErrCallForeignProvider) {
		return rejectClass(classForeignLeg, "control id belongs to another leg")
	}
	return err
}

// rebuild returns the call's position from its stored row. The stored status
// and reason are the only state; the state machine derives the rest.
func rebuild(cur storage.CallSignalState) *call.Outbound {
	ob := call.NewOutbound(cur.ID)
	ob.State = call.State(cur.Status)
	ob.Reason = call.Reason(cur.ReasonCode)
	ob.ProviderCallControlID = cur.ProviderCallControlID
	return ob
}
