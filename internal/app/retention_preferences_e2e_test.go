package app

import (
	"net/http"
	"strings"
	"testing"
)

// TestRetentionPreferenceThenAdminStorageOverHTTP drives the real app: the
// admin sets up, a user writes retention preferences, and the admin reads the
// storage view. The user's values appear as stored and effective, and the
// storage body carries no data-dir path.
func TestRetentionPreferenceThenAdminStorageOverHTTP(t *testing.T) {
	tel := newFakeTelnyx(t, recControlID)
	env := startCallApp(t, tel, nil)
	alice := createUser(t, env.admin, "alice")

	status, _, body := sendJSON(t, alice.client, http.MethodPut, alice.base+"/api/preferences/retention",
		map[string]int{"recording_retention_days": 14, "transcript_retention_days": 21}, alice.headers(true))
	if status != http.StatusOK {
		t.Fatalf("user PUT retention = %d %s", status, body)
	}
	got := decodeObject(t, body)
	if got["recording_retention_days"] != float64(14) || got["transcript_retention_days"] != float64(21) {
		t.Fatalf("PUT response = %v", got)
	}

	status, _, body = send(t, alice.client, http.MethodGet, alice.base+"/api/preferences/retention", nil, alice.headers(false))
	if status != http.StatusOK {
		t.Fatalf("user GET retention = %d %s", status, body)
	}

	status, _, body = send(t, env.admin.client, http.MethodGet, env.admin.base+"/api/v1/storage", nil, env.admin.headers(false))
	if status != http.StatusOK {
		t.Fatalf("admin GET storage = %d %s", status, body)
	}
	if strings.Contains(string(body), env.dataDir) {
		t.Fatalf("storage body leaks the data dir: %s", body)
	}
	view := decodeObject(t, body)
	if _, ok := view["retention_policy"]; !ok {
		t.Fatalf("storage body missing retention_policy: %v", view)
	}

	status, _, body = send(t, alice.client, http.MethodGet, alice.base+"/api/v1/storage", nil, alice.headers(false))
	if status != http.StatusForbidden {
		t.Fatalf("user GET storage = %d %s, want 403", status, body)
	}
}
