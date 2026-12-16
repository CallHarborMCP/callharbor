package keyrotate

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// rotatingSuffix names the temporary file a rewrite fills before it is renamed
// over the original. No row points at it, and a stale one from a crash is
// removed before the next attempt.
const rotatingSuffix = ".rotating"

// recordingPath returns the file of a row. The stored path must be the one its
// id derives, as recovery and restore require.
func recordingPath(dataDir string, r storage.Recording) (string, error) {
	if r.StoragePath != recording.RelPath(r.OwnerUserID, r.ID) {
		return "", errors.New("storage path does not match its id")
	}
	return filepath.Join(dataDir, filepath.FromSlash(r.StoragePath)), nil
}

// readHeader returns the raw and decoded header of the file at path.
func readHeader(path string) ([]byte, recording.Header, error) {
	f, err := os.Open(path) // #nosec G304 -- path comes from recordingPath
	if err != nil {
		return nil, recording.Header{}, fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, recording.HeaderSize)
	if _, err := io.ReadFull(f, head); err != nil {
		return nil, recording.Header{}, fmt.Errorf("read header: %w", err)
	}
	h, err := recording.DecodeHeader(head)
	if err != nil {
		return nil, recording.Header{}, err
	}
	return head, h, nil
}

// inspect authenticates one complete or partial file. The file header names the
// key version that sealed it, and the header is authoritative: a row may lag the
// file by one version after a crash between rewrite and row update, and never
// lead it. It returns the header's key version and the authenticated result.
func inspect(dataDir string, r storage.Recording, cur, target int, oldRing, newRing *secrets.Keyring) (int, recording.RecoverResult, error) {
	path, err := recordingPath(dataDir, r)
	if err != nil {
		return 0, recording.RecoverResult{}, err
	}
	_, h, err := readHeader(path)
	if err != nil {
		return 0, recording.RecoverResult{}, err
	}
	var ring *secrets.Keyring
	switch h.KeyVersion {
	case cur:
		ring = oldRing
	case target:
		ring = newRing
	default:
		return 0, recording.RecoverResult{}, fmt.Errorf("file is at key version %d; expected %d or %d", h.KeyVersion, cur, target)
	}
	// The row may lag the file by one version after a crash between the rename
	// and the row update. It may never name a version above the file's.
	lagging := r.KeyVersion == cur && h.KeyVersion == target
	if r.KeyVersion != h.KeyVersion && !lagging {
		return 0, recording.RecoverResult{}, fmt.Errorf("row names key version %d but the file is at %d", r.KeyVersion, h.KeyVersion)
	}
	res, err := recording.Authenticate(recording.RecoverInput{
		DataDir: dataDir, RelPath: r.StoragePath, RecordingID: r.ID,
		OwnerID: r.OwnerUserID, KeyVersion: h.KeyVersion, Ring: ring,
	})
	if err != nil {
		return 0, res, fmt.Errorf("does not authenticate: %w", err)
	}
	return h.KeyVersion, res, nil
}

// rewriteRecording brings one row's file to the target key. A file already at
// the target is left alone and reported as false, so the caller only updates the
// row. A file at the old key is streamed through the old reader into a new
// writer: the plaintext, sample rate and completeness are the same, with a fresh
// salt under the new key. The new file is fsynced, renamed over the original,
// and the directory is fsynced before the function returns true.
func rewriteRecording(dataDir string, r storage.Recording, cur, target int, oldRing, newRing *secrets.Keyring) (bool, error) {
	version, res, err := inspect(dataDir, r, cur, target, oldRing, newRing)
	if err != nil {
		return false, fmt.Errorf("recording %s: %w", r.ID, err)
	}
	if version == target {
		return false, nil
	}
	path, err := recordingPath(dataDir, r)
	if err != nil {
		return false, err
	}
	head, h, err := readHeader(path)
	if err != nil {
		return false, fmt.Errorf("recording %s: %w", r.ID, err)
	}
	src, err := os.Open(path) // #nosec G304 -- path comes from recordingPath
	if err != nil {
		return false, fmt.Errorf("recording %s: open: %w", r.ID, err)
	}
	defer func() { _ = src.Close() }()
	st, err := src.Stat()
	if err != nil {
		return false, fmt.Errorf("recording %s: stat: %w", r.ID, err)
	}
	oldKey, err := oldRing.DeriveRecordingKey(cur, h.Salt[:])
	if err != nil {
		return false, err
	}
	rd, err := recording.NewReader(src, st.Size(), head, h, oldKey, r.ID, r.OwnerUserID, res.PlainBytes)
	if err != nil {
		return false, fmt.Errorf("recording %s: reader: %w", r.ID, err)
	}

	nh := recording.Header{KeyVersion: target, SampleRate: h.SampleRate}
	if _, err := rand.Read(nh.Salt[:]); err != nil {
		return false, fmt.Errorf("recording %s: salt: %w", r.ID, err)
	}
	newKey, err := newRing.DeriveRecordingKey(target, nh.Salt[:])
	if err != nil {
		return false, err
	}
	tmp := path + rotatingSuffix
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("recording %s: remove stale temporary file: %w", r.ID, err)
	}
	w, err := recording.NewWriter(tmp, nh, newKey, r.ID, r.OwnerUserID)
	if err != nil {
		return false, fmt.Errorf("recording %s: create temporary file: %w", r.ID, err)
	}
	if err := copyPlain(w, rd); err != nil {
		_ = w.Close()
		_ = os.Remove(tmp)
		return false, fmt.Errorf("recording %s: rewrite: %w", r.ID, err)
	}
	if w.Bytes() != res.PlainBytes {
		_ = w.Close()
		_ = os.Remove(tmp)
		return false, fmt.Errorf("recording %s: rewrote %d bytes, authenticated %d", r.ID, w.Bytes(), res.PlainBytes)
	}
	// Close seals the final segment with the writer's final flag, fsyncs and
	// closes, so the new file is complete exactly when the old one was.
	if err := w.Close(); err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("recording %s: finish temporary file: %w", r.ID, err)
	}
	// The temporary file must authenticate under the new key and carry the same
	// plaintext before it replaces the original. Otherwise a writer bug would
	// destroy the only good copy.
	if err := authenticateTemp(dataDir, r, target, newRing, res.PlainBytes); err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("recording %s: temporary file: %w", r.ID, err)
	}
	if err := src.Close(); err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("recording %s: close original: %w", r.ID, err)
	}
	// A crash here leaves the temporary file behind, which the next run removes
	// before it rewrites the file again. The original is untouched.
	if err := crashPoint(pointAfterRecordingTemp); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("recording %s: rename: %w", r.ID, err)
	}
	if err := datadir.SyncDir(filepath.Dir(path)); err != nil {
		return false, err
	}
	if err := crashPoint(pointAfterRecordingFile); err != nil {
		return false, err
	}
	return true, nil
}

// authenticateTemp checks the rewritten temporary file end to end under the new
// key: every segment authenticates, the file is complete, and its plaintext
// length equals the original's.
func authenticateTemp(dataDir string, r storage.Recording, target int, newRing *secrets.Keyring, wantPlain int64) error {
	res, err := recording.Authenticate(recording.RecoverInput{
		DataDir: dataDir, RelPath: r.StoragePath + rotatingSuffix, RecordingID: r.ID,
		OwnerID: r.OwnerUserID, KeyVersion: target, Ring: newRing,
	})
	if err != nil {
		return fmt.Errorf("does not authenticate under the new key: %w", err)
	}
	if res.PlainBytes != wantPlain {
		return fmt.Errorf("holds %d plaintext bytes, want %d", res.PlainBytes, wantPlain)
	}
	return nil
}

// copyPlain moves plaintext from rd into w in segment-sized pieces.
func copyPlain(w *recording.Writer, rd io.Reader) error {
	buf := make([]byte, recording.SegmentSize)
	for {
		n, err := rd.Read(buf)
		if n > 0 {
			if werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
