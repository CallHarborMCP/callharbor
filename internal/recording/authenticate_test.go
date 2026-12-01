package recording

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

// authFileState captures the bytes and modification time of a file, so a test
// can prove that Authenticate left it exactly as it was.
type authFileState struct {
	data  []byte
	mtime time.Time
}

func snapshotFile(t *testing.T, path string) authFileState {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return authFileState{data: data, mtime: st.ModTime()}
}

func assertFileUnchanged(t *testing.T, path string, before authFileState) {
	t.Helper()
	after := snapshotFile(t, path)
	if !bytes.Equal(before.data, after.data) {
		t.Fatal("Authenticate changed the file bytes")
	}
	if !before.mtime.Equal(after.mtime) {
		t.Fatalf("Authenticate changed the mtime: %v -> %v", before.mtime, after.mtime)
	}
}

// pinMtime sets a known old modification time, so any later write would move it.
func pinMtime(t *testing.T, path string) {
	t.Helper()
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func authWith(dataDir, rel string, ring *secrets.Keyring) (RecoverResult, error) {
	return Authenticate(RecoverInput{
		DataDir: dataDir, RelPath: rel, RecordingID: "rec-1", OwnerID: "alice",
		KeyVersion: 1, Ring: ring,
	})
}

func TestAuthenticateCompleteFile(t *testing.T) {
	plain := samplePlain(2*SegmentSize + 40)
	dataDir, rel, ring := recoverFixture(t, plain, true)
	path := filepath.Join(dataDir, rel)
	pinMtime(t, path)
	before := snapshotFile(t, path)

	res, err := authWith(dataDir, rel, ring)
	if err != nil {
		t.Fatalf("complete file: err = %v", err)
	}
	if !res.Complete || res.Damaged || res.PlainBytes != int64(len(plain)) {
		t.Fatalf("result = %+v, want complete with %d bytes", res, len(plain))
	}
	assertFileUnchanged(t, path, before)
}

func TestAuthenticateTamperedByteFails(t *testing.T) {
	plain := samplePlain(3 * SegmentSize)
	dataDir, rel, ring := recoverFixture(t, plain, true)
	path := filepath.Join(dataDir, rel)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[HeaderSize+(SegmentSize+TagSize)+5] ^= 0x80 // damage segment 1
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	pinMtime(t, path)
	before := snapshotFile(t, path)

	if _, err := authWith(dataDir, rel, ring); !errors.Is(err, ErrNotComplete) {
		t.Fatalf("tampered byte: err = %v, want ErrNotComplete", err)
	}
	assertFileUnchanged(t, path, before)
}

func TestAuthenticateTruncatedFileFails(t *testing.T) {
	plain := samplePlain(2*SegmentSize + 40)
	dataDir, rel, ring := recoverFixture(t, plain, true)
	path := filepath.Join(dataDir, rel)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, st.Size()-5); err != nil {
		t.Fatal(err)
	}
	pinMtime(t, path)
	before := snapshotFile(t, path)

	if _, err := authWith(dataDir, rel, ring); !errors.Is(err, ErrNotComplete) {
		t.Fatalf("truncated file: err = %v, want ErrNotComplete", err)
	}
	assertFileUnchanged(t, path, before)
}

func TestAuthenticateWrongKeyFails(t *testing.T) {
	dataDir, rel, _ := recoverFixture(t, samplePlain(SegmentSize+100), true)
	other, err := secrets.NewKeyring(1, map[int][]byte{1: bytes.Repeat([]byte{0x22}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dataDir, rel)
	pinMtime(t, path)
	before := snapshotFile(t, path)

	if _, err := authWith(dataDir, rel, other); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("wrong key: err = %v, want ErrCorrupt", err)
	}
	assertFileUnchanged(t, path, before)
}

// A crashed file has authentic full segments and no final. Recover would reseal
// it; Authenticate must only report it as not complete and leave it alone.
func TestAuthenticateCrashedFileNotCompleteAndUnchanged(t *testing.T) {
	dataDir, rel, ring := recoverFixture(t, samplePlain(2*SegmentSize+40), false)
	path := filepath.Join(dataDir, rel)
	pinMtime(t, path)
	before := snapshotFile(t, path)

	res, err := authWith(dataDir, rel, ring)
	if !errors.Is(err, ErrNotComplete) {
		t.Fatalf("crashed file: err = %v, want ErrNotComplete", err)
	}
	if res.Complete || res.PlainBytes != 2*SegmentSize {
		t.Fatalf("result = %+v, want not complete with %d bytes", res, 2*SegmentSize)
	}
	assertFileUnchanged(t, path, before)
}

// Bytes after an authentic final are not part of the recording. Recover would
// trim them; Authenticate must refuse and keep them.
func TestAuthenticateTrailingBytesFailAndUnchanged(t *testing.T) {
	dataDir, rel, ring := recoverFixture(t, samplePlain(2*SegmentSize+40), true)
	path := filepath.Join(dataDir, rel)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte{0x7f}); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	pinMtime(t, path)
	before := snapshotFile(t, path)

	if _, err := authWith(dataDir, rel, ring); !errors.Is(err, ErrNotComplete) {
		t.Fatalf("trailing byte: err = %v, want ErrNotComplete", err)
	}
	assertFileUnchanged(t, path, before)
}

func TestAuthenticateMissingFile(t *testing.T) {
	dataDir, rel, ring := recoverFixture(t, samplePlain(10), true)
	if err := os.Remove(filepath.Join(dataDir, rel)); err != nil {
		t.Fatal(err)
	}
	if _, err := authWith(dataDir, rel, ring); !errors.Is(err, ErrMissing) {
		t.Fatalf("missing file: err = %v, want ErrMissing", err)
	}
}

func TestAuthenticateNoKeyring(t *testing.T) {
	dataDir, rel, _ := recoverFixture(t, samplePlain(10), true)
	if _, err := authWith(dataDir, rel, nil); !errors.Is(err, ErrNoKeyring) {
		t.Fatalf("nil keyring: err = %v, want ErrNoKeyring", err)
	}
}
