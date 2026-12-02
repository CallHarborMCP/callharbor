package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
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

const storageAdminPassword = "correct horse battery"

// fakeCounts is a fixed recording status source. Zero is filled for every
// status the schema defines, so the view's shape is tested, not the store.
type fakeCounts map[string]int

func (c fakeCounts) RecordingStatusCounts(_ context.Context) (map[string]int, error) {
	out := map[string]int{"recording": 0, "complete": 0, "partial": 0, "failed": 0, "deleted": 0}
	for k, v := range c {
		out[k] = v
	}
	return out, nil
}

// storageFixture builds a real store with a setup admin and a regular user,
// and mounts the storage view over dataDir. It returns the mux, the admin
// session cookie and the user session cookie.
func storageFixture(t *testing.T, dataDir string, last func() (retention.Summary, bool)) (*http.ServeMux, *http.Cookie, *http.Cookie) {
	t.Helper()
	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "storage.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	idSvc, err := identity.NewService(store, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	root, err := idSvc.Setup(ctx, "root", storageAdminPassword)
	if err != nil {
		t.Fatal(err)
	}
	adminPrin := &identity.Principal{User: root}
	if _, err := idSvc.CreateUser(ctx, adminPrin, "alice", storageAdminPassword, identity.RoleUser); err != nil {
		t.Fatal(err)
	}
	adminRes, err := idSvc.Login(ctx, "root", storageAdminPassword, "203.0.113.9")
	if err != nil {
		t.Fatal(err)
	}
	userRes, err := idSvc.Login(ctx, "alice", storageAdminPassword, "203.0.113.9")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NewHandler(identity.NewHandler(idSvc), service.New(store), nil, nil).WithAIProfiles(stubAIProfiles()).WithStorage(StorageDeps{
		DatabasePath: filepath.Join(dataDir, "callharbor.db"),
		DataDir:      dataDir,
		Counts:       fakeCounts{"complete": 2, "deleted": 1},
		Policy:       config.DefaultRetentionPolicy(),
		LastSweep:    last,
	}).Register(mux)
	return mux,
		&http.Cookie{Name: identity.SessionCookieName, Value: adminRes.Token},
		&http.Cookie{Name: identity.SessionCookieName, Value: userRes.Token}
}

func TestStorageRequiresSessionAndAdmin(t *testing.T) {
	mux, adminCk, userCk := storageFixture(t, t.TempDir(), nil)
	if rec := get(t, mux, "/api/v1/storage", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d %s", rec.Code, rec.Body.String())
	}
	if rec := get(t, mux, "/api/v1/storage", userCk); rec.Code != http.StatusForbidden || errCode(t, rec) != "forbidden" {
		t.Fatalf("regular user = %d %s, want 403 forbidden", rec.Code, rec.Body.String())
	}
	if rec := get(t, mux, "/api/v1/storage", adminCk); rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body.String())
	}
}

func TestStorageAdminViewSizesStatusesAndSweep(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "callharbor.db"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "callharbor.db-wal"), make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	recDir := filepath.Join(dataDir, "recordings", "alice")
	if err := os.MkdirAll(recDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recDir, "r1.chrec"), make([]byte, 250), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recDir, "r2.chrec"), make([]byte, 50), 0o600); err != nil {
		t.Fatal(err)
	}

	var sweep *retention.Summary
	last := func() (retention.Summary, bool) {
		if sweep == nil {
			return retention.Summary{}, false
		}
		return *sweep, true
	}
	mux, adminCk, _ := storageFixture(t, dataDir, last)

	rec := get(t, mux, "/api/v1/storage", adminCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin = %d %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["database_bytes"] != float64(4196) {
		t.Fatalf("database_bytes = %v, want 4196 (db + wal)", body["database_bytes"])
	}
	if body["recordings_bytes"] != float64(300) || body["recording_files"] != float64(2) {
		t.Fatalf("recordings = %v bytes / %v files", body["recordings_bytes"], body["recording_files"])
	}
	statuses, ok := body["recordings_by_status"].(map[string]any)
	if !ok || len(statuses) != 5 || statuses["complete"] != float64(2) || statuses["deleted"] != float64(1) || statuses["partial"] != float64(0) {
		t.Fatalf("recordings_by_status = %v", body["recordings_by_status"])
	}
	if body["last_sweep"] != nil {
		t.Fatalf("last_sweep before any pass = %v, want null", body["last_sweep"])
	}
	policy, ok := body["retention_policy"].(map[string]any)
	if !ok || policy["recording_max_days"] != float64(365) || policy["sweep_interval_seconds"] != float64(3600) {
		t.Fatalf("retention_policy = %v", body["retention_policy"])
	}
	if strings.Contains(rec.Body.String(), dataDir) {
		t.Fatalf("response leaks the data dir path: %s", rec.Body.String())
	}

	sweep = &retention.Summary{FinishedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), RecordingsDeleted: 3}
	rec = get(t, mux, "/api/v1/storage", adminCk)
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	summary, ok := body["last_sweep"].(map[string]any)
	if !ok || summary["recordings_deleted"] != float64(3) {
		t.Fatalf("last_sweep after a pass = %v", body["last_sweep"])
	}
}

func TestStorageMissingFilesCountAsZero(t *testing.T) {
	mux, adminCk, _ := storageFixture(t, t.TempDir(), nil)
	rec := get(t, mux, "/api/v1/storage", adminCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin with no files = %d %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["database_bytes"] != float64(0) || body["recordings_bytes"] != float64(0) || body["recording_files"] != float64(0) {
		t.Fatalf("empty install sizes = %v", body)
	}
}

// TestStorageBodyMatchesOpenAPIComponent validates the real storage response
// against the documented StorageUsage schema, both before any sweep (last_sweep
// null) and after one (last_sweep populated, so the object branch is checked).
func TestStorageBodyMatchesOpenAPIComponent(t *testing.T) {
	var sweep *retention.Summary
	last := func() (retention.Summary, bool) {
		if sweep == nil {
			return retention.Summary{}, false
		}
		return *sweep, true
	}
	mux, adminCk, _ := storageFixture(t, t.TempDir(), last)
	schema := compileComponent(t, "StorageUsage")

	rec := get(t, mux, "/api/v1/storage", adminCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("before sweep = %d %s", rec.Code, rec.Body.String())
	}
	validateBody(t, schema, rec)

	sweep = &retention.Summary{FinishedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), RecordingsDeleted: 3, Errors: 0}
	rec = get(t, mux, "/api/v1/storage", adminCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("after sweep = %d %s", rec.Code, rec.Body.String())
	}
	validateBody(t, schema, rec)
}
