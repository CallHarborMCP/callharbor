package e2eseed

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// showcaseDir seeds the showcase scenario into a fresh migrated database for
// alice and returns the manifest, the store and the data directory.
func showcaseDir(t *testing.T, now time.Time) (Manifest, *storage.Store, string) {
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
	man, err := Seed(ctx, s, Options{Usernames: []string{"alice"}, Token: "show", Now: now,
		Scenario: ScenarioShowcase, Ring: testRing(t), DataDir: dir})
	if err != nil {
		t.Fatalf("Seed showcase: %v", err)
	}
	return man, s, dir
}

func TestShowcaseScenarioPlansCoverEveryStateTheHistoryShows(t *testing.T) {
	plans := showcasePlans()
	// Fourteen plans, and the recorded appointment written separately, make the
	// fifteen calls of the demo history.
	if len(plans) != 14 {
		t.Fatalf("demo plans = %d, want 14", len(plans))
	}
	var answered, unanswered, pending, eur, usd, unavailable, fallback int
	outcomes := map[string]int{}
	for _, p := range plans {
		if p.answered {
			answered++
		} else {
			unanswered++
		}
		if p.result == "" {
			pending++
		}
		outcomes[string(p.result)]++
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
		if strings.Contains(p.recipient, "show") || strings.Contains(p.recipient, "Caller") {
			t.Errorf("demo recipient %q looks like a test fixture", p.recipient)
		}
	}
	for _, o := range []string{"success", "partial", "failed", "unknown", ""} {
		if outcomes[o] == 0 {
			t.Errorf("no demo call with outcome %q", o)
		}
	}
	if answered == 0 || unanswered == 0 || pending == 0 {
		t.Errorf("answered=%d unanswered=%d pending=%d, want all non-zero", answered, unanswered, pending)
	}
	if eur == 0 || usd == 0 || fallback == 0 || unavailable == 0 {
		t.Errorf("eur=%d usd=%d fallback=%d unavailable=%d, want all non-zero", eur, usd, fallback, unavailable)
	}
}

func TestShowcaseManifestNamesEveryCallAndTheDetailFixtures(t *testing.T) {
	man, s, _ := showcaseDir(t, testNow)
	om := man.Owners[0]
	// Fourteen demo calls and the recorded appointment. The showcase writes no other detail calls.
	if want := len(showcasePlans()) + 1; len(om.CallIDs) != want {
		t.Fatalf("call ids = %d, want %d", len(om.CallIDs), want)
	}
	if om.Detail != nil {
		t.Fatal("showcase must not write the detail manifest")
	}
	if om.Showcase == nil || om.Showcase.Recorded == "" {
		t.Fatalf("showcase manifest missing: %+v", om.Showcase)
	}
	if om.Expect.TotalCalls != len(om.CallIDs) {
		t.Fatalf("expect total = %d, call ids = %d", om.Expect.TotalCalls, len(om.CallIDs))
	}
	ctx := context.Background()
	for _, id := range om.CallIDs {
		if _, err := s.GetCall(ctx, om.UserID, id); err != nil {
			t.Fatalf("GetCall(%s): %v", id, err)
		}
	}
}

func TestShowcaseRecordedAppointmentHasItsTranscriptAndAudio(t *testing.T) {
	man, s, dir := showcaseDir(t, testNow)
	ctx := context.Background()
	om := man.Owners[0]
	recorded := om.Showcase.Recorded

	c, err := s.GetCall(ctx, om.UserID, recorded)
	if err != nil {
		t.Fatalf("GetCall: %v", err)
	}
	if !c.RecordEffective || c.Status != "ended" || c.Outcome != "partial" || c.Recipient != "Brightside Dental, front desk" {
		t.Fatalf("recorded call effective=%v status=%q outcome=%q recipient=%q", c.RecordEffective, c.Status, c.Outcome, c.Recipient)
	}
	if c.RecordingStatus != storage.RecordingStatusComplete {
		t.Fatalf("recording status = %q", c.RecordingStatus)
	}
	if c.RecordingBytes != om.Showcase.RecordingByteCount {
		t.Fatalf("recording bytes = %d, manifest %d", c.RecordingBytes, om.Showcase.RecordingByteCount)
	}
	if om.Showcase.RecordingDurationMS != int64(showcaseTalk/time.Millisecond) {
		t.Fatalf("recording duration = %d ms, want %d", om.Showcase.RecordingDurationMS, showcaseTalk/time.Millisecond)
	}
	b, err := s.GetCallBrief(ctx, om.UserID, recorded)
	if err != nil {
		t.Fatalf("GetCallBrief: %v", err)
	}
	var brief service.Brief
	if err := json.Unmarshal([]byte(b.ContentJSON), &brief); err != nil {
		t.Fatalf("brief decode: %v", err)
	}
	if brief.Language != "en-US" || len(brief.Constraints) == 0 || len(brief.SuccessCriteria) == 0 {
		t.Fatalf("brief incomplete: %+v", brief)
	}
	turns, err := s.ListTranscriptTurns(ctx, om.UserID, recorded, 0, 50)
	if err != nil {
		t.Fatalf("ListTranscriptTurns: %v", err)
	}
	if len(turns) != len(showcaseTurns()) {
		t.Fatalf("transcript turns = %d, want %d", len(turns), len(showcaseTurns()))
	}
	// Multi-turn, with both speakers, and the interrupted final assistant turn.
	var assistant, callee int
	for _, turn := range turns {
		switch turn.Speaker {
		case storage.SpeakerAssistant:
			assistant++
		case storage.SpeakerCallee:
			callee++
		}
	}
	if assistant == 0 || callee == 0 {
		t.Fatalf("speakers assistant=%d callee=%d, want both", assistant, callee)
	}
	if _, err := os.Stat(filepath.Join(dir, "recordings")); err != nil {
		t.Fatalf("recordings directory not written: %v", err)
	}
}

// showcaseRows reads each seeded call's recipient, created time and status, in
// manifest order. Ids are random per run, so they are left out.
func showcaseRows(t *testing.T, man Manifest, s *storage.Store) []string {
	t.Helper()
	ctx := context.Background()
	om := man.Owners[0]
	var rows []string
	for _, id := range om.CallIDs {
		c, err := s.GetCall(ctx, om.UserID, id)
		if err != nil {
			t.Fatalf("GetCall(%s): %v", id, err)
		}
		rows = append(rows, c.CreatedAt+"|"+c.Recipient+"|"+c.Status+"|"+c.Outcome+"|"+c.ToNumber)
	}
	return rows
}

func TestShowcaseIsDeterministicForAFixedClock(t *testing.T) {
	first, s1, _ := showcaseDir(t, testNow)
	second, s2, _ := showcaseDir(t, testNow)
	a, b := first.Owners[0], second.Owners[0]
	if a.Expect.TotalCalls != b.Expect.TotalCalls || a.Expect.Cost.UnavailableCalls != b.Expect.Cost.UnavailableCalls {
		t.Fatalf("stats differ: %+v vs %+v", a.Expect, b.Expect)
	}
	ra, rb := showcaseRows(t, first, s1), showcaseRows(t, second, s2)
	if len(ra) != len(rb) {
		t.Fatalf("row counts differ: %d vs %d", len(ra), len(rb))
	}
	for i := range ra {
		if ra[i] != rb[i] {
			t.Fatalf("row %d differs for the same clock:\n%s\n%s", i, ra[i], rb[i])
		}
	}
	if a.Showcase.RecordingDurationMS != b.Showcase.RecordingDurationMS || a.Showcase.RecordingByteCount != b.Showcase.RecordingByteCount {
		t.Fatalf("recording differs across runs")
	}
	if a.Showcase.TranscriptTurns != b.Showcase.TranscriptTurns {
		t.Fatalf("transcript turns differ: %d vs %d", a.Showcase.TranscriptTurns, b.Showcase.TranscriptTurns)
	}
}

func TestShowcaseNeedsTheMasterKey(t *testing.T) {
	s := openSeedStore(t, "alice")
	_, err := Seed(context.Background(), s, Options{Usernames: []string{"alice"}, Token: "show", Now: testNow, Scenario: ScenarioShowcase})
	if err == nil || !strings.Contains(err.Error(), "master key") {
		t.Fatalf("err = %v, want a master key refusal", err)
	}
}

func TestRunAcceptsShowcaseAndFixedNow(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	s, err := storage.Open(ctx, filepath.Join(dir, datadir.DatabaseFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	ts := testNow.Format(storage.TimeLayout)
	if err := s.CreateUser(ctx, storage.User{ID: "usr_cli", Username: "cli", Role: "user", PasswordHash: "h", Active: true, CreatedAt: ts, UpdatedAt: ts},
		storage.AuditEvent{OccurredAt: ts, Action: "user.create", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	// The key is read from a file the test writes, so the command finds it through the environment.
	keyFile := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(keyFile, []byte(strings.Repeat("B", 43)+"=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		if k == "CALLHARBOR_MASTER_KEY_FILE" {
			return keyFile
		}
		return ""
	}
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--data-dir", dir, "--token", "cliShow", "--owner", "cli", "--scenario", ScenarioShowcase, "--now", "2026-12-01T09:00:00Z"},
		getenv, &stdout, &stderr, func() time.Time { return time.Now() })
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	var man Manifest
	if err := json.Unmarshal(stdout.Bytes(), &man); err != nil {
		t.Fatalf("stdout is not the manifest: %v", err)
	}
	if got := len(man.Owners[0].CallIDs); got != len(showcasePlans())+1 {
		t.Fatalf("call ids = %d", got)
	}
}

func TestRunRejectsBadNowAndUnknownScenario(t *testing.T) {
	noop := func(string) string { return "" }
	now := func() time.Time { return testNow }
	cases := []struct {
		name string
		args []string
	}{
		{"now not RFC 3339", []string{"--data-dir", "/x", "--token", "t", "--owner", "a", "--now", "2026-12-01"}},
		{"unknown scenario", []string{"--data-dir", "/x", "--token", "t", "--owner", "a", "--scenario", "bogus"}},
	}
	for _, tc := range cases {
		var stdout, stderr bytes.Buffer
		if code := Run(tc.args, noop, &stdout, &stderr, now); code != ExitUsage {
			t.Errorf("%s: exit = %d, want %d (stderr %q)", tc.name, code, ExitUsage, stderr.String())
		}
	}
}

func TestRunNowFlagFixesTheClock(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	s, err := storage.Open(ctx, filepath.Join(dir, datadir.DatabaseFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	ts := testNow.Format(storage.TimeLayout)
	if err := s.CreateUser(ctx, storage.User{ID: "usr_clk", Username: "clk", Role: "user", PasswordHash: "h", Active: true, CreatedAt: ts, UpdatedAt: ts},
		storage.AuditEvent{OccurredAt: ts, Action: "user.create", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	// The production clock is far in the past; --now must win over it.
	farPast := func() time.Time { return time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC) }
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--data-dir", dir, "--token", "clkTok", "--owner", "clk", "--now", "2026-11-28T12:00:00Z"},
		func(string) string { return "" }, &stdout, &stderr, farPast)
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	var man Manifest
	if err := json.Unmarshal(stdout.Bytes(), &man); err != nil {
		t.Fatal(err)
	}
	om := man.Owners[0]
	if om.Expect.TotalCalls == 0 {
		t.Fatal("no calls seeded")
	}
	c, err := storage.Open(ctx, filepath.Join(dir, datadir.DatabaseFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	call, err := c.GetCall(ctx, om.UserID, om.CallIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	created, _ := time.Parse(storage.TimeLayout, call.CreatedAt)
	if created.Year() != 2026 {
		t.Fatalf("call created %s, want the --now year 2026", call.CreatedAt)
	}
}
