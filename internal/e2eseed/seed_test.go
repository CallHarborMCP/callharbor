package e2eseed

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/storage/storagetest"
)

var testNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// openSeedStore opens a migrated real SQLite store with the named users created
// through the production identity path.
func openSeedStore(t *testing.T, usernames ...string) *storage.Store {
	t.Helper()
	ctx := context.Background()
	s := storagetest.OpenMigrated(t, filepath.Join(t.TempDir(), datadir.DatabaseFile))
	ts := testNow.Format(storage.TimeLayout)
	for _, name := range usernames {
		audit := storage.AuditEvent{OccurredAt: ts, Action: "user.create", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}
		u := storage.User{ID: "usr_" + name, Username: name, Role: "user", PasswordHash: "hash", Active: true, CreatedAt: ts, UpdatedAt: ts}
		if err := s.CreateUser(ctx, u, audit); err != nil {
			t.Fatalf("CreateUser(%s): %v", name, err)
		}
	}
	return s
}

func TestPrimaryScenarioHasTwentyThreeCallsAcrossTwoPages(t *testing.T) {
	plans := primaryScenario("tok")
	if len(plans) != 23 {
		t.Fatalf("primary scenario has %d calls, want 23 (one more than a page of 20)", len(plans))
	}
	var answered, unanswered, eur, usd, fallback, unavailable int
	outcomes := map[string]int{}
	for _, p := range plans {
		if p.answered {
			answered++
		} else {
			unanswered++
		}
		if p.provider != nil && p.provider.Status == "error" {
			fallback++
		}
		if p.provider != nil && p.provider.Status == "success" {
			if p.provider.Parts[0].Currency == "EUR" {
				eur++
			} else {
				usd++
			}
		}
		if p.estimate.Status == "unavailable" && p.provider == nil {
			unavailable++
		}
		outcomes[string(p.result)]++
		if !strings.Contains(p.recipient, "tok") && p.to != searchNumber {
			t.Errorf("recipient %q lacks the token", p.recipient)
		}
	}
	for _, o := range []string{"success", "partial", "failed", "unknown", ""} {
		if outcomes[o] == 0 {
			t.Errorf("no call with outcome %q", o)
		}
	}
	if answered == 0 || unanswered == 0 {
		t.Errorf("answered=%d unanswered=%d, want both", answered, unanswered)
	}
	if eur == 0 || usd == 0 || fallback == 0 || unavailable == 0 {
		t.Errorf("eur=%d usd=%d fallback=%d unavailable=%d, want all non-zero", eur, usd, fallback, unavailable)
	}
}

func TestSeedWritesRealCallsAndManifestMatchesRows(t *testing.T) {
	s := openSeedStore(t, "alice")
	ctx := context.Background()
	man, err := Seed(ctx, s, Options{Usernames: []string{"alice"}, Token: "e2eA", Now: testNow})
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	if len(man.Owners) != 1 {
		t.Fatalf("owners = %d", len(man.Owners))
	}
	om := man.Owners[0]
	if len(om.CallIDs) != 23 {
		t.Fatalf("call ids = %d, want 23", len(om.CallIDs))
	}
	if om.SearchNumber != searchNumber {
		t.Fatalf("search number = %q", om.SearchNumber)
	}
	// Every manifest id is a real call the owner can read, and in the window.
	for _, id := range om.CallIDs {
		c, err := s.GetCall(ctx, om.UserID, id)
		if err != nil {
			t.Fatalf("GetCall(%s): %v", id, err)
		}
		created, _ := time.Parse(storage.TimeLayout, c.CreatedAt)
		if created.Before(testNow.Add(-6*24*time.Hour)) || created.After(testNow) {
			t.Errorf("call %s created %s is outside the five-day window", id, c.CreatedAt)
		}
		if c.Status != "ended" && c.Status != "failed" {
			t.Errorf("call %s status %q is not terminal", id, c.Status)
		}
	}
	// The manifest's expectation is the service read over the same rows.
	stats, err := service.New(s).CallStats(ctx, service.Actor{UserID: om.UserID, Scopes: []string{service.ScopeRead}}, 0)
	if err != nil {
		t.Fatalf("CallStats: %v", err)
	}
	if om.Expect.TotalCalls != 23 || stats.TotalCalls != 23 {
		t.Fatalf("total_calls expect=%d read=%d, want 23", om.Expect.TotalCalls, stats.TotalCalls)
	}
	if om.Expect.TaskOutcome["pending"] == 0 || om.Expect.TaskOutcome["success"] == 0 {
		t.Errorf("task outcome expectation lacks a pending or success call: %v", om.Expect.TaskOutcome)
	}
	if om.Expect.Cost.UnavailableCalls == 0 {
		t.Errorf("expected unavailable calls, got 0")
	}
}

func TestSeedIsolatesSecondOwnerAndNeverCountsForeignCalls(t *testing.T) {
	s := openSeedStore(t, "alice", "bob")
	ctx := context.Background()
	man, err := Seed(ctx, s, Options{Usernames: []string{"alice", "bob"}, Token: "e2eB", Now: testNow})
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	alice, bob := man.Owners[0], man.Owners[1]
	if len(bob.CallIDs) != 3 {
		t.Fatalf("bob call ids = %d, want 3", len(bob.CallIDs))
	}
	if alice.Expect.TotalCalls != 23 || bob.Expect.TotalCalls != 3 {
		t.Fatalf("totals alice=%d bob=%d, want 23 and 3 (no foreign rows)", alice.Expect.TotalCalls, bob.Expect.TotalCalls)
	}
	// Alice cannot read bob's calls, and bob cannot read alice's.
	if _, err := s.GetCall(ctx, alice.UserID, bob.CallIDs[0]); !errors.Is(err, storage.ErrCallNotFound) {
		t.Errorf("alice read bob's call: err=%v", err)
	}
	if _, err := s.GetCall(ctx, bob.UserID, alice.CallIDs[0]); !errors.Is(err, storage.ErrCallNotFound) {
		t.Errorf("bob read alice's call: err=%v", err)
	}
}

func TestSeedRefusesUnknownOwnerAndWritesNothing(t *testing.T) {
	s := openSeedStore(t, "alice")
	ctx := context.Background()
	_, err := Seed(ctx, s, Options{Usernames: []string{"alice", "ghost"}, Token: "e2eC", Now: testNow})
	if !errors.Is(err, ErrOwnerNotFound) {
		t.Fatalf("err = %v, want ErrOwnerNotFound", err)
	}
	// The unknown owner is found before any write, so alice has no calls.
	man, err := Seed(ctx, s, Options{Usernames: []string{"alice"}, Token: "e2eC", Now: testNow})
	if err != nil {
		t.Fatalf("Seed alice: %v", err)
	}
	if man.Owners[0].Expect.TotalCalls != 23 {
		t.Fatalf("total = %d, want 23 (the failed run must add nothing)", man.Owners[0].Expect.TotalCalls)
	}
}

func TestSeedValidatesOptions(t *testing.T) {
	s := openSeedStore(t, "alice")
	ctx := context.Background()
	cases := map[string]Options{
		"no owners":   {Token: "t", Now: testNow},
		"empty owner": {Usernames: []string{""}, Token: "t", Now: testNow},
		"dup owner":   {Usernames: []string{"alice", "alice"}, Token: "t", Now: testNow},
		"no token":    {Usernames: []string{"alice"}, Now: testNow},
		"long token":  {Usernames: []string{"alice"}, Token: strings.Repeat("a", 33), Now: testNow},
		"bad token":   {Usernames: []string{"alice"}, Token: "a b", Now: testNow},
		"no clock":    {Usernames: []string{"alice"}, Token: "t"},
	}
	for name, opts := range cases {
		if _, err := Seed(ctx, s, opts); err == nil {
			t.Errorf("%s: Seed accepted invalid options", name)
		}
	}
}

func TestManifestHasNoSecretMaterial(t *testing.T) {
	s := openSeedStore(t, "alice")
	man, err := Seed(context.Background(), s, Options{Usernames: []string{"alice"}, Token: "e2eD", Now: testNow})
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	raw, err := json.Marshal(man)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{placeholderValue, "ciphertext", "nonce", "api_key", "key_version"} {
		if strings.Contains(string(raw), banned) {
			t.Errorf("manifest contains %q", banned)
		}
	}
}

func TestRunWritesManifestToStdout(t *testing.T) {
	dir := t.TempDir()
	s, err := storage.Open(context.Background(), filepath.Join(dir, datadir.DatabaseFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	ts := testNow.Format(storage.TimeLayout)
	if err := s.CreateUser(context.Background(), storage.User{ID: "usr_cli", Username: "cli", Role: "user", PasswordHash: "h", Active: true, CreatedAt: ts, UpdatedAt: ts},
		storage.AuditEvent{OccurredAt: ts, Action: "user.create", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	var stdout, stderr bytes.Buffer
	code := Run([]string{"--data-dir", dir, "--token", "cliTok", "--owner", "cli"},
		func(string) string { return "" }, &stdout, &stderr, func() time.Time { return testNow })
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	var man Manifest
	if err := json.Unmarshal(stdout.Bytes(), &man); err != nil {
		t.Fatalf("stdout is not the manifest: %v\n%s", err, stdout.String())
	}
	if man.Token != "cliTok" || len(man.Owners) != 1 || len(man.Owners[0].CallIDs) != 23 {
		t.Fatalf("manifest = %+v", man)
	}
}

func TestRunUsageAndFailureExitCodes(t *testing.T) {
	noop := func(string) string { return "" }
	now := func() time.Time { return testNow }
	cases := []struct {
		name string
		args []string
		env  func(string) string
		want int
	}{
		{"no data dir", []string{"--token", "t", "--owner", "a"}, noop, ExitUsage},
		{"no token", []string{"--data-dir", "/x", "--owner", "a"}, noop, ExitUsage},
		{"no owner", []string{"--data-dir", "/x", "--token", "t"}, noop, ExitUsage},
		{"bad owners env", []string{"--data-dir", "/x", "--token", "t"}, func(k string) string {
			if k == EnvOwners {
				return "not json"
			}
			return ""
		}, ExitUsage},
		{"stray argument", []string{"--data-dir", "/x", "--token", "t", "--owner", "a", "extra"}, noop, ExitUsage},
		{"no database", []string{"--data-dir", t.TempDir(), "--token", "t", "--owner", "a"}, noop, ExitFail},
	}
	for _, tc := range cases {
		var stdout, stderr bytes.Buffer
		if got := Run(tc.args, tc.env, &stdout, &stderr, now); got != tc.want {
			t.Errorf("%s: exit = %d, want %d (stderr %q)", tc.name, got, tc.want, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("%s: wrote to stdout on failure", tc.name)
		}
	}
}

// TestSeedDataDirRefusesDatabaseSeedingCannotServe checks the databases the
// seeder must refuse before it writes anything: one with no schema, and one whose
// master key was rotated, since its recordings would be at a version the seeder
// does not write.
func TestSeedDataDirRefusesDatabaseSeedingCannotServe(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, dir string)
		wantErr string
	}{
		{
			name: "unmigrated",
			prepare: func(t *testing.T, dir string) {
				s, err := storage.Open(context.Background(), filepath.Join(dir, datadir.DatabaseFile))
				if err != nil {
					t.Fatal(err)
				}
				_ = s.Close()
			},
			wantErr: "no schema",
		},
		{
			name: "rotated master key",
			prepare: func(t *testing.T, dir string) {
				s := storagetest.OpenMigrated(t, filepath.Join(dir, datadir.DatabaseFile))
				if err := s.RunInTx(context.Background(), func(tx *sql.Tx) error {
					return storage.SetMasterKeyState(context.Background(), tx,
						storage.MasterKeyState{Version: 2, Check: "rotated"}, testNow)
				}); err != nil {
					t.Fatal(err)
				}
				_ = s.Close()
			},
			wantErr: "rotated to master key version 2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.prepare(t, dir)
			_, err := SeedDataDir(context.Background(), dir, []string{"alice"}, "t", testNow)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want refusal containing %q", err, tt.wantErr)
			}
		})
	}
}
