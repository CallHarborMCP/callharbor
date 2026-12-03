package e2eseed

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// The showcase profiles have fixed names, so the visual baseline of the profile list is
// the same on every run. The history and detail scenarios keep random names, unchanged.

// profileNameFor reads the display name of the owner's first AI or telephony profile through
// the storage read path the product uses, so the test checks what the UI shows.
func profileNameFor(t *testing.T, s *storage.Store, ctx context.Context, userID, kind string) string {
	t.Helper()
	if kind == "ai" {
		list, err := s.ListAIProfiles(ctx, userID)
		if err != nil || len(list) == 0 {
			t.Fatalf("list AI profiles: %v (%d)", err, len(list))
		}
		return list[0].Name
	}
	list, err := s.ListUsableTelephonyProfiles(ctx, userID)
	if err != nil || len(list) == 0 {
		t.Fatalf("list telephony profiles: %v (%d)", err, len(list))
	}
	return list[0].Name
}

// seedHistoryForNames seeds the history scenario (the empty Scenario value) for one owner in a
// fresh database. It needs no master key, because the history scenario writes no recordings.
func seedHistoryForNames(t *testing.T, now time.Time) (Manifest, *storage.Store, string) {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	s, err := storage.Open(ctx, filepath.Join(dir, datadir.DatabaseFile))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	ts := now.Format(storage.TimeLayout)
	audit := storage.AuditEvent{OccurredAt: ts, Action: "user.create", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}
	if err := s.CreateUser(ctx, storage.User{ID: "usr_alice", Username: "alice", Role: "user", PasswordHash: "hash", Active: true, CreatedAt: ts, UpdatedAt: ts}, audit); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	man, err := Seed(ctx, s, Options{Usernames: []string{"alice"}, Token: "hist", Now: now})
	if err != nil {
		t.Fatalf("Seed history: %v", err)
	}
	return man, s, dir
}

func TestShowcaseProfilesHaveFixedNamesAcrossRuns(t *testing.T) {
	first, s1, _ := showcaseDir(t, testNow)
	second, s2, _ := showcaseDir(t, testNow)
	ctx := context.Background()

	for name, pair := range map[string][2]string{
		"ai":        {profileNameFor(t, s1, ctx, first.Owners[0].UserID, "ai"), profileNameFor(t, s2, ctx, second.Owners[0].UserID, "ai")},
		"telephony": {profileNameFor(t, s1, ctx, first.Owners[0].UserID, "telephony"), profileNameFor(t, s2, ctx, second.Owners[0].UserID, "telephony")},
	} {
		if pair[0] != pair[1] {
			t.Fatalf("%s profile name differs across runs: %q vs %q", name, pair[0], pair[1])
		}
	}
	if got := profileNameFor(t, s1, ctx, first.Owners[0].UserID, "ai"); got != "Appointment assistant" {
		t.Fatalf("showcase AI profile name = %q, want %q", got, "Appointment assistant")
	}
	if got := profileNameFor(t, s1, ctx, first.Owners[0].UserID, "telephony"); got != "Telnyx main line" {
		t.Fatalf("showcase telephony profile name = %q, want %q", got, "Telnyx main line")
	}
}

func TestHistoryScenarioProfilesKeepRandomNames(t *testing.T) {
	ctx := context.Background()
	names := map[string]bool{}
	for i := 0; i < 2; i++ {
		man, s, _ := seedHistoryForNames(t, testNow)
		name := profileNameFor(t, s, ctx, man.Owners[0].UserID, "ai")
		if len(name) < len("e2e_") || name[:len("e2e_")] != "e2e_" {
			t.Fatalf("history AI profile name = %q, want the e2e_ prefix", name)
		}
		names[name] = true
	}
	if len(names) != 2 {
		t.Fatalf("history profile names repeated across runs: %v", names)
	}
}

func TestRandomProfileNamesUseTheE2EPrefixAndDiffer(t *testing.T) {
	a, b := randomProfileNames(), randomProfileNames()
	if a.ai == b.ai {
		t.Fatalf("random profile labels repeated: %q", a.ai)
	}
	if len(a.ai) < len("e2e_") || a.ai[:len("e2e_")] != "e2e_" {
		t.Fatalf("random label %q lacks the e2e_ prefix", a.ai)
	}
}
