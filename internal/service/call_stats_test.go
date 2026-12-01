package service

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const (
	statsNow    = "2026-11-23T10:00:00.000Z"
	statsZeroes = "0000000000000000000000000000000000000000000000000000000000000000"
)

// statsStore opens a migrated real SQLite store. Rows are written through the
// exported storage write path, as production does.
func statsStore(t *testing.T) *storage.Store {
	t.Helper()
	ctx := context.Background()
	s, err := storage.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// seedStatsOwner creates an active user with one telephony and one AI profile.
func seedStatsOwner(t *testing.T, s *storage.Store, owner string) {
	t.Helper()
	ctx := context.Background()
	audit := storage.AuditEvent{OccurredAt: statsNow, Action: "user.create", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}
	user := storage.User{ID: owner, Username: owner, Role: "user", PasswordHash: "hash", Active: true, CreatedAt: statsNow, UpdatedAt: statsNow}
	if err := s.CreateUser(ctx, user, audit); err != nil {
		t.Fatalf("CreateUser(%s): %v", owner, err)
	}
	if err := s.InsertSecret(ctx, storage.Secret{ID: owner + "-key", OwnerUserID: owner, Name: "k", Purpose: "telnyx_api_key", Ciphertext: []byte{0}, Nonce: []byte{0}, KeyVersion: 1, CreatedAt: statsNow}); err != nil {
		t.Fatalf("InsertSecret(%s): %v", owner, err)
	}
	tel := storage.TelephonyProfileRecord{ID: owner + "-tel", OwnerUserID: owner, Name: "main", Provider: "telnyx", CallerNumber: "+14155550100", APISecretID: owner + "-key", ConnectivityStatus: "unknown", CreatedAt: statsNow, UpdatedAt: statsNow}
	if err := s.CreateTelephonyProfile(ctx, tel); err != nil {
		t.Fatalf("CreateTelephonyProfile(%s): %v", owner, err)
	}
	ai := storage.AIProfile{ID: owner + "-ai", OwnerUserID: owner, Name: "live", Protocol: storage.AIProtocolLive, EndpointURL: "wss://ai.example.test/live", Model: "m", Voice: "v", CreatedAt: statsNow, UpdatedAt: statsNow}
	if err := s.CreateAIProfile(ctx, ai); err != nil {
		t.Fatalf("CreateAIProfile(%s): %v", owner, err)
	}
}

func micros(v int64) *int64 { return &v }

// statsCostCase is one combination of cost inputs a call can carry. The
// matrix covers every branch of costView: provider success with and without an
// amount, provider error, estimated, known-but-not-estimated, and unavailable,
// across USD and EUR.
type statsCostCase struct {
	name     string
	estimate storage.CallCost
	provider *storage.ProviderCost
}

var statsCostCases = []statsCostCase{
	{name: "nothing recorded", estimate: storage.CallCost{Status: "unavailable"}},
	{name: "estimate usd", estimate: storage.CallCost{Status: "estimated", AmountMicros: micros(50000), Currency: "USD"}},
	{name: "estimate eur", estimate: storage.CallCost{Status: "estimated", AmountMicros: micros(120000), Currency: "EUR"}},
	{name: "provider success usd", estimate: storage.CallCost{Status: "unavailable"}, provider: &storage.ProviderCost{Status: "success", AmountMicros: micros(10600), Currency: "USD", EventID: "pc-1"}},
	{name: "provider success eur over usd estimate", estimate: storage.CallCost{Status: "estimated", AmountMicros: micros(50000), Currency: "USD"}, provider: &storage.ProviderCost{Status: "success", AmountMicros: micros(7000), Currency: "EUR", EventID: "pc-2"}},
	{name: "provider success without amount falls to estimate", estimate: storage.CallCost{Status: "estimated", AmountMicros: micros(50000), Currency: "USD"}, provider: &storage.ProviderCost{Status: "success", Currency: "USD", EventID: "pc-3"}},
	{name: "provider success without amount and no estimate", estimate: storage.CallCost{Status: "unavailable"}, provider: &storage.ProviderCost{Status: "success", Currency: "USD", EventID: "pc-4"}},
	{name: "provider error falls back to estimate", estimate: storage.CallCost{Status: "estimated", AmountMicros: micros(50000), Currency: "USD"}, provider: &storage.ProviderCost{Status: "error", EventID: "pc-5"}},
	{name: "provider error and no estimate", estimate: storage.CallCost{Status: "unavailable"}, provider: &storage.ProviderCost{Status: "error", EventID: "pc-6"}},
	{name: "estimate status known is not estimated", estimate: storage.CallCost{Status: "known", AmountMicros: micros(50000), Currency: "USD"}},
}

// TestCallStatsCostMatchesCostView proves the SQL cost classification equals
// costView for every combination. Each call is read back through the real
// GetCall, costView picks the figure, and the expected per-currency totals are
// built from that figure. CallStats must return exactly those totals.
func TestCallStatsCostMatchesCostView(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	ctx := context.Background()
	base, err := time.Parse(storage.TimeLayout, statsNow)
	if err != nil {
		t.Fatal(err)
	}

	ids := make([]string, len(statsCostCases))
	for i, tc := range statsCostCases {
		id := fmt.Sprintf("cost-%02d", i)
		ids[i] = id
		created := base.Add(time.Duration(i) * time.Minute)
		if err := s.InsertCall(ctx, storage.CallInsert{
			ID: id, OwnerUserID: "alice", TelephonyProfileID: "alice-tel", AIProfileID: "alice-ai",
			IdempotencyKey: "k-" + id, ToNumber: "+14155550111", MaxDurationSeconds: 300,
			BriefJSON: `{"version":1,"objective":"o"}`, BriefSHA256: statsZeroes, BriefVersion: 1,
			CreatedAt: created, Cost: tc.estimate,
		}); err != nil {
			t.Fatalf("%s: InsertCall: %v", tc.name, err)
		}
		if err := s.ClaimQueuedCall(ctx, id, created); err != nil {
			t.Fatalf("%s: ClaimQueuedCall: %v", tc.name, err)
		}
		if tc.provider != nil {
			cost := *tc.provider
			if _, err := s.RecordWebhookOnce(ctx, "telnyx", cost.EventID, created, func(ctx context.Context, tx *sql.Tx) error {
				return storage.RecordProviderCost(ctx, tx, id, cost)
			}); err != nil {
				t.Fatalf("%s: record provider cost: %v", tc.name, err)
			}
		}
		if err := s.MarkCallFailed(ctx, id, "busy", created.Add(time.Second)); err != nil {
			t.Fatalf("%s: MarkCallFailed: %v", tc.name, err)
		}
	}

	// Expected totals come from the figure costView selects for each call.
	wantConfirmed := map[string]*statsTotal{}
	wantEstimated := map[string]*statsTotal{}
	wantUnavailable := 0
	for i, tc := range statsCostCases {
		c, err := s.GetCall(ctx, "alice", ids[i])
		if err != nil {
			t.Fatalf("%s: GetCall: %v", tc.name, err)
		}
		v := costView(c)
		switch v.Status {
		case CostKnown:
			addStatsTotal(wantConfirmed, c.Provider)
		case CostEstimated:
			addStatsTotal(wantEstimated, c.Estimate)
		default:
			wantUnavailable++
		}
	}

	got, err := New(s).CallStats(ctx, Actor{UserID: "alice", Scopes: []string{ScopeRead}}, 0)
	if err != nil {
		t.Fatalf("CallStats: %v", err)
	}
	if got.TotalCalls != len(statsCostCases) {
		t.Errorf("total_calls = %d, want %d", got.TotalCalls, len(statsCostCases))
	}
	if got.Cost.UnavailableCalls != wantUnavailable {
		t.Errorf("unavailable_calls = %d, costView says %d", got.Cost.UnavailableCalls, wantUnavailable)
	}
	assertStatsTotals(t, "confirmed", got.Cost.Confirmed, wantConfirmed)
	assertStatsTotals(t, "estimated", got.Cost.Estimated, wantEstimated)
}

// statsTotal is the expected sum for one currency, computed from micros.
type statsTotal struct {
	micros int64
	calls  int
}

func addStatsTotal(m map[string]*statsTotal, f storage.CostFigure) {
	t, ok := m[f.Currency]
	if !ok {
		t = &statsTotal{}
		m[f.Currency] = t
	}
	if f.AmountMicros != nil {
		t.micros += *f.AmountMicros
	}
	t.calls++
}

// assertStatsTotals compares CallStats totals with the costView expectation,
// one currency at a time, sorted by currency as the response promises.
func assertStatsTotals(t *testing.T, kind string, got []CostTotalView, want map[string]*statsTotal) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %d currencies %+v, costView says %d", kind, len(got), got, len(want))
	}
	var prev string
	for _, g := range got {
		if g.Currency <= prev {
			t.Errorf("%s: currencies not sorted: %+v", kind, got)
		}
		prev = g.Currency
		w, ok := want[g.Currency]
		if !ok {
			t.Fatalf("%s: unexpected currency %s", kind, g.Currency)
		}
		if g.Amount != config.FormatMicros(w.micros) || g.Calls != w.calls {
			t.Errorf("%s %s: got amount=%s calls=%d, costView says amount=%s calls=%d",
				kind, g.Currency, g.Amount, g.Calls, config.FormatMicros(w.micros), w.calls)
		}
	}
}

// TestCallStatsOwnerIsolationAndWindow proves that another owner's calls are
// never counted, that the days window filters on created_at from the service
// clock, and that the all-time read counts everything the owner has.
func TestCallStatsOwnerIsolationAndWindow(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	seedStatsOwner(t, s, "bob")
	ctx := context.Background()
	now := mustParseStats(t, statsNow)
	svc := New(s)
	svc.now = func() time.Time { return now }

	insert := func(id, owner string, created time.Time, cost storage.CallCost) {
		t.Helper()
		if err := s.InsertCall(ctx, storage.CallInsert{
			ID: id, OwnerUserID: owner, TelephonyProfileID: owner + "-tel", AIProfileID: owner + "-ai",
			IdempotencyKey: "k-" + id, ToNumber: "+14155550111", MaxDurationSeconds: 300,
			BriefJSON: `{"version":1,"objective":"o"}`, BriefSHA256: statsZeroes, BriefVersion: 1,
			CreatedAt: created, Cost: cost,
		}); err != nil {
			t.Fatalf("InsertCall(%s): %v", id, err)
		}
		if err := s.MarkCallFailed(ctx, id, "busy", created.Add(time.Second)); err != nil {
			t.Fatalf("MarkCallFailed(%s): %v", id, err)
		}
	}
	est := storage.CallCost{Status: "estimated", AmountMicros: micros(50000), Currency: "USD"}
	// Alice: two recent calls and one 40 days old. Bob: one recent call with a cost.
	insert("alice-new-1", "alice", now.Add(-1*time.Hour), est)
	insert("alice-new-2", "alice", now.Add(-48*time.Hour), storage.CallCost{Status: "unavailable"})
	insert("alice-old", "alice", now.Add(-40*24*time.Hour), est)
	insert("bob-new", "bob", now.Add(-2*time.Hour), est)

	alice := Actor{UserID: "alice", Scopes: []string{ScopeRead}}

	all, err := svc.CallStats(ctx, alice, 0)
	if err != nil {
		t.Fatalf("all-time: %v", err)
	}
	if all.TotalCalls != 3 || all.Days != nil || all.Since != nil {
		t.Fatalf("all-time: total=%d days=%v since=%v, want 3 calls and null window", all.TotalCalls, all.Days, all.Since)
	}
	// Alice's two estimated calls are 0.05 each; bob's estimate must not count.
	if len(all.Cost.Estimated) != 1 || all.Cost.Estimated[0].Amount != "0.1" || all.Cost.Estimated[0].Calls != 2 {
		t.Fatalf("all-time estimated = %+v, want 0.1 over 2 calls (bob's excluded)", all.Cost.Estimated)
	}

	windowed, err := svc.CallStats(ctx, alice, 30)
	if err != nil {
		t.Fatalf("30 days: %v", err)
	}
	if windowed.TotalCalls != 2 {
		t.Fatalf("30-day total = %d, want 2 (the 40-day-old call is outside)", windowed.TotalCalls)
	}
	if windowed.Days == nil || *windowed.Days != 30 || windowed.Since == nil {
		t.Fatalf("30-day window fields: days=%v since=%v", windowed.Days, windowed.Since)
	}
	wantSince := now.Add(-30 * 24 * time.Hour).UTC().Format(storage.TimeLayout)
	if *windowed.Since != wantSince {
		t.Fatalf("since = %q, want %q", *windowed.Since, wantSince)
	}
	if windowed.Cost.UnavailableCalls != 1 {
		t.Fatalf("30-day unavailable = %d, want 1", windowed.Cost.UnavailableCalls)
	}
}

// TestCallStatsRejectsInvalidDays covers the bounds and the all-time sentinel.
func TestCallStatsRejectsInvalidDays(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	alice := Actor{UserID: "alice", Scopes: []string{ScopeRead}}
	for _, days := range []int{-1, MaxStatsDays + 1} {
		_, err := New(s).CallStats(context.Background(), alice, days)
		if CodeOf(err) != CodeInvalidInput {
			t.Fatalf("days=%d: err=%v, want invalid_input", days, err)
		}
	}
	if _, err := New(s).CallStats(context.Background(), alice, MaxStatsDays); err != nil {
		t.Fatalf("days=%d should be accepted: %v", MaxStatsDays, err)
	}
}

// TestCallStatsEmptyOwnerHasAllKeys proves an owner with no calls still gets
// every status and outcome key at zero, and empty cost arrays rather than null.
func TestCallStatsEmptyOwnerHasAllKeys(t *testing.T) {
	s := statsStore(t)
	seedStatsOwner(t, s, "alice")
	got, err := New(s).CallStats(context.Background(), Actor{UserID: "alice", Scopes: []string{ScopeRead}}, 0)
	if err != nil {
		t.Fatalf("CallStats: %v", err)
	}
	for _, k := range []string{"queued", "initiating", "ringing", "active", "ending", "ended", "failed"} {
		if _, ok := got.TechnicalStatus[k]; !ok {
			t.Errorf("technical_status missing %q", k)
		}
	}
	for _, k := range []string{"success", "partial", "failed", "unknown", "pending"} {
		if _, ok := got.TaskOutcome[k]; !ok {
			t.Errorf("task_outcome missing %q", k)
		}
	}
	if got.Cost.Confirmed == nil || got.Cost.Estimated == nil {
		t.Errorf("cost arrays must be empty, not nil, so they encode as []")
	}
}

func mustParseStats(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(storage.TimeLayout, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}
