package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/retention"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const diagnosticsRoute = "/api/v1/admin/diagnostics"

// diagnosticsFixture mounts the diagnostics view on the real v1 fixture, with
// known process facts and a clock the test controls.
func diagnosticsFixture(t *testing.T, f *fixture, now time.Time, started time.Time, sweep *retention.Summary) {
	t.Helper()
	dataDir := f.dataDir
	sizes := &StorageDeps{
		DatabasePath: filepath.Join(dataDir, "callharbor.db"),
		DataDir:      dataDir,
		Counts:       fakeCounts{},
		Policy:       config.DefaultRetentionPolicy(),
	}
	last := func() (retention.Summary, bool) {
		if sweep == nil {
			return retention.Summary{}, false
		}
		return *sweep, true
	}
	// The fixture's identity service issues the admin and user sessions, so the
	// mux built here authenticates them through the same identity handler.
	f.mux = http.NewServeMux()
	idHandler := identity.NewHandler(f.idSvc)
	idHandler.Register(f.mux)
	svc := service.New(f.store).WithTranscripts(f.store).WithCallDetails(f.store).WithCallPolicy(f.store, config.CallPolicy{}).
		WithRecordings(f.store, f.ring, f.dataDir).WithUserSessions(f.store).WithAuditEvents(f.store).
		WithAdminContent(f.store).WithDiagnostics(f.store)
	// The 24-hour window reads the service clock, so the test sets the same
	// clock the diagnostics view reports uptime from.
	svc.WithClock(func() time.Time { return now })
	NewHandler(idHandler, svc, nil, nil).WithAIProfiles(stubAIProfiles()).WithChatGPT(stubChatGPT()).
		WithStorage(*sizes).
		WithDiagnostics(DiagnosticsDeps{
			Version:           "1.2.3",
			StartedAt:         started,
			Now:               func() time.Time { return now },
			SchemaVersion:     f.store.ReadSchemaVersion,
			CallsEnabled:      true,
			MasterKeyLoaded:   true,
			OIDCProviderCount: 2,
			AIPrivateNetworks: []string{"10.0.0.0/8"},
			Sizes:             sizes,
			LastSweep:         last,
		}).Register(f.mux)
}

// TestDiagnosticsAdminBodyMatchesSchemaAndCounts: an admin reads real state, the
// body validates against the Diagnostics schema, and the counts match what was
// seeded. The fixture seeds two calls for alice and two users plus an admin.
func TestDiagnosticsAdminBodyMatchesSchemaAndCounts(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	started := now.Add(-90 * time.Second)
	diagnosticsFixture(t, f, now, started, nil)

	rec := get(t, f.mux, diagnosticsRoute, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body.String())
	}
	validateBody(t, compileComponent(t, "Diagnostics"), rec)

	var body struct {
		Version           string   `json:"version"`
		StartedAt         string   `json:"started_at"`
		UptimeSeconds     int64    `json:"uptime_seconds"`
		SchemaVersion     int      `json:"schema_version"`
		CallsEnabled      bool     `json:"calls_enabled"`
		MasterKeyLoaded   bool     `json:"master_key_loaded"`
		OIDCProviderCount int      `json:"oidc_provider_count"`
		AIPrivateNetworks []string `json:"ai_private_networks"`
		Users             struct {
			Total        int `json:"total"`
			Active       int `json:"active"`
			AdminsActive int `json:"admins_active"`
		} `json:"users"`
		Calls struct {
			ByStatus map[string]int `json:"by_status"`
			Active   int            `json:"active"`
		} `json:"calls"`
		Retention struct {
			LastSweep *retention.Summary `json:"last_sweep"`
		} `json:"retention"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Version != "1.2.3" || body.UptimeSeconds != 90 || body.StartedAt != "2026-11-23T11:58:30.000Z" {
		t.Fatalf("process facts = %+v", body)
	}
	if body.SchemaVersion != latestMigrationVersion(t) {
		t.Fatalf("schema_version = %d, want latest migration %d", body.SchemaVersion, latestMigrationVersion(t))
	}
	if !body.CallsEnabled || !body.MasterKeyLoaded || body.OIDCProviderCount != 2 {
		t.Fatalf("flags = calls %v key %v oidc %d", body.CallsEnabled, body.MasterKeyLoaded, body.OIDCProviderCount)
	}
	if len(body.AIPrivateNetworks) != 1 || body.AIPrivateNetworks[0] != "10.0.0.0/8" {
		t.Fatalf("ai_private_networks = %v", body.AIPrivateNetworks)
	}
	// Users: alice, bob, root (active admin). Admins active: root.
	if body.Users.Total != 3 || body.Users.Active != 3 || body.Users.AdminsActive != 1 {
		t.Fatalf("users = %+v, want total 3 active 3 admins 1", body.Users)
	}
	// Two queued calls for alice, both non-terminal.
	if body.Calls.ByStatus["queued"] != 2 || body.Calls.Active != 2 || body.Calls.ByStatus["failed"] != 0 {
		t.Fatalf("calls = %+v", body.Calls)
	}
	if body.Retention.LastSweep != nil {
		t.Fatalf("last_sweep = %+v, want null before the first pass", body.Retention.LastSweep)
	}
}

// TestDiagnosticsLast24hFailureReasons: failures inside the 24-hour window are
// listed with their reason codes, and older failures are excluded.
func TestDiagnosticsLast24hFailureReasons(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-2 * time.Hour).Format(storage.TimeLayout)
	old := now.Add(-72 * time.Hour).Format(storage.TimeLayout)
	seedFailedCall(t, f, "fail-recent", "alice", "carrier_busy", recent)
	seedFailedCall(t, f, "fail-old", "alice", "old_reason", old)
	diagnosticsFixture(t, f, now, now.Add(-time.Minute), nil)

	rec := get(t, f.mux, diagnosticsRoute, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body.String())
	}
	validateBody(t, compileComponent(t, "Diagnostics"), rec)
	var body struct {
		Calls struct {
			ByStatus map[string]int `json:"by_status"`
			Last24h  struct {
				Total    int `json:"total"`
				Failed   int `json:"failed"`
				Failures []struct {
					Reason string `json:"reason"`
					Count  int    `json:"count"`
				} `json:"failure_reasons"`
			} `json:"last_24h"`
		} `json:"calls"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Calls.ByStatus["failed"] != 2 {
		t.Fatalf("all-time failed = %d, want 2", body.Calls.ByStatus["failed"])
	}
	l := body.Calls.Last24h
	if l.Failed != 1 || len(l.Failures) != 1 || l.Failures[0].Reason != "carrier_busy" || l.Failures[0].Count != 1 {
		t.Fatalf("last_24h = %+v, want one carrier_busy failure only", l)
	}
}

// TestDiagnosticsHasNoSecretOrPath: the body carries no path, no secret value
// and no key material. The data directory and database file name must not
// appear.
func TestDiagnosticsHasNoSecretOrPath(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	diagnosticsFixture(t, f, now, now, nil)
	rec := get(t, f.mux, diagnosticsRoute, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, banned := range []string{f.dataDir, "callharbor.db", "/tmp", "/data", "secret", "ciphertext", "password_hash", "headers_json", "X-Hidden", "secret instructions", "conn-secret", "+14155550100"} {
		if strings.Contains(body, banned) {
			t.Fatalf("diagnostics body contains %q: %s", banned, body)
		}
	}
}

// TestDiagnosticsRetentionLastSweepWhenRun: after a pass, last_sweep carries the
// summary.
func TestDiagnosticsRetentionLastSweepWhenRun(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	sweep := retention.Summary{FinishedAt: now.Add(-time.Hour), RecordingsDeleted: 4}
	diagnosticsFixture(t, f, now, now, &sweep)
	rec := get(t, f.mux, diagnosticsRoute, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body.String())
	}
	validateBody(t, compileComponent(t, "Diagnostics"), rec)
	if !strings.Contains(rec.Body.String(), `"recordings_deleted":4`) {
		t.Fatalf("last_sweep missing the summary: %s", rec.Body.String())
	}
}

// TestDiagnosticsNonAdminIs403WithDeniedRow: a regular user is refused, and the
// refusal is audited as a denied diagnostics.read row.
func TestDiagnosticsNonAdminIs403WithDeniedRow(t *testing.T) {
	f := newFixture(t)
	admSeedAdmin(t, f)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	diagnosticsFixture(t, f, now, now, nil)

	rec := get(t, f.mux, diagnosticsRoute, f.aliceCk)
	if rec.Code != http.StatusForbidden || errCode(t, rec) != "forbidden" {
		t.Fatalf("non-admin = %d %s, want 403 forbidden", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "schema_version") {
		t.Fatalf("non-admin got the diagnostics body: %s", rec.Body.String())
	}
	if n := countAudit(t, f, "diagnostics.read", "denied"); n != 1 {
		t.Fatalf("denied diagnostics.read rows = %d, want 1", n)
	}
}

// TestDiagnosticsAnonymousIs401: no session is unauthenticated, not forbidden.
func TestDiagnosticsAnonymousIs401(t *testing.T) {
	f := newFixture(t)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	diagnosticsFixture(t, f, now, now, nil)
	rec := get(t, f.mux, diagnosticsRoute, nil)
	if rec.Code != http.StatusUnauthorized || errCode(t, rec) != "unauthenticated" {
		t.Fatalf("anonymous = %d %s, want 401", rec.Code, rec.Body.String())
	}
}

// TestDiagnosticsSuccessIsNotAudited: a successful admin read writes no row.
func TestDiagnosticsSuccessIsNotAudited(t *testing.T) {
	f := newFixture(t)
	ck, _ := admSeedAdmin(t, f)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	diagnosticsFixture(t, f, now, now, nil)
	if rec := get(t, f.mux, diagnosticsRoute, ck); rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body.String())
	}
	if n := countAudit(t, f, "diagnostics.read", "success"); n != 0 {
		t.Fatalf("success diagnostics.read rows = %d, want 0", n)
	}
	if n := countAudit(t, f, "diagnostics.read", "denied"); n != 0 {
		t.Fatalf("denied diagnostics.read rows = %d, want 0", n)
	}
}

// seedFailedCall inserts one failed call with a reason, owned by owner.
func seedFailedCall(t *testing.T, f *fixture, id, owner, reason, ts string) {
	t.Helper()
	tel, ai := owner+"-tel", owner+"-ai"
	if _, err := f.raw.Exec(`INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number,
		status, outcome_reason_code, max_duration_seconds, created_at, updated_at, ended_at)
		VALUES (?, ?, ?, ?, ?, '+14155550199', 'failed', ?, 300, ?, ?, ?)`,
		id, owner, tel, ai, "idem-"+id, reason, ts, ts, ts); err != nil {
		t.Fatalf("seed failed call %s: %v", id, err)
	}
}

// countAudit counts audit rows for one action and outcome.
func countAudit(t *testing.T, f *fixture, action, outcome string) int {
	t.Helper()
	var n int
	if err := f.raw.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action = ? AND outcome = ?`, action, outcome).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// latestMigrationVersion is the newest embedded migration, read from the same
// source the binary uses.
func latestMigrationVersion(t *testing.T) int {
	t.Helper()
	v, err := storage.LatestSchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	return v
}
