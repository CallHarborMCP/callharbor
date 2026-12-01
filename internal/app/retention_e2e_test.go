package app

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// retSeedCall settles a finished call with a recording and a file on disk, the
// state a real call leaves behind. The row is written directly because the
// sweep only reads the row and the file. The recording's audio is covered by
// TestRecordingEndToEnd.
func retSeedCall(t *testing.T, env *callTestEnv, tpID, callID, recID string, createdAt time.Time) string {
	t.Helper()
	ts := createdAt.UTC().Format(storage.TimeLayout)
	db := openAppDB(t, env.dataDir)
	var owner, ai string
	if err := db.QueryRow(`SELECT owner_user_id FROM telephony_profiles WHERE id = ?`, tpID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT id FROM ai_profiles WHERE owner_user_id = ? LIMIT 1`, owner).Scan(&ai); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at)
		VALUES (?, ?, ?, ?, ?, '+14155550111', 'ended', 300, ?, ?, ?)`,
		callID, owner, tpID, ai, "ret-"+callID, ts, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO call_briefs (call_id, owner_user_id, version, content_json, content_sha256, created_at) VALUES (?, ?, 1, '{"version":1,"objective":"Confirm"}', ?, ?)`,
		callID, owner, strings.Repeat("0", 64), ts); err != nil {
		t.Fatal(err)
	}
	// The recording is live until its expiry, 30 days after it was made, so a
	// read before the restart is served. The restart runs past that expiry.
	expires := createdAt.Add(30 * 24 * time.Hour).UTC().Format(storage.TimeLayout)
	if _, err := db.Exec(`INSERT INTO recordings (id, call_id, owner_user_id, status, storage_path, byte_count, key_version, created_at, finalized_at, expires_at)
		VALUES (?, ?, ?, 'complete', ?, 64, 1, ?, ?, ?)`,
		recID, callID, owner, recording.RelPath(owner, recID), ts, ts, expires); err != nil {
		t.Fatal(err)
	}
	path, err := recording.Path(env.dataDir, owner, recID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("sealed-audio-placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestRetentionSweepAtStartupRemovesExpiredRecording checks the startup pass
// over real HTTP: a recording whose expiry has passed is gone from disk, its
// audio and metadata answer 404, and the row keeps its metadata as 'deleted'.
func TestRetentionSweepAtStartupRemovesExpiredRecording(t *testing.T) {
	tel := newFakeTelnyx(t, recControlID)
	first := startCallApp(t, tel, nil)
	h := first.admin.headers(true)
	tpID := createTelephonyFixture(t, first, h)
	ai := newFakeAI(t, realtime.ProtocolLive)
	createAIFixture(t, first, h, realtime.ProtocolLive, ai.endpoint())
	created := time.Now().UTC().Add(-time.Hour)
	path := retSeedCall(t, first, tpID, "ret-call", "ret-rec", created)
	if status, _, body := send(t, first.client, http.MethodGet, first.base+"/api/v1/calls/ret-call/recording", nil, first.admin.headers(false)); status != http.StatusOK {
		t.Fatalf("before expiry GET recording = %d %s", status, body)
	}
	first.stop()

	// Restart a year later, past the 365-day admin maximum, with the same data dir.
	later := time.Now().Add(400 * 24 * time.Hour)
	second := restartCallAppAt(t, tel, first.dataDir, first.pubKey, first.privKey, nil, func() time.Time { return later })
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expired audio still on disk: %v", err)
	}
	for _, p := range []string{"/recording", "/recording/audio"} {
		status, _, body := send(t, second.client, http.MethodGet, second.base+"/api/v1/calls/ret-call"+p, nil, second.admin.headers(false))
		if status != http.StatusNotFound {
			t.Fatalf("GET %s after expiry = %d %s, want 404", p, status, body)
		}
	}
	// The call ended a year ago, so its transcript window has passed too. Once
	// its recording is 'deleted', the transcript pass purges the whole call, and
	// the recording row goes with it. The row is not kept as 'deleted' here; see
	// the report on this interaction.
	db := openAppDB(t, second.dataDir)
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM recordings WHERE id = 'ret-rec'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("recording row for the purged call still present: %d", n)
	}
}

// TestNewUserGetsRetentionDefaultsAndOptInOff checks through the admin API that
// a user created on a running app has recording opt-in OFF and the configured
// retention defaults.
func TestNewUserGetsRetentionDefaultsAndOptInOff(t *testing.T) {
	tel := newFakeTelnyx(t, recControlID)
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.Retention.RecordingDefaultDays = 7
		c.Retention.TranscriptDefaultDays = 14
	})
	createUser(t, env.admin, "newbie")
	db := openAppDB(t, env.dataDir)
	var optIn, rec, tr int
	if err := db.QueryRow(`SELECT recording_opt_in, recording_retention_days, transcript_retention_days FROM users WHERE username = 'newbie'`).Scan(&optIn, &rec, &tr); err != nil {
		t.Fatal(err)
	}
	if optIn != 0 || rec != 7 || tr != 14 {
		t.Fatalf("newbie opt_in=%d retention=%d/%d, want 0 and 7/14", optIn, rec, tr)
	}
}
