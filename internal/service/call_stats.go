package service

import (
	"context"
	"fmt"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// MinStatsDays and MaxStatsDays bound the days window of the call statistics.
const (
	MinStatsDays = 1
	MaxStatsDays = 3650
)

// CallStatsResult is the statistics response. Days and Since are null for an
// all-time read. TechnicalStatus and TaskOutcome always carry every key.
// ConnectedCalls is connected talk and is not task success.
type CallStatsResult struct {
	Days            *int           `json:"days"`
	Since           *string        `json:"since"`
	TotalCalls      int            `json:"total_calls"`
	TechnicalStatus map[string]int `json:"technical_status"`
	ConnectedCalls  int            `json:"connected_calls"`
	TaskOutcome     map[string]int `json:"task_outcome"`
	Cost            CallStatsCost  `json:"cost"`
}

// CallStatsCost is the cost summary. Confirmed and Estimated are per currency,
// sorted by currency. Amounts are decimal strings.
type CallStatsCost struct {
	Confirmed        []CostTotalView `json:"confirmed"`
	Estimated        []CostTotalView `json:"estimated"`
	UnavailableCalls int             `json:"unavailable_calls"`
}

// CostTotalView is one currency's total and the number of calls it sums.
type CostTotalView struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
	Calls    int    `json:"calls"`
}

// CallStats returns the caller's statistics. days is 0 for all time, otherwise
// 1 to 3650: the window is created_at at or after now minus days, on the
// service clock. Any other value is invalid input.
func (s *Service) CallStats(ctx context.Context, actor Actor, days int) (CallStatsResult, error) {
	if err := actor.Require(ScopeRead); err != nil {
		return CallStatsResult{}, err
	}
	if days != 0 && (days < MinStatsDays || days > MaxStatsDays) {
		return CallStatsResult{}, invalidInput("days must be an integer from %d to %d", MinStatsDays, MaxStatsDays)
	}
	filter := storage.CallStatsFilter{OwnerUserID: actor.UserID}
	res := CallStatsResult{}
	if days > 0 {
		since := s.now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
		filter.Since = since
		d := days
		res.Days = &d
		formatted := since.Format(storageTimeLayout)
		res.Since = &formatted
	}
	st, err := s.store.CallStats(ctx, filter)
	if err != nil {
		return CallStatsResult{}, internal(fmt.Errorf("call stats: %w", err))
	}
	res.TotalCalls = st.TotalCalls
	res.TechnicalStatus = st.TechnicalStatus
	res.ConnectedCalls = st.ConnectedCalls
	res.TaskOutcome = st.TaskOutcome
	res.Cost = CallStatsCost{
		Confirmed:        costTotalViews(st.Confirmed),
		Estimated:        costTotalViews(st.Estimated),
		UnavailableCalls: st.UnavailableCalls,
	}
	return res, nil
}

func costTotalViews(in []storage.CostTotal) []CostTotalView {
	out := make([]CostTotalView, 0, len(in))
	for _, t := range in {
		out = append(out, CostTotalView{
			Currency: t.Currency,
			Amount:   config.FormatMicros(t.Micros),
			Calls:    t.Calls,
		})
	}
	return out
}
