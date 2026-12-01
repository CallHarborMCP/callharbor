package app

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/backup"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

// bakMasterKey returns master key bytes for a seed. Seed 9 matches validKeyB64,
// which the app uses. Another seed gives a key that must be refused.
func bakMasterKey(seed byte) []byte {
	k := make([]byte, secrets.KeySize)
	for i := range k {
		k[i] = seed + byte(i)
	}
	return k
}

// bakGetAudio returns the status and body of one call's recording audio.
func bakGetAudio(t *testing.T, env *callTestEnv, s *session, callID string) (int, []byte) {
	t.Helper()
	status, _, body := send(t, env.client, http.MethodGet, env.base+"/api/v1/calls/"+callID+"/recording/audio", nil, s.headers(false))
	return status, body
}

// bakRecordingPreference reads the signed-in user's recording preference.
func bakRecordingPreference(t *testing.T, env *callTestEnv, s *session) bool {
	t.Helper()
	status, _, body := send(t, env.client, http.MethodGet, env.base+"/api/preferences/recording", nil, s.headers(false))
	if status != http.StatusOK {
		t.Fatalf("get recording preference = %d %s", status, body)
	}
	return decodeObject(t, body)["enabled"] == true
}

// bakRecordingID reads a call's recording id from a data directory.
func bakRecordingID(t *testing.T, dataDir, callID string) string {
	t.Helper()
	var id string
	db := openAppDB(t, dataDir)
	if err := db.QueryRow(`SELECT id FROM recordings WHERE call_id = ?`, callID).Scan(&id); err != nil {
		t.Fatalf("recording id for %s: %v", callID, err)
	}
	return id
}

// bakValidateProfile re-runs profile validation, which sends the profile's
// stored API key to the fake Telnyx. A pass shows the secret still resolves.
func bakValidateProfile(t *testing.T, env *callTestEnv, tpID string) {
	t.Helper()
	status, _, body := send(t, env.client, http.MethodPost, env.base+"/api/v1/telephony-profiles/"+tpID+"/validate", nil, env.admin.headers(true))
	if status != http.StatusOK {
		t.Fatalf("validate after restore = %d %s", status, body)
	}
	if got := decodeObject(t, body)["connectivity_status"]; got != "verified" {
		t.Fatalf("connectivity_status after restore = %v, want verified", got)
	}
}

// bakGrant gives the user use of the admin's telephony profile.
func bakGrant(t *testing.T, env *callTestEnv, tpID string, s *session) {
	t.Helper()
	status, _, body := send(t, env.client, http.MethodPut, env.base+"/api/v1/telephony-profiles/"+tpID+"/grants/"+bobID(t, s), nil, env.admin.headers(true))
	if status != http.StatusNoContent {
		t.Fatalf("grant = %d %s", status, body)
	}
}

// bakRecordEffective reads a call's record_requested and record_effective over
// REST, as the owner sees them. This is the authoritative read; the test does
// not infer the flags from the database.
func bakRecordEffective(t *testing.T, env *callTestEnv, s *session, callID string) (requested, effective bool) {
	t.Helper()
	return recCallRecordEffective(t, env, s, callID)
}

// bakEndCall drives a call's media through the recording path, sends the signed
// hangup, and waits for the call to reach ended. The fake gives each dial its
// own control id in this test, so calls can be live in one database.
func bakEndCall(t *testing.T, env *callTestEnv, tel *fakeTelnyx, ai *fakeAI, owner *session, callID string, dials int) {
	t.Helper()
	tel.waitDials(t, dials)
	recRunMedia(t, env, tel, ai, realtime.ProtocolLive, callID)
	env.signedWebhook(callID, "call.hangup", "evt-hangup-"+callID, tel.controlIDFor(t, callID))
	waitForCallStatus(t, env, owner.headers(false), callID, "ended")
}

// TestBackupRestoreRestartEndToEnd covers the operator path: a running app with
// a recording, a recording preference, and secrets is backed up while stopped,
// restored into an empty directory, and started again with the same master key.
// The restored app must serve byte-identical audio, keep a user's recording OFF,
// and still resolve its telephony secret. A different key must refuse the
// restore and leave the target without a database. Restarting the restored app
// past retention must purge the expired recording.
func TestBackupRestoreRestartEndToEnd(t *testing.T) {
	ctx := context.Background()
	// Each dial gets its own control id, so two calls can be live in one
	// database. This opt-in is used only by this test.
	tel := newFakeTelnyx(t, recControlID, withUniqueControlIDs())
	ai := newFakeAI(t, realtime.ProtocolLive)
	first := startCallApp(t, tel, nil)
	h := first.admin.headers(true)
	tpID := createTelephonyFixture(t, first, h)
	createAIFixture(t, first, h, realtime.ProtocolLive, ai.endpoint())

	// User B is granted the profile and never opts in. B asks for a recording
	// at creation. The effective flag is decided there, through REST.
	userB := createUser(t, first.admin, "userb")
	bakGrant(t, first, tpID, userB)
	createAIFixture(t, first, userB.headers(true), realtime.ProtocolLive, ai.endpoint())
	offCall := recCreateCallAs(t, first, userB, tpID, "bak-b-off", map[string]any{"record": true})
	if req, eff := bakRecordEffective(t, first, userB, offCall); !req || eff {
		t.Fatalf("before backup: user B record_requested=%v record_effective=%v, want true/false", req, eff)
	}
	bakEndCall(t, first, tel, ai, userB, offCall, 1)
	recAssertNoRecording(t, first, userB, offCall)

	// User A opts in with acknowledgement, is granted the profile, and records a
	// call. Its dial is the second, so bakEndCall waits for two dials.
	userA := createUser(t, first.admin, "usera")
	recSetPreference(t, first, userA, true, true)
	bakGrant(t, first, tpID, userA)
	createAIFixture(t, first, userA.headers(true), realtime.ProtocolLive, ai.endpoint())
	recorded := recCreateCallAs(t, first, userA, tpID, "bak-a-rec", map[string]any{"record": true})
	bakEndCall(t, first, tel, ai, userA, recorded, 2)
	if st := recWaitSettled(t, first.dataDir, recorded); st != "complete" {
		t.Fatalf("recording status = %q, want complete", st)
	}
	status, wantAudio := bakGetAudio(t, first, userA, recorded)
	if status != http.StatusOK || len(wantAudio) == 0 {
		t.Fatalf("pre-backup audio = %d, %d bytes", status, len(wantAudio))
	}
	// B's flags are read again here, before backup, so the restored value can
	// be compared with the value the live app reported.
	beforeReq, beforeEff := bakRecordEffective(t, first, userB, offCall)
	recordingID := bakRecordingID(t, first.dataDir, recorded)
	first.stop()

	// Back up the stopped data directory into a directory outside it.
	out := filepath.Join(t.TempDir(), "backups")
	master := bakMasterKey(9)
	sum, err := backup.Create(ctx, backup.Options{
		DataDir: first.dataDir, OutDir: out, RetentionDays: 30, Master: master, Now: time.Now,
	})
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	backupDir := filepath.Join(out, sum.Backup)

	// A different key refuses the restore and leaves no database behind.
	wrongDir := t.TempDir()
	if _, err := backup.Restore(ctx, backup.RestoreOptions{BackupDir: backupDir, DataDir: wrongDir, Master: bakMasterKey(77)}); err == nil {
		t.Fatal("restore with a different key succeeded")
	}
	if _, err := os.Stat(filepath.Join(wrongDir, "callharbor.db")); err == nil {
		t.Fatal("refused restore left callharbor.db in the target")
	}

	// Restore into a fresh empty directory with the same key, then start the app.
	restored := t.TempDir()
	if _, err := backup.Restore(ctx, backup.RestoreOptions{BackupDir: backupDir, DataDir: restored, Master: master}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	second := restartCallAppAt(t, tel, restored, first.pubKey, first.privKey, nil, nil)

	// The admin login works and the restored app lists the telephony profile.
	if status, _, body := send(t, second.client, http.MethodGet, second.base+"/api/v1/telephony-profiles", nil, second.admin.headers(false)); status != http.StatusOK {
		t.Fatalf("admin list profiles after restore = %d %s", status, body)
	}

	// The recording audio is byte-identical after restore.
	restoredA := login(t, second.client, second.base, "usera")
	status, got := bakGetAudio(t, second, restoredA, recorded)
	if status != http.StatusOK || !bytes.Equal(got, wantAudio) {
		t.Fatalf("restored audio = %d, %d bytes; want 200 and the original %d bytes", status, len(got), len(wantAudio))
	}

	// User B's preference is still off, and B's call flags match the values
	// read before backup, with no recording.
	restoredB := login(t, second.client, second.base, "userb")
	if bakRecordingPreference(t, second, restoredB) {
		t.Fatal("user B recording preference became enabled after restore")
	}
	afterReq, afterEff := bakRecordEffective(t, second, restoredB, offCall)
	if afterReq != beforeReq || afterEff != beforeEff || afterEff {
		t.Fatalf("user B call after restore record_requested=%v record_effective=%v, before=%v/%v; want the same and effective false",
			afterReq, afterEff, beforeReq, beforeEff)
	}
	recAssertNoRecording(t, second, restoredB, offCall)

	// The telephony secret still resolves through profile validation.
	bakValidateProfile(t, second, tpID)
	second.stop()

	// Restart past the retention window. The restored expired recording is purged.
	later := time.Now().Add(400 * 24 * time.Hour)
	third := restartCallAppAt(t, tel, restored, first.pubKey, first.privKey, nil, func() time.Time { return later })
	restoredA = login(t, third.client, third.base, "usera")
	if status, _ := bakGetAudio(t, third, restoredA, recorded); status != http.StatusNotFound {
		t.Fatalf("restored expired audio = %d, want 404", status)
	}
	path, err := recording.Path(restored, "usera", recordingID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expired restored recording still on disk: %v", err)
	}
}
