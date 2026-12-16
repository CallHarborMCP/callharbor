package keyrotate

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

var fixedNow = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

func (f *fixture) options(newKey []byte) Options {
	return Options{DataDir: f.dataDir, OldKey: f.oldKey, NewKey: newKey, Now: func() time.Time { return fixedNow }}
}

// withCrashAt makes the rotation stop at point, as if the process had died
// there. It restores the hook when the test ends.
func withCrashAt(t *testing.T, point string) {
	t.Helper()
	errCrash := errors.New("injected crash")
	crashHook = func(p string) error {
		if p == point {
			return errCrash
		}
		return nil
	}
	t.Cleanup(func() { crashHook = nil })
}

// assertRotated checks the finished state: secrets and recordings open under the
// new key at version 2, the old key no longer authenticates them, the row
// metadata is intact, and the key state and marker reflect a finished rotation.
func assertRotated(t *testing.T, f *fixture) {
	t.Helper()
	ctx := context.Background()
	const owner = "alice"
	dbPath := filepath.Join(f.dataDir, datadir.DatabaseFile)
	st, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	state, err := st.GetMasterKeyState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantCheck, err := secrets.KeyCheck(f.newKey)
	if err != nil {
		t.Fatal(err)
	}
	if state.Version != 2 || state.Check != wantCheck {
		t.Fatalf("key state = %+v, want version 2 with the new key's check", state)
	}
	if _, err := os.Stat(filepath.Join(f.dataDir, datadir.RotationMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rotation marker left behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dataDir, datadir.RotationMarker+markerTempSuffix)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rotation marker temporary file left behind: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(f.dataDir, "recordings", owner))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), rotatingSuffix) {
			t.Fatalf("rewrite temporary file left behind: %s", e.Name())
		}
	}

	newRing := mustRing(t, 2, f.newKey)
	sec, err := secrets.NewService(mustBox(t, newRing), st, time.Now, func() string { return "unused" })
	if err != nil {
		t.Fatal(err)
	}
	got, err := sec.Resolve(ctx, owner, f.secretID, secrets.PurposeTelnyxAPIKey)
	if err != nil || string(got) != string(f.secretPT) {
		t.Fatalf("secret after rotation: %v", err)
	}
	row, err := st.GetSecret(ctx, owner, f.secretID)
	if err != nil {
		t.Fatal(err)
	}
	if row.KeyVersion != 2 || row.RotatedAt == "" {
		t.Fatalf("secret row version %d rotated_at %q, want 2 and set", row.KeyVersion, row.RotatedAt)
	}
	oldBox := mustBox(t, mustRing(t, 1, f.oldKey))
	if _, err := oldBox.Open(row.ID, row.OwnerUserID, row.Purpose, secrets.Sealed{
		Ciphertext: row.Ciphertext, Nonce: row.Nonce, KeyVersion: 2,
	}); err == nil {
		t.Fatal("old key still opens the rotated secret")
	}

	for id := range f.plain {
		rec, err := st.GetRecordingForCall(ctx, owner, "call-"+strings.TrimPrefix(id, "rec-"))
		if err != nil {
			t.Fatal(err)
		}
		if rec.KeyVersion != 2 {
			t.Fatalf("recording %s row at version %d, want 2", id, rec.KeyVersion)
		}
		if rec.SampleRate != 16000 {
			t.Fatalf("recording %s sample rate %d, want 16000", id, rec.SampleRate)
		}
		if rec.ByteCount != int64(len(f.plain[id])) {
			t.Fatalf("recording %s byte count %d changed from %d", id, rec.ByteCount, len(f.plain[id]))
		}
		got := readPlain(t, f.dataDir, newRing, id, len(f.plain[id]))
		if string(got) != string(f.plain[id]) {
			t.Fatalf("recording %s plaintext differs after rotation", id)
		}
		if _, err := recording.Authenticate(recording.RecoverInput{
			DataDir: f.dataDir, RelPath: recording.RelPath(owner, id), RecordingID: id,
			OwnerID: owner, KeyVersion: 1, Ring: mustRing(t, 1, f.oldKey),
		}); err == nil {
			t.Fatalf("old key authenticates recording %s after rotation", id)
		}
	}
}

func mustBox(t *testing.T, ring *secrets.Keyring) *secrets.Box {
	t.Helper()
	box, err := secrets.NewBox(ring)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

// TestRotateMovesSecretsAndRecordingsToNewKey runs a full rotation on a real
// data directory and checks the result through the production readers.
func TestRotateMovesSecretsAndRecordingsToNewKey(t *testing.T) {
	f := newFixture(t)
	sum, err := Rotate(context.Background(), f.options(f.newKey))
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if sum.FromVersion != 1 || sum.ToVersion != 2 || sum.SecretsRotated != 1 || sum.RecordingsRewritten != 2 || sum.RecordingsRowsOnly != 0 {
		t.Fatalf("summary = %+v", sum)
	}
	assertRotated(t, f)
}

// TestRotateCrashPointsConverge stops a rotation at each named point, then runs
// it again with the same keys. The second run must finish with the same state
// as an uninterrupted rotation.
func TestRotateCrashPointsConverge(t *testing.T) {
	tests := []struct {
		name  string
		point string
	}{
		{"after secrets transaction", pointAfterSecretsTx},
		{"after recording temporary file before rename", pointAfterRecordingTemp},
		{"between recording rename and row update", pointAfterRecordingFile},
		{"after final transaction before marker removal", pointAfterFinalTx},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			withCrashAt(t, tt.point)
			if _, err := Rotate(context.Background(), f.options(f.newKey)); err == nil {
				t.Fatal("injected crash did not stop the rotation")
			}
			if _, err := os.Stat(filepath.Join(f.dataDir, datadir.RotationMarker)); err != nil {
				t.Fatalf("crash left no marker to resume from: %v", err)
			}
			crashHook = nil
			if _, err := Rotate(context.Background(), f.options(f.newKey)); err != nil {
				t.Fatalf("resumed Rotate: %v", err)
			}
			assertRotated(t, f)
		})
	}
}

// TestRotateRefusesResumeWithDifferentKeys checks that a half-finished rotation
// can only be finished with the two keys it started with. A different new key or
// a different old key is refused, and the marker is left for the right keys.
func TestRotateRefusesResumeWithDifferentKeys(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(f *fixture) Options
		wantErr string
	}{
		{"different new key", func(f *fixture) Options { return f.options(randKey(t)) }, "same old and new keys"},
		{"different old key", func(f *fixture) Options {
			opts := f.options(f.newKey)
			opts.OldKey = randKey(t)
			return opts
		}, "same old and new keys"},
		{"marker target the database version does not lead to", func(f *fixture) Options {
			// The keys match the marker, but its target skips a version. The
			// database is at version 1, so a marker that is not at 2 is stale.
			rewriteMarkerTarget(t, f.dataDir, 3)
			return f.options(f.newKey)
		}, "marker expects"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			withCrashAt(t, pointAfterSecretsTx)
			if _, err := Rotate(context.Background(), f.options(f.newKey)); err == nil {
				t.Fatal("injected crash did not stop the rotation")
			}
			crashHook = nil
			_, err := Rotate(context.Background(), tt.mutate(f))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("resume with a %s: %v, want %q", tt.name, err, tt.wantErr)
			}
			if _, err := os.Stat(filepath.Join(f.dataDir, datadir.RotationMarker)); err != nil {
				t.Fatalf("refused resume removed the marker: %v", err)
			}
		})
	}
}

// rewriteMarkerTarget changes the target version of the marker a crashed rotation
// left, keeping its fingerprints, so the marker names a version the database does
// not lead to.
func rewriteMarkerTarget(t *testing.T, dataDir string, target int) {
	t.Helper()
	m, err := readMarker(dataDir)
	if err != nil || m == nil {
		t.Fatalf("read marker: %v", err)
	}
	m.TargetVersion = target
	if err := writeMarker(dataDir, *m); err != nil {
		t.Fatal(err)
	}
}

// TestRotateRemovesStaleMarkerTempFile checks that a marker temporary file left
// by a crash during marker creation neither blocks the rotation nor survives it.
// The marker itself is only ever published whole, by rename.
func TestRotateRemovesStaleMarkerTempFile(t *testing.T) {
	f := newFixture(t)
	stale := filepath.Join(f.dataDir, datadir.RotationMarker+markerTempSuffix)
	if err := os.WriteFile(stale, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Rotate(context.Background(), f.options(f.newKey)); err != nil {
		t.Fatalf("Rotate with a stale marker temporary file: %v", err)
	}
	assertRotated(t, f)
}

// TestRotateRewritesLeftoverTemporaryFileOnResume covers a crash between the
// temporary file and its rename. The resumed run must remove the stale temporary
// file and rewrite the recording, so the final state matches an uninterrupted
// rotation.
func TestRotateRewritesLeftoverTemporaryFileOnResume(t *testing.T) {
	f := newFixture(t)
	withCrashAt(t, pointAfterRecordingTemp)
	if _, err := Rotate(context.Background(), f.options(f.newKey)); err == nil {
		t.Fatal("injected crash did not stop the rotation")
	}
	tmp := filepath.Join(f.dataDir, filepath.FromSlash(recording.RelPath("alice", recComplete))) + rotatingSuffix
	if _, err := os.Stat(tmp); err != nil {
		t.Fatalf("crash left no temporary file to resume past: %v", err)
	}
	crashHook = nil
	if _, err := Rotate(context.Background(), f.options(f.newKey)); err != nil {
		t.Fatalf("resumed Rotate: %v", err)
	}
	assertRotated(t, f)
}

// TestRotateSummaryCountsLeftBehindItems checks the counts of items the rotation
// deliberately leaves under the old key. A failed row with a file and a
// .damaged copy are counted. A deleted row has no file and is not counted.
func TestRotateSummaryCountsLeftBehindItems(t *testing.T) {
	f := newFixture(t)
	seedLeftBehind(t, f)
	sum, err := Rotate(context.Background(), f.options(f.newKey))
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if sum.FailedFilesLeft != 1 {
		t.Fatalf("failed recording files left = %d, want 1", sum.FailedFilesLeft)
	}
	if sum.DamagedCopies != 1 {
		t.Fatalf("damaged copies left = %d, want 1", sum.DamagedCopies)
	}
	if sum.SecretsRotated != 1 || sum.RecordingsRewritten != 2 {
		t.Fatalf("summary = %+v", sum)
	}
}

// seedLeftBehind adds one failed recording with a file, one deleted recording
// with no file, and a .damaged copy beside a complete recording. They are the
// items the summary reports and the rotation leaves alone.
func seedLeftBehind(t *testing.T, f *fixture) {
	t.Helper()
	ctx := context.Background()
	raw := openRaw(t, filepath.Join(f.dataDir, datadir.DatabaseFile))
	mustExec(t, raw, `INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at)
		VALUES ('call-failed', 'alice', 'alice-tel', 'alice-ai', 'k-failed', '+14155550122', 'ended', 300, ?, ?, ?),
		       ('call-deleted', 'alice', 'alice-tel', 'alice-ai', 'k-deleted', '+14155550133', 'ended', 300, ?, ?, ?)`,
		fxTime, fxTime, fxTime, fxTime, fxTime, fxTime)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	st := openStore(t, f.dataDir)
	// The failed row keeps the file a production writer made under key 1. The
	// status is set by SQL, as the fixture sets parent rows.
	f.writeRecording(t, st, "rec-failed", "call-failed", false)
	if err := st.InsertRecording(ctx, storage.Recording{
		ID: "rec-deleted", CallID: "call-deleted", OwnerUserID: "alice",
		StoragePath: recording.RelPath("alice", "rec-deleted"), KeyVersion: 1, CreatedAt: fxTime,
	}); err != nil {
		t.Fatal(err)
	}
	raw = openRaw(t, filepath.Join(f.dataDir, datadir.DatabaseFile))
	mustExec(t, raw, `UPDATE recordings SET status = 'failed', finalized_at = ? WHERE id = 'rec-failed'`, fxTime)
	mustExec(t, raw, `UPDATE recordings SET status = 'deleted', finalized_at = ? WHERE id = 'rec-deleted'`, fxTime)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	damaged := filepath.Join(f.dataDir, filepath.FromSlash(recording.RelPath("alice", recComplete))) + ".damaged"
	if err := os.WriteFile(damaged, []byte("damaged copy"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRotateRefusesUnsafeStates checks each precondition that must hold before
// anything is written. Each case leaves the data directory exactly as it was:
// no marker, and the secret still at version 1.
func TestRotateRefusesUnsafeStates(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, f *fixture) Options
		wantErr string
		// noDatabase marks a case where the database must not exist afterwards.
		noDatabase bool
	}{
		{
			name: "data directory held by a running server",
			prepare: func(t *testing.T, f *fixture) Options {
				lock, err := datadir.AcquireLock(f.dataDir)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = lock.Close() })
				return f.options(f.newKey)
			},
			wantErr: "stop it first",
		},
		{
			name: "non-terminal call",
			prepare: func(t *testing.T, f *fixture) Options {
				mustExecPath(t, f.dataDir, `INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
					VALUES ('call-live', 'alice', 'alice-tel', 'alice-ai', 'k-live', '+14155550199', 'queued', 300, ?, ?)`, fxTime, fxTime)
				return f.options(f.newKey)
			},
			wantErr: "not finished",
		},
		{
			name: "recording still in progress",
			prepare: func(t *testing.T, f *fixture) Options {
				mustExecPath(t, f.dataDir, `INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at)
					VALUES ('call-live', 'alice', 'alice-tel', 'alice-ai', 'k-live', '+14155550199', 'ended', 300, ?, ?, ?)`, fxTime, fxTime, fxTime)
				st := openStore(t, f.dataDir)
				if err := st.InsertRecording(context.Background(), storage.Recording{
					ID: "rec-live", CallID: "call-live", OwnerUserID: "alice",
					StoragePath: recording.RelPath("alice", "rec-live"), KeyVersion: 1, CreatedAt: fxTime,
				}); err != nil {
					t.Fatal(err)
				}
				return f.options(f.newKey)
			},
			wantErr: "still in progress",
		},
		{
			name: "old key does not match the database",
			prepare: func(t *testing.T, f *fixture) Options {
				opts := f.options(f.newKey)
				opts.OldKey = randKey(t)
				return opts
			},
			wantErr: "does not open",
		},
		{
			name: "new key equals the old key",
			prepare: func(t *testing.T, f *fixture) Options {
				return f.options(f.oldKey)
			},
			wantErr: "same as the current key",
		},
		{
			// The database names its key by a persisted check. A supplied old key
			// that does not match that check is refused before any row is read.
			name: "old key does not match the persisted check",
			prepare: func(t *testing.T, f *fixture) Options {
				check, err := secrets.KeyCheck(f.oldKey)
				if err != nil {
					t.Fatal(err)
				}
				mustExecPath(t, f.dataDir, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)`,
					storage.MasterKeyCheckKey, check, fxTime)
				opts := f.options(f.newKey)
				opts.OldKey = randKey(t)
				return opts
			},
			wantErr: "does not match this database",
		},
		{
			// storage.Open would create an empty database here and stamp it at
			// key version 2. The refusal must come before the database is opened.
			name: "database absent",
			prepare: func(t *testing.T, f *fixture) Options {
				if err := os.Remove(filepath.Join(f.dataDir, datadir.DatabaseFile)); err != nil {
					t.Fatal(err)
				}
				return f.options(f.newKey)
			},
			wantErr:    "nothing to rotate",
			noDatabase: true,
		},
		{
			name: "interrupted restore present",
			prepare: func(t *testing.T, f *fixture) Options {
				if err := os.WriteFile(filepath.Join(f.dataDir, datadir.RestoreMarker), []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
				return f.options(f.newKey)
			},
			wantErr: "interrupted restore",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			opts := tt.prepare(t, f)
			_, err := Rotate(context.Background(), opts)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Rotate error = %v, want it to contain %q", err, tt.wantErr)
			}
			if _, statErr := os.Stat(filepath.Join(f.dataDir, datadir.RotationMarker)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("refused rotation left a marker: %v", statErr)
			}
			if tt.noDatabase {
				if _, statErr := os.Stat(filepath.Join(f.dataDir, datadir.DatabaseFile)); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("refused rotation created a database: %v", statErr)
				}
				return
			}
			if v := secretVersion(t, f.dataDir, f.secretID); v != 1 {
				t.Fatalf("refused rotation changed the secret to version %d", v)
			}
		})
	}
}

func openStore(t *testing.T, dataDir string) *storage.Store {
	t.Helper()
	st, err := storage.Open(context.Background(), filepath.Join(dataDir, datadir.DatabaseFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func mustExecPath(t *testing.T, dataDir, q string, args ...any) {
	t.Helper()
	db := openRaw(t, filepath.Join(dataDir, datadir.DatabaseFile))
	defer func() { _ = db.Close() }()
	mustExec(t, db, q, args...)
}

func secretVersion(t *testing.T, dataDir, id string) int {
	t.Helper()
	db := openRaw(t, filepath.Join(dataDir, datadir.DatabaseFile))
	defer func() { _ = db.Close() }()
	var v int
	if err := db.QueryRow(`SELECT key_version FROM secrets WHERE id = ?`, id).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return v
}
