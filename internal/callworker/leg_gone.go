package callworker

import (
	"context"
	"errors"

	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
)

// LegGoneFunc returns the grace check's view of one leg at Telnyx, read with the
// owner's key through the same StatusChecker reconciliation uses. It reports
// true only when Telnyx says the leg is gone: is_alive false, or not found. A
// 422, any other error, an unresolvable client, or a client that cannot read
// status all report false, so the caller ends the leg. A wrong skip would leave
// a live leg up and billed, so the predicate is narrow.
func LegGoneFunc(res LegResolver) func(ctx context.Context, leg storage.LiveCallLeg) bool {
	return func(ctx context.Context, leg storage.LiveCallLeg) bool {
		if res == nil || leg.ControlID == "" {
			return false
		}
		h, err := res.LegHanger(ctx, leg)
		if err != nil {
			return false
		}
		sc, ok := h.(StatusChecker)
		if !ok {
			return false
		}
		st, err := sc.GetCallStatus(ctx, leg.ControlID)
		if errors.Is(err, telnyx.ErrNotFound) {
			return true
		}
		return err == nil && !st.IsAlive
	}
}
