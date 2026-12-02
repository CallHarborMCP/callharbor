package storage

import (
	"context"
	"path/filepath"
	"testing"
)

func defaultsAudit(outcome string) AuditEvent {
	return AuditEvent{
		OccurredAt: testTime, ActorUserID: "alice", ActorRole: "admin",
		Action: "call_policy_defaults.update", ResourceType: "call_policy_defaults",
		ResourceID: CallPolicyDefaultsKey, Outcome: outcome, DetailJSON: `{"outcome":"` + outcome + `"}`,
	}
}

func countDefaultsAudit(t *testing.T, s *Store, outcome string) int {
	t.Helper()
	return scalarInt(t, s, "SELECT COUNT(*) FROM audit_events WHERE action = 'call_policy_defaults.update' AND outcome = ?", outcome)
}

// TestCallPolicyDefaultsAbsentReadsAsInheritAll: with no stored row every limit
// is unset, so the resolver falls through to the installation values.
func TestCallPolicyDefaultsAbsentReadsAsInheritAll(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "defaults-absent.db"))
	p, err := s.GetCallPolicyDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxConcurrentCalls != nil || p.MaxCallsPerHour != nil || p.MaxDurationSeconds != nil || p.MaxCostMicros != nil {
		t.Fatalf("absent defaults set a limit: %+v", p)
	}
	if len(p.AllowPrefixes) != 0 || len(p.DenyPrefixes) != 0 {
		t.Fatalf("absent defaults set prefixes: %+v", p)
	}
}

// TestCallPolicyDefaultsRoundTripAndAudit: a write is read back exactly, with
// the settings timestamp and the updater, and its audit row is present.
func TestCallPolicyDefaultsRoundTripAndAudit(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "defaults-rt.db"))
	seedProfiles(t, s)

	conc, perHour, dur, cost := int64(3), int64(20), int64(120), int64(750_000)
	in := UserCallPolicy{
		MaxConcurrentCalls: &conc, MaxCallsPerHour: &perHour, MaxDurationSeconds: &dur, MaxCostMicros: &cost,
		AllowPrefixes: []string{"+1"}, DenyPrefixes: []string{"+1900"},
		UpdatedAt: testTime, UpdatedBy: "alice",
	}
	if err := s.UpsertCallPolicyDefaults(ctx, in, defaultsAudit("success")); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := s.GetCallPolicyDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxConcurrentCalls == nil || *got.MaxConcurrentCalls != 3 ||
		got.MaxCallsPerHour == nil || *got.MaxCallsPerHour != 20 ||
		got.MaxDurationSeconds == nil || *got.MaxDurationSeconds != 120 ||
		got.MaxCostMicros == nil || *got.MaxCostMicros != 750_000 {
		t.Fatalf("numeric fields = %+v", got)
	}
	if len(got.AllowPrefixes) != 1 || got.AllowPrefixes[0] != "+1" || len(got.DenyPrefixes) != 1 || got.DenyPrefixes[0] != "+1900" {
		t.Fatalf("prefixes = %v / %v", got.AllowPrefixes, got.DenyPrefixes)
	}
	if got.UpdatedBy != "alice" || got.UpdatedAt != testTime {
		t.Fatalf("updated = %q by %q", got.UpdatedAt, got.UpdatedBy)
	}
	if got.UserID != "" {
		t.Fatalf("defaults carry a user id %q", got.UserID)
	}
	if n := countDefaultsAudit(t, s, "success"); n != 1 {
		t.Fatalf("success audit rows = %d, want 1", n)
	}
}

// TestCallPolicyDefaultsReplaceClearsUnsetFields: a second write with nulls
// returns the defaults to inherit, so an administrator can clear a default.
func TestCallPolicyDefaultsReplaceClearsUnsetFields(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "defaults-clear.db"))
	seedProfiles(t, s)
	conc := int64(5)
	if err := s.UpsertCallPolicyDefaults(ctx, UserCallPolicy{MaxConcurrentCalls: &conc, DenyPrefixes: []string{"+1900"}, UpdatedAt: testTime, UpdatedBy: "alice"}, defaultsAudit("success")); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertCallPolicyDefaults(ctx, UserCallPolicy{UpdatedAt: testTime, UpdatedBy: "alice"}, defaultsAudit("success")); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetCallPolicyDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxConcurrentCalls != nil || len(got.DenyPrefixes) != 0 {
		t.Fatalf("cleared defaults still set: %+v", got)
	}
}

// TestCallPolicyDefaultsAuditFailureRollsBackWrite: an audit row that the
// schema refuses (bad outcome) must leave the stored defaults unchanged. A
// default is never stored without its record.
func TestCallPolicyDefaultsAuditFailureRollsBackWrite(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "defaults-rollback.db"))
	seedProfiles(t, s)
	conc := int64(4)
	if err := s.UpsertCallPolicyDefaults(ctx, UserCallPolicy{MaxConcurrentCalls: &conc, UpdatedAt: testTime, UpdatedBy: "alice"}, defaultsAudit("success")); err != nil {
		t.Fatal(err)
	}

	// The new value is 9. The bogus outcome fails the audit CHECK, so the
	// settings row must keep the previous value 4.
	nine := int64(9)
	err := s.UpsertCallPolicyDefaults(ctx, UserCallPolicy{MaxConcurrentCalls: &nine, UpdatedAt: testTime, UpdatedBy: "bob"}, defaultsAudit("bogus"))
	if err == nil {
		t.Fatal("expected audit failure")
	}
	got, err := s.GetCallPolicyDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxConcurrentCalls == nil || *got.MaxConcurrentCalls != 4 || got.UpdatedBy != "alice" {
		t.Fatalf("defaults changed without audit: %+v", got)
	}
}
