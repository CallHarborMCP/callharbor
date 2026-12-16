package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/keyrotate"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

// A backup taken after a key rotation restores with the new key and not the
// old one. The fixture is rotated through the real rotation engine, then backed
// up, and the restored database must open its secret and recording under the
// new key at version 2.
func TestRestoreAfterRotationNeedsNewKey(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	oldKey, newKey := rotateFixture(t, f)

	out := filepath.Join(t.TempDir(), "out")
	if _, err := Create(ctx, f.opts(t, out, fixedNow)); err != nil {
		t.Fatalf("Create after rotation: %v", err)
	}
	backupDir := filepath.Join(out, fixedBackupName)

	target := t.TempDir()
	if _, err := Restore(ctx, restoreOpts(backupDir, target, newKey)); err != nil {
		t.Fatalf("restore with the new key: %v", err)
	}
	got := readPlainRecording(t, target, f.ring, f.recID, "alice", len(f.plain))
	if !bytes.Equal(got, f.plain) {
		t.Fatal("restored recording differs from the rotated plaintext")
	}

	// The pre-rotation key is the real old key, so the refusal is about the key
	// version, not about an all-zero key that was never configured.
	if _, err := Restore(ctx, restoreOpts(backupDir, t.TempDir(), oldKey)); err == nil {
		t.Fatal("restore with the pre-rotation key was accepted")
	}
}

// TestCreateRefusesKeyThatDoesNotMatchRotatedDatabase checks that backup stops
// before publishing when the supplied key is the pre-rotation key. Its manifest
// would name that key while the rows are at the new version, so restore could
// accept a backup it cannot open.
func TestCreateRefusesKeyThatDoesNotMatchRotatedDatabase(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	oldKey, _ := rotateFixture(t, f)
	out := filepath.Join(t.TempDir(), "out")
	opts := f.opts(t, out, fixedNow)
	opts.Master = oldKey
	if _, err := Create(ctx, opts); err == nil || !strings.Contains(err.Error(), "does not match this database") {
		t.Fatalf("Create with the pre-rotation key: %v", err)
	}
	if got := entryNames(t, out); len(got) != 0 {
		t.Fatalf("refused backup published entries: %v", got)
	}
}

// rotateFixture ends the fixture's call, rotates the data directory to a fresh
// key through the production engine, and points the fixture at the new key and
// its ring. It returns the pre-rotation key and the new key.
func rotateFixture(t *testing.T, f *fixture) (oldKey, newKey []byte) {
	t.Helper()
	ctx := context.Background()
	raw := openRaw(t, filepath.Join(f.dataDir, dbFileName))
	mustExec(t, raw, `UPDATE calls SET status = 'ended', ended_at = ? WHERE id = 'alice-call'`, fxTime)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	oldKey = f.master
	newKey = make([]byte, secrets.KeySize)
	if _, err := rand.Read(newKey); err != nil {
		t.Fatal(err)
	}
	if _, err := keyrotate.Rotate(ctx, keyrotate.Options{
		DataDir: f.dataDir, OldKey: oldKey, NewKey: newKey, Now: func() time.Time { return fixedNow },
	}); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	f.master = newKey
	ring, err := secrets.NewKeyring(2, map[int][]byte{2: newKey})
	if err != nil {
		t.Fatal(err)
	}
	f.ring = ring
	return oldKey, newKey
}
