package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/callpolicy"
	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// openPolicySourceStore opens a migrated store and creates the two owners the
// tests write overrides for. Overrides reference users, so the users must exist.
func openPolicySourceStore(t *testing.T, name string) *storage.Store {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), name)
	copyTemplateAs(t, path)
	store, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"alice", "bob"} {
		if err := store.CreateUser(ctx,
			storage.User{ID: id, Username: id, Role: "user", PasswordHash: "hash", Active: true,
				CreatedAt: "2026-11-23T10:00:00.000Z", UpdatedAt: "2026-11-23T10:00:00.000Z"},
			storage.AuditEvent{OccurredAt: "2026-11-23T10:00:00.000Z", Action: "user.create",
				ResourceType: "user", ResourceID: id, Outcome: "success", DetailJSON: "{}"},
		); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

// TestStoredCallPolicyReadsDefaultsFreshAndAppliesOwnerOverride runs the dial
// worker's policy source over a real migrated SQLite store. Before a default is
// written the destination is allowed. After the write, the same source denies
// it without any restart, and an owner override of the same key wins.
func TestStoredCallPolicyReadsDefaultsFreshAndAppliesOwnerOverride(t *testing.T) {
	ctx := context.Background()
	store := openPolicySourceStore(t, "policy-source.db")
	src := storedCallPolicy{store: store, install: config.DefaultCallPolicy()}

	e, err := src.CallPolicy(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got := callpolicy.CheckDestination(e, "+14155550111"); got != "" {
		t.Fatalf("before any default, destination = %q, want allowed", got)
	}

	// An administrator's default denies +1415. The source reads it on the next
	// call, with no cache and no restart.
	if err := store.UpsertCallPolicyDefaults(ctx,
		storage.UserCallPolicy{DenyPrefixes: []string{"+1415"}, UpdatedAt: "2026-11-23T10:00:00.000Z", UpdatedBy: "alice"},
		storage.AuditEvent{OccurredAt: "2026-11-23T10:00:00.000Z", Action: "call_policy_defaults.update",
			ResourceType: "call_policy_defaults", ResourceID: storage.CallPolicyDefaultsKey, Outcome: "success", DetailJSON: "{}"},
	); err != nil {
		t.Fatal(err)
	}
	e, err = src.CallPolicy(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got := callpolicy.CheckDestination(e, "+14155550111"); got != callpolicy.ReasonDestinationDenied {
		t.Fatalf("after the default, destination = %q, want %s", got, callpolicy.ReasonDestinationDenied)
	}

	// An owner override does not remove the default deny, because deny is a
	// union. It still applies for alice.
	if err := store.UpsertUserCallPolicy(ctx,
		storage.UserCallPolicy{UserID: "alice", AllowPrefixes: []string{"+1415"}, UpdatedAt: "2026-11-23T10:00:00.000Z", UpdatedBy: "alice"},
		storage.AuditEvent{OccurredAt: "2026-11-23T10:00:00.000Z", Action: "user_call_policy.update",
			ResourceType: "user_call_policy", ResourceID: "alice", Outcome: "success", DetailJSON: "{}"},
	); err != nil {
		t.Fatal(err)
	}
	e, err = src.CallPolicy(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got := callpolicy.CheckDestination(e, "+14155550111"); got != callpolicy.ReasonDestinationDenied {
		t.Fatalf("owner allow reopened a default deny: %q", got)
	}
}

// TestStoredCallPolicyOverrideBeatsDefaultDuration: a per-user duration beats
// a default duration for the same owner, and a user without an override still
// gets the default.
func TestStoredCallPolicyOverrideBeatsDefaultDuration(t *testing.T) {
	ctx := context.Background()
	store := openPolicySourceStore(t, "policy-dur.db")
	dflt, override := int64(60), int64(300)
	if err := store.UpsertCallPolicyDefaults(ctx,
		storage.UserCallPolicy{MaxDurationSeconds: &dflt, UpdatedAt: "2026-11-23T10:00:00.000Z", UpdatedBy: "alice"},
		storage.AuditEvent{OccurredAt: "2026-11-23T10:00:00.000Z", Action: "call_policy_defaults.update",
			ResourceType: "call_policy_defaults", ResourceID: storage.CallPolicyDefaultsKey, Outcome: "success", DetailJSON: "{}"},
	); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertUserCallPolicy(ctx,
		storage.UserCallPolicy{UserID: "alice", MaxDurationSeconds: &override, UpdatedAt: "2026-11-23T10:00:00.000Z", UpdatedBy: "alice"},
		storage.AuditEvent{OccurredAt: "2026-11-23T10:00:00.000Z", Action: "user_call_policy.update",
			ResourceType: "user_call_policy", ResourceID: "alice", Outcome: "success", DetailJSON: "{}"},
	); err != nil {
		t.Fatal(err)
	}
	src := storedCallPolicy{store: store, install: config.DefaultCallPolicy()}
	alice, err := src.CallPolicy(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if alice.MaxDurationSeconds != 300 {
		t.Fatalf("alice duration = %d, want her override 300", alice.MaxDurationSeconds)
	}
	bob, err := src.CallPolicy(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if bob.MaxDurationSeconds != 60 {
		t.Fatalf("bob duration = %d, want the default 60", bob.MaxDurationSeconds)
	}
}
