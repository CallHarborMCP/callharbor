package keyrotate

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/storage/storagetest"
)

const fxTime = "2026-12-01T12:00:00.000Z"

// fixture is a real data directory at key version 1: a migrated database with
// an owner, one encrypted secret, profiles, two ended calls, and one complete
// and one partial recording. Secrets and files come from the production
// writers; parent rows are raw SQL, as in the backup fixture.
type fixture struct {
	dataDir  string
	oldKey   []byte
	newKey   []byte
	secretID string
	secretPT []byte
	// plain maps a recording id to its authenticated plaintext.
	plain map[string][]byte
}

const (
	recComplete = "rec-complete"
	recPartial  = "rec-partial"
)

func randKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, secrets.KeySize)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	f := &fixture{dataDir: t.TempDir(), oldKey: randKey(t), newKey: randKey(t), plain: map[string][]byte{}}

	dbPath := filepath.Join(f.dataDir, datadir.DatabaseFile)
	st := storagetest.OpenMigrated(t, dbPath)
	raw := openRaw(t, dbPath)
	mustExec(t, raw, `INSERT INTO users (id, username, role, password_hash, created_at, updated_at)
		VALUES ('alice', 'alice', 'user', 'hash', ?, ?)`, fxTime, fxTime)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	box, err := secrets.NewBox(mustRing(t, 1, f.oldKey))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := secrets.NewService(box, st, time.Now, func() string { return "sec-1" })
	if err != nil {
		t.Fatal(err)
	}
	f.secretPT = []byte("tel-api-key-plaintext")
	f.secretID, err = svc.Put(ctx, "alice", "telnyx", secrets.PurposeTelnyxAPIKey, f.secretPT)
	if err != nil {
		t.Fatal(err)
	}

	raw = openRaw(t, dbPath)
	mustExec(t, raw, `INSERT INTO telephony_profiles (id, owner_user_id, name, provider, caller_number, api_secret_id, created_at, updated_at)
		VALUES ('alice-tel', 'alice', 'main', 'telnyx', '+14155550100', ?, ?, ?)`, f.secretID, fxTime, fxTime)
	mustExec(t, raw, `INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, created_at, updated_at)
		VALUES ('alice-ai', 'alice', 'live', 'live_ws', 'https://ai.example.test', 'm', 'v', ?, ?)`, fxTime, fxTime)
	for _, id := range []string{"call-complete", "call-partial"} {
		mustExec(t, raw, `INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at)
			VALUES (?, 'alice', 'alice-tel', 'alice-ai', ?, '+14155550111', 'ended', 300, ?, ?, ?)`, id, "k-"+id, fxTime, fxTime, fxTime)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	f.writeRecording(t, st, recComplete, "call-complete", false)
	f.writeRecording(t, st, recPartial, "call-partial", true)
	return f
}

// writeRecording writes a recording through the production writer under key
// version 1 and records its row. A partial recording keeps only its
// authenticated prefix, resealed as recovery does.
func (f *fixture) writeRecording(t *testing.T, st *storage.Store, id, callID string, partial bool) {
	t.Helper()
	ctx := context.Background()
	var h recording.Header
	h.KeyVersion = 1
	h.SampleRate = 16000
	if _, err := rand.Read(h.Salt[:]); err != nil {
		t.Fatal(err)
	}
	key, err := mustRing(t, 1, f.oldKey).DeriveRecordingKey(1, h.Salt[:])
	if err != nil {
		t.Fatal(err)
	}
	w, err := recording.CreateFile(f.dataDir, "alice", id, h, key)
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 2*recording.SegmentSize+40)
	if _, err := rand.Read(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if partial {
		// The 40 buffered bytes never reached the file. Reseal keeps the two
		// full segments as the authenticated prefix.
		plain = plain[:2*recording.SegmentSize]
		if _, err := w.Reseal(); err != nil {
			t.Fatal(err)
		}
	} else if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.plain[id] = plain
	if err := st.InsertRecording(ctx, storage.Recording{
		ID: id, CallID: callID, OwnerUserID: "alice",
		StoragePath: recording.RelPath("alice", id), KeyVersion: 1, CreatedAt: fxTime,
	}); err != nil {
		t.Fatal(err)
	}
	status := storage.RecordingStatusComplete
	if partial {
		status = storage.RecordingStatusPartial
	}
	ok, err := st.FinalizeRecording(ctx, storage.RecordingFinal{
		ID: id, Status: status, ByteCount: int64(len(plain)), DurationMS: 1,
		SampleRate: 16000, FinalizedAt: fxTime, ExpiresAt: fxTime,
	})
	if err != nil || !ok {
		t.Fatalf("finalize %s: wrote=%v err=%v", id, ok, err)
	}
}

// readPlain decrypts recording id under ring through the production reader and
// returns its plaintext, which must be wantLen bytes long.
func readPlain(t *testing.T, dataDir string, ring *secrets.Keyring, id string, wantLen int) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dataDir, filepath.FromSlash(recording.RelPath("alice", id))))
	if err != nil {
		t.Fatal(err)
	}
	h, err := recording.DecodeHeader(data[:recording.HeaderSize])
	if err != nil {
		t.Fatal(err)
	}
	key, err := ring.DeriveRecordingKey(h.KeyVersion, h.Salt[:])
	if err != nil {
		t.Fatal(err)
	}
	r, err := recording.NewReader(bytes.NewReader(data), int64(len(data)), data[:recording.HeaderSize],
		h, key, id, "alice", int64(wantLen))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func mustRing(t *testing.T, version int, key []byte) *secrets.Keyring {
	t.Helper()
	ring, err := secrets.NewKeyring(version, map[int][]byte{version: key})
	if err != nil {
		t.Fatal(err)
	}
	return ring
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
