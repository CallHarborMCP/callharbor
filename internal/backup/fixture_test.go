package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

const fxTime = "2026-12-01T12:00:00.000Z"

// fixture is a real data directory: a migrated database with a user, an
// encrypted secret, a telephony and AI profile, a call with a transcript turn,
// and one finalized encrypted recording file. Everything goes through the
// production writers, except raw SQL for the parent rows the storage layer
// does not expose.
type fixture struct {
	dataDir   string
	master    []byte
	ring      *secrets.Keyring
	store     *storage.Store
	secretID  string
	secretVal []byte
	plain     []byte
	recID     string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	f := &fixture{dataDir: t.TempDir(), recID: "rec-1"}
	f.master = make([]byte, secrets.KeySize)
	if _, err := rand.Read(f.master); err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyring(1, map[int][]byte{1: f.master})
	if err != nil {
		t.Fatal(err)
	}
	f.ring = ring

	dbPath := filepath.Join(f.dataDir, dbFileName)
	st, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	f.store = st
	t.Cleanup(func() { _ = st.Close() })

	// Parent rows: a user first, then the secret it owns, then the profiles.
	raw := openRaw(t, dbPath)
	mustExec(t, raw, `INSERT INTO users (id, username, role, password_hash, created_at, updated_at)
		VALUES ('alice', 'alice', 'user', 'hash', ?, ?)`, fxTime, fxTime)

	box, err := secrets.NewBox(ring)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := secrets.NewService(box, st, time.Now, func() string { return "sec-1" })
	if err != nil {
		t.Fatal(err)
	}
	f.secretVal = []byte("tel-api-key-plaintext")
	f.secretID, err = svc.Put(ctx, "alice", "telnyx", "telnyx_api_key", f.secretVal)
	if err != nil {
		t.Fatal(err)
	}

	mustExec(t, raw, `INSERT INTO telephony_profiles (id, owner_user_id, name, provider, caller_number, api_secret_id, created_at, updated_at)
		VALUES ('alice-tel', 'alice', 'main', 'telnyx', '+14155550100', ?, ?, ?)`, f.secretID, fxTime, fxTime)
	mustExec(t, raw, `INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, created_at, updated_at)
		VALUES ('alice-ai', 'alice', 'live', 'live_ws', 'https://ai.example.test', 'm', 'v', ?, ?)`, fxTime, fxTime)
	mustExec(t, raw, `INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
		VALUES ('alice-call', 'alice', 'alice-tel', 'alice-ai', 'k1', '+14155550111', 'queued', 300, ?, ?)`, fxTime, fxTime)
	mustExec(t, raw, `INSERT INTO transcript_turns (call_id, owner_user_id, seq, speaker, finality, started_ms, text, recorded_at)
		VALUES ('alice-call', 'alice', 1, 'callee', 'final', 0, 'hello there', ?)`, fxTime)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	f.plain = make([]byte, 2*recording.SegmentSize+40)
	if _, err := rand.Read(f.plain); err != nil {
		t.Fatal(err)
	}
	f.writeRecording(t, f.recID, "alice-call", f.plain)
	return f
}

// writeRecording writes a finalized encrypted file through the production
// writer and records a complete row for it, the way the call path does.
func (f *fixture) writeRecording(t *testing.T, id, callID string, plain []byte) {
	t.Helper()
	ctx := context.Background()
	var h recording.Header
	h.KeyVersion = 1
	h.SampleRate = 16000
	if _, err := rand.Read(h.Salt[:]); err != nil {
		t.Fatal(err)
	}
	key, err := f.ring.DeriveRecordingKey(1, h.Salt[:])
	if err != nil {
		t.Fatal(err)
	}
	w, err := recording.CreateFile(f.dataDir, "alice", id, h, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.store.InsertRecording(ctx, storage.Recording{
		ID: id, CallID: callID, OwnerUserID: "alice",
		StoragePath: recording.RelPath("alice", id), KeyVersion: 1, CreatedAt: fxTime,
	}); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(plain)
	ok, err := f.store.FinalizeRecording(ctx, storage.RecordingFinal{
		ID: id, Status: storage.RecordingStatusComplete, ByteCount: int64(len(plain)),
		DurationMS: 1, SHA256: hex.EncodeToString(sum[:]), FinalizedAt: fxTime, ExpiresAt: fxTime,
	})
	if err != nil || !ok {
		t.Fatalf("finalize %s: wrote=%v err=%v", id, ok, err)
	}
}

func (f *fixture) opts(t *testing.T, outDir string, now time.Time) Options {
	t.Helper()
	return Options{
		DataDir: f.dataDir, OutDir: outDir, RetentionDays: 30,
		Master: f.master, Now: func() time.Time { return now },
	}
}

func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	return db
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("seed: %v\n%s", err, q)
	}
}

// fixedNow is a stable clock for backup names: 2026-12-01 12:00:00 UTC.
var fixedNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// sameBytes reports whether two byte slices are equal, for assertions on
// recovered plaintext.
func sameBytes(a, b []byte) bool { return bytes.Equal(a, b) }
