package voice

import (
	"context"
	"errors"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// declineSession is a fake session that also declines client delegations. It
// fails the decline write with declineErr.
type declineSession struct {
	*fakeSession
	declineErr error
	declined   []string
}

func (s *declineSession) DeclineDelegation(_ context.Context, delegationID string) error {
	s.declined = append(s.declined, delegationID)
	return s.declineErr
}

// A failed decline write is a provider transport failure: the socket is unusable,
// so the run ends as a disconnect rather than finishing as a clean call.
func TestEngineDeclineWriteErrorEndsRun(t *testing.T) {
	sess := &declineSession{fakeSession: newFakeSession(), declineErr: errors.New("socket write failed")}
	br := newFakeBridge()
	sess.events <- realtime.Event{Kind: realtime.EventDelegation, DelegationID: "del_1"}
	sess.events <- realtime.Event{Kind: realtime.EventClosed, CloseReason: "close_requested"}

	_, err := Run(context.Background(), sess, br, nil)
	if !errors.Is(err, realtime.ErrDisconnected) {
		t.Fatalf("Run = %v, want ErrDisconnected from the failed decline", err)
	}
	if len(sess.declined) != 1 || sess.declined[0] != "del_1" {
		t.Fatalf("declined = %v, want exactly [del_1]", sess.declined)
	}
}
