package service

import (
	"context"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/callpolicy"
	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

var adminAlice = Actor{UserID: "alice", Scopes: []string{ScopeRead, ScopeCall}, Admin: true}

// defaultsOperator builds a service over the fake store with the given
// installation policy, the same wiring app.go uses.
func defaultsService(store *fakeCallStore, install config.CallPolicy) *Service {
	return New(store).WithCallPolicy(store, install)
}

// auditsWith returns the audit rows for one action and outcome.
func auditsWith(store *fakeCallStore, action, outcome string) []storage.AuditEvent {
	var out []storage.AuditEvent
	for _, a := range store.audits {
		if a.Action == action && a.Outcome == outcome {
			out = append(out, a)
		}
	}
	return out
}

func TestCallPolicyDefaultsAdminPutPersistsAndAudits(t *testing.T) {
	store := newFakeCallStore(oneAI())
	svc := defaultsService(store, config.CallPolicy{MaxCallDurationSeconds: 7200})
	conc := int64(2)
	dur := int64(90)
	amount := "1.50"
	view, err := svc.PutCallPolicyDefaults(context.Background(), adminAlice, UserCallPolicyInput{
		MaxConcurrentCalls: &conc, MaxDurationSeconds: &dur, MaxCostAmount: &amount,
		DenyPrefixes: []string{"+1900"},
	})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if view.Defaults.MaxConcurrentCalls == nil || *view.Defaults.MaxConcurrentCalls != 2 {
		t.Fatalf("view defaults = %+v", view.Defaults)
	}
	// The view uses the canonical form, which trims trailing zeros, as the
	// per-user view does.
	if view.Defaults.MaxCostAmount == nil || *view.Defaults.MaxCostAmount != "1.5" {
		t.Fatalf("cost = %v, want canonical 1.5", view.Defaults.MaxCostAmount)
	}
	if view.Installation.MaxDurationSeconds != 7200 {
		t.Fatalf("installation duration = %d, want 7200", view.Installation.MaxDurationSeconds)
	}
	if got := auditsWith(store, "call_policy_defaults.update", "success"); len(got) != 1 {
		t.Fatalf("success audit rows = %d, want 1", len(got))
	} else if got[0].ResourceType != "call_policy_defaults" || got[0].ActorUserID != "alice" || got[0].TargetUserID != "" {
		t.Fatalf("audit row = %+v", got[0])
	}
	if view.UpdatedBy != "alice" {
		t.Fatalf("updated_by = %q", view.UpdatedBy)
	}
}

func TestCallPolicyDefaultsNonAdminIsDeniedAndAudited(t *testing.T) {
	store := newFakeCallStore(oneAI())
	svc := defaultsService(store, config.CallPolicy{})
	user := Actor{UserID: "bob", Scopes: []string{ScopeRead, ScopeCall}}
	deny := int64(3)

	if _, err := svc.PutCallPolicyDefaults(context.Background(), user, UserCallPolicyInput{MaxConcurrentCalls: &deny}); CodeOf(err) != CodeForbidden {
		t.Fatalf("put code = %s, want forbidden", CodeOf(err))
	}
	if _, err := svc.GetCallPolicyDefaults(context.Background(), user); CodeOf(err) != CodeForbidden {
		t.Fatalf("get code = %s, want forbidden", CodeOf(err))
	}
	if n := len(auditsWith(store, "call_policy_defaults.update", "denied")); n != 1 {
		t.Fatalf("denied update rows = %d, want 1", n)
	}
	if n := len(auditsWith(store, "call_policy_defaults.read", "denied")); n != 1 {
		t.Fatalf("denied read rows = %d, want 1", n)
	}
	if n := len(auditsWith(store, "call_policy_defaults.update", "success")); n != 0 {
		t.Fatalf("a non-admin write was stored: %d success rows", n)
	}
}

// TestCallPolicyDefaultsInvalidInputIsDeniedAndWritesNothing: a value outside
// the schema bounds is refused, audited as denied, and changes nothing.
func TestCallPolicyDefaultsInvalidInputIsDeniedAndWritesNothing(t *testing.T) {
	cases := []struct {
		name string
		in   UserCallPolicyInput
	}{
		{"concurrency above bound", UserCallPolicyInput{MaxConcurrentCalls: int64Ptr(1001)}},
		{"concurrency zero", UserCallPolicyInput{MaxConcurrentCalls: int64Ptr(0)}},
		{"hourly above bound", UserCallPolicyInput{MaxCallsPerHour: int64Ptr(10001)}},
		{"duration below bound", UserCallPolicyInput{MaxDurationSeconds: int64Ptr(29)}},
		{"duration above bound", UserCallPolicyInput{MaxDurationSeconds: int64Ptr(7201)}},
		{"bad cost", UserCallPolicyInput{MaxCostAmount: strPtr("abc")}},
		{"bad allow prefix", UserCallPolicyInput{AllowPrefixes: []string{"415"}}},
		{"bad deny prefix", UserCallPolicyInput{DenyPrefixes: []string{"+1 415"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeCallStore(oneAI())
			svc := defaultsService(store, config.CallPolicy{})
			_, err := svc.PutCallPolicyDefaults(context.Background(), adminAlice, tc.in)
			if CodeOf(err) != CodeInvalidInput {
				t.Fatalf("code = %s, want invalid_input (err=%v)", CodeOf(err), err)
			}
			if n := len(auditsWith(store, "call_policy_defaults.update", "denied")); n != 1 {
				t.Fatalf("denied rows = %d, want 1", n)
			}
			if store.defaults.MaxConcurrentCalls != nil || store.defaults.MaxDurationSeconds != nil ||
				len(store.defaults.AllowPrefixes) != 0 || len(store.defaults.DenyPrefixes) != 0 {
				t.Fatalf("invalid input changed the defaults: %+v", store.defaults)
			}
		})
	}
}

// TestCallPolicyDefaultsFeedMakeCall: the defaults the store holds are read on
// every MakeCall, so a change applies to the next call without a restart.
func TestCallPolicyDefaultsFeedMakeCall(t *testing.T) {
	store := newFakeCallStore(oneAI())
	store.defaults = storage.UserCallPolicy{DenyPrefixes: []string{"+1415"}}
	op := policyOperator(t, config.CallPolicy{MaxCallDurationSeconds: 7200}, store)
	_, err := op.MakeCall(context.Background(), callerAlice, validInput())
	requireRefusal(t, store, err, CodeForbidden, callpolicy.ReasonDestinationDenied)
}

func strPtr(s string) *string { return &s }

// TestCallPolicyDefaultsViewShowsInstallationCeiling: the installation block
// reports the environment values the defaults are capped by.
func TestCallPolicyDefaultsViewShowsInstallationCeiling(t *testing.T) {
	store := newFakeCallStore(oneAI())
	svc := defaultsService(store, config.CallPolicy{UserMaxConcurrentCalls: 4, MaxCallDurationSeconds: 300, DenyPrefixes: []string{"+1900"}})
	view, err := svc.GetCallPolicyDefaults(context.Background(), adminAlice)
	if err != nil {
		t.Fatal(err)
	}
	if view.Installation.UserMaxConcurrentCalls != 4 || view.Installation.MaxDurationSeconds != 300 {
		t.Fatalf("installation = %+v", view.Installation)
	}
	if len(view.Installation.DenyPrefixes) != 1 || !strings.HasPrefix(view.Installation.DenyPrefixes[0], "+1900") {
		t.Fatalf("installation deny = %v", view.Installation.DenyPrefixes)
	}
}
