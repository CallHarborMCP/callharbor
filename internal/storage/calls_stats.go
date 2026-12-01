package storage

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// CallStatsFilter bounds a statistics read to one owner and, when Since is
// non-zero, to calls created at or after Since.
type CallStatsFilter struct {
	OwnerUserID string
	Since       time.Time
}

// CostTotal is one currency's sum of cost figures and the number of calls that
// contributed to it.
type CostTotal struct {
	Currency string
	Micros   int64
	Calls    int
}

// CallStats is the owner's aggregate over the filtered calls. Every status and
// outcome key is present, with zero counts, so callers never see a missing key.
type CallStats struct {
	TotalCalls      int
	TechnicalStatus map[string]int
	// ConnectedCalls counts calls with an answered event. It is connected
	// talk, not task success.
	ConnectedCalls int
	// TaskOutcome counts by recorded outcome. The pending key counts calls with
	// no outcome recorded.
	TaskOutcome map[string]int
	// Confirmed sums provider-reported success costs, one entry per currency,
	// sorted by currency.
	Confirmed []CostTotal
	// Estimated sums recorded estimates for calls with no confirmed cost, one
	// entry per currency, sorted by currency.
	Estimated []CostTotal
	// UnavailableCalls counts calls with neither a confirmed nor an estimated cost.
	UnavailableCalls int
}

// costClassSQL is the per-call classification, one row per owner call. It is
// costView in SQL: a provider success with amount and currency is confirmed;
// otherwise a recorded estimate with amount and currency is estimated; otherwise
// unavailable. The parity test pins it against costView.
//
// Three sub-expressions name the same predicate: the provider figure is usable
// only when it is a success with amount and currency, and the estimate only when
// its status is estimated with amount and currency.
const costClassSQL = `
	SELECT c.id,
		c.status,
		COALESCE(c.outcome, '') AS outcome,
		EXISTS (SELECT 1 FROM call_events e
			WHERE e.call_id = c.id AND e.owner_user_id = c.owner_user_id AND e.kind = 'answered') AS answered,
		CASE
			WHEN c.provider_cost_status = 'success' AND c.provider_cost_amount_micros IS NOT NULL
				AND c.provider_cost_currency IS NOT NULL AND c.provider_cost_currency != '' THEN 'confirmed'
			WHEN c.cost_status = 'estimated' AND c.cost_amount_micros IS NOT NULL
				AND c.cost_currency IS NOT NULL AND c.cost_currency != '' THEN 'estimated'
			ELSE 'unavailable'
		END AS cost_class,
		CASE
			WHEN c.provider_cost_status = 'success' AND c.provider_cost_amount_micros IS NOT NULL
				AND c.provider_cost_currency IS NOT NULL AND c.provider_cost_currency != '' THEN c.provider_cost_currency
			ELSE c.cost_currency
		END AS cost_currency,
		CASE
			WHEN c.provider_cost_status = 'success' AND c.provider_cost_amount_micros IS NOT NULL
				AND c.provider_cost_currency IS NOT NULL AND c.provider_cost_currency != '' THEN c.provider_cost_amount_micros
			ELSE c.cost_amount_micros
		END AS cost_micros
	FROM calls c
	WHERE c.owner_user_id = ? AND (? = 0 OR c.created_at >= ?)`

// CallStats aggregates the owner's calls. Only the owner's rows are read, and the
// time window applies to created_at. Each row is classified once, then grouped,
// so the work is one scan per filter.
func (s *Store) CallStats(ctx context.Context, f CallStatsFilter) (CallStats, error) {
	if f.OwnerUserID == "" {
		return CallStats{}, fmt.Errorf("storage: call stats: owner is required")
	}
	since, hasSince := "", 0
	if !f.Since.IsZero() {
		since, hasSince = f.Since.UTC().Format(storageTime), 1
	}
	rows, err := s.db.QueryContext(ctx, `WITH classed AS (`+costClassSQL+`)
		SELECT status, outcome, answered, cost_class, COALESCE(cost_currency, ''),
			SUM(COALESCE(cost_micros, 0)), COUNT(*)
		FROM classed GROUP BY status, outcome, answered, cost_class, COALESCE(cost_currency, '')`,
		f.OwnerUserID, hasSince, since)
	if err != nil {
		return CallStats{}, fmt.Errorf("storage: call stats: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := CallStats{
		TechnicalStatus: map[string]int{},
		TaskOutcome:     map[string]int{"success": 0, "partial": 0, "failed": 0, "unknown": 0, "pending": 0},
	}
	for _, st := range []string{"queued", "initiating", "ringing", "active", "ending", "ended", "failed"} {
		out.TechnicalStatus[st] = 0
	}
	confirmed := map[string]*CostTotal{}
	estimated := map[string]*CostTotal{}
	for rows.Next() {
		var (
			status, outcome, costClass, currency string
			answered, n                          int
			sum                                  int64
		)
		if err := rows.Scan(&status, &outcome, &answered, &costClass, &currency, &sum, &n); err != nil {
			return CallStats{}, fmt.Errorf("storage: scan call stats: %w", err)
		}
		out.TotalCalls += n
		out.TechnicalStatus[status] += n
		if answered == 1 {
			out.ConnectedCalls += n
		}
		if outcome == "" {
			out.TaskOutcome["pending"] += n
		} else {
			out.TaskOutcome[outcome] += n
		}
		switch costClass {
		case "confirmed":
			addCost(confirmed, currency, sum, n)
		case "estimated":
			addCost(estimated, currency, sum, n)
		default:
			out.UnavailableCalls += n
		}
	}
	if err := rows.Err(); err != nil {
		return CallStats{}, fmt.Errorf("storage: call stats: %w", err)
	}
	out.Confirmed = sortedCostTotals(confirmed)
	out.Estimated = sortedCostTotals(estimated)
	return out, nil
}

func addCost(m map[string]*CostTotal, currency string, micros int64, calls int) {
	t, ok := m[currency]
	if !ok {
		t = &CostTotal{Currency: currency}
		m[currency] = t
	}
	t.Micros += micros
	t.Calls += calls
}

// sortedCostTotals returns the totals ordered by currency, so the response is
// stable across runs.
func sortedCostTotals(m map[string]*CostTotal) []CostTotal {
	out := make([]CostTotal, 0, len(m))
	for _, t := range m {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Currency < out[j].Currency })
	return out
}
