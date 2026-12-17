package callstream

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
)

// bindFailStore is a Store for a live call with no recorded control id. Binding
// the stream's control id fails, after the start frame has named the call. The
// leg is live until BeginLocalHangup moves it, and it records the reason.
type bindFailStore struct {
	call    storage.MediaCall
	bindErr error
	mu      sync.Mutex
	reasons []string
}

func (s *bindFailStore) LoadCallForMedia(context.Context, string) (storage.MediaCall, error) {
	return s.call, nil
}

func (s *bindFailStore) BindStreamControlID(context.Context, string, string, time.Time) (bool, error) {
	return false, s.bindErr
}

func (s *bindFailStore) ClearRecordEffective(context.Context, string) (bool, error) {
	return false, nil
}

func (s *bindFailStore) LoadLiveLeg(context.Context, string) (storage.LiveCallLeg, bool, error) {
	return storage.LiveCallLeg{ID: s.call.ID, ControlID: ""}, true, nil
}

func (s *bindFailStore) BeginLocalHangup(_ context.Context, _, reason string, _ time.Time) (storage.LiveCallLeg, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reasons = append(s.reasons, reason)
	return storage.LiveCallLeg{ID: s.call.ID}, true, nil
}

func (s *bindFailStore) endReasons() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reasons...)
}

// A bind failure after a start frame names a call with no recorded control id
// leaves a live leg with no media. The stream is refused, and the grace check
// ends the call with media_failed (#201, S2). Shutdown and a second session are
// the only exceptions, and neither applies here.
func TestBindStoreFailureAfterStartEndsLiveCall(t *testing.T) {
	store := &bindFailStore{
		call:    storage.MediaCall{ID: "call_bindfail", OwnerUserID: "alice", Status: "active"},
		bindErr: errors.New("bind store unavailable"),
	}
	m := &Media{
		Store:  store,
		Now:    time.Now,
		Grace:  50 * time.Millisecond,
		Hangup: func(context.Context, storage.LiveCallLeg) error { return nil },
	}
	start := telnyx.Frame{
		CallControlID: "ctl-bind",
		ClientState:   base64.StdEncoding.EncodeToString([]byte("call_bindfail")),
	}
	_, err := m.sinkFactory(storage.MediaCall{ID: "call_bindfail"})(context.Background(), start, nil)
	if !errors.Is(err, store.bindErr) {
		t.Fatalf("sinkFactory error = %v, want the bind store error", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := store.endReasons(); len(got) > 0 {
			if got[0] != ReasonMediaFailed {
				t.Fatalf("end reason = %q, want %q", got[0], ReasonMediaFailed)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("bind failure after start did not end the call after the grace")
}
