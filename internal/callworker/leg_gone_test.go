package callworker

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
)

// fixedLegs answers every leg with one hanger.
type fixedLegs struct{ h Hanger }

func (f fixedLegs) LegHanger(context.Context, storage.LiveCallLeg) (Hanger, error) {
	return f.h, nil
}

// TestLegGoneOnlyForDefinitiveProviderAnswers pins the grace check's narrow
// "gone" rule. Only is_alive false or not-found skips the local end. A 422, any
// other error, or a leg with no control id ends the leg, because a wrong skip
// would leave a live leg up and billed.
func TestLegGoneOnlyForDefinitiveProviderAnswers(t *testing.T) {
	leg := storage.LiveCallLeg{ID: "call_1", ControlID: "v3:ctl"}
	cases := []struct {
		name   string
		status telnyx.CallStatus
		err    error
		want   bool
	}{
		{"not alive", telnyx.CallStatus{IsAlive: false}, nil, true},
		{"alive", telnyx.CallStatus{IsAlive: true}, nil, false},
		{"not found", telnyx.CallStatus{}, telnyx.ErrNotFound, true},
		{"422 is not gone", telnyx.CallStatus{}, &telnyx.APIError{Method: "GET", Path: "/calls/x", Status: 422}, false},
		{"500 is not gone", telnyx.CallStatus{}, &telnyx.APIError{Method: "GET", Path: "/calls/x", Status: 500}, false},
		{"transport error is not gone", telnyx.CallStatus{}, fmt.Errorf("dial tcp: %w", errors.New("refused")), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &scriptHanger{status: c.status, statErr: c.err}
			got := LegGoneFunc(fixedLegs{h: h})(context.Background(), leg)
			if got != c.want {
				t.Fatalf("gone = %v, want %v", got, c.want)
			}
		})
	}
}

// TestLegGoneFalseWithoutClientOrControlID ends the leg when the client cannot
// be resolved or the leg has no control id to ask about.
func TestLegGoneFalseWithoutClientOrControlID(t *testing.T) {
	if LegGoneFunc(nil)(context.Background(), storage.LiveCallLeg{ControlID: "v3:ctl"}) {
		t.Fatal("nil resolver reported gone")
	}
	h := &scriptHanger{status: telnyx.CallStatus{IsAlive: false}}
	if LegGoneFunc(fixedLegs{h: h})(context.Background(), storage.LiveCallLeg{}) {
		t.Fatal("leg without a control id reported gone")
	}
	if h.checks != 0 {
		t.Fatal("status was read for a leg without a control id")
	}
}
