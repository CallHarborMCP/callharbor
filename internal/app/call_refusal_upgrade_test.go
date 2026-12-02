package app

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// TestUpgradedSingleProfileUserKeepsCallingWithOriginal: a user upgraded from
// before default selection has one profile and no default. Adding a second
// profile must not make their calls ambiguous. The original stays the profile
// make_call uses.
func TestUpgradedSingleProfileUserKeepsCallingWithOriginal(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-upgrade")
	env := startCallApp(t, tel, nil)
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())
	// Model the upgraded row: a single profile with no default, as left by an
	// install that predates default selection.
	clearAIDefaults(t, env)
	createAIFixture(t, env, h, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())

	status, _, body := sendJSON(t, env.client, http.MethodPost, env.base+"/api/v1/calls", map[string]any{
		"profile_id": tpID, "to": "+14155550111", "objective": "Confirm",
	}, withIdempotency(h, "ai-upgraded"))
	if status == http.StatusConflict && strings.Contains(string(body), "ai_profile_ambiguous") {
		t.Fatalf("upgraded user refused as ambiguous after adding a profile: %s", body)
	}
	if status != http.StatusAccepted {
		t.Fatalf("upgraded user call = %d %s, want 202", status, body)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(env.dataDir, databaseFileName)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var defaults int
	if err := db.QueryRow("SELECT COUNT(*) FROM ai_profiles WHERE is_default = 1").Scan(&defaults); err != nil {
		t.Fatal(err)
	}
	if defaults != 1 {
		t.Fatalf("default profiles = %d, want exactly 1", defaults)
	}
}
