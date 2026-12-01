package recording

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrNotComplete reports that a recording file authenticated only in part: it
// has no authentic final segment, or it has damage, or it has bytes after its
// final segment. Such a file is not a finished recording, so restore refuses it.
var ErrNotComplete = errors.New("recording: file is not a complete authenticated recording")

// Authenticate checks a recording file end to end without changing it. The file
// is opened read-only and never truncated, resealed, copied, or written. It
// succeeds only when every segment authenticates in order, the file ends with an
// authentic final segment, and no byte follows that final. Otherwise it returns
// ErrCorrupt (the header, key, or first segment does not authenticate) or
// ErrNotComplete (the file is torn, damaged, or has trailing bytes).
func Authenticate(in RecoverInput) (RecoverResult, error) {
	if in.Ring == nil {
		return RecoverResult{}, ErrNoKeyring
	}
	path := filepath.Join(in.DataDir, filepath.FromSlash(in.RelPath))
	// #nosec G304 -- path is joined from in.DataDir and in.RelPath. RelPath must be the id-derived path; the backup and restore code checks it with RelPath before calling Authenticate.
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return RecoverResult{}, ErrMissing
	}
	if err != nil {
		return RecoverResult{}, fmt.Errorf("recording: open for authentication: %w", err)
	}
	defer func() { _ = f.Close() }()

	h, aead, aad, err := openSegments(f, in)
	if err != nil {
		return RecoverResult{}, err
	}
	st, err := f.Stat()
	if err != nil {
		return RecoverResult{}, fmt.Errorf("recording: stat: %w", err)
	}
	sc, err := scanSegments(f, st.Size(), aead, aad)
	if err != nil {
		return RecoverResult{}, err
	}
	res := RecoverResult{PlainBytes: sc.plain, Complete: sc.complete, SampleRate: h.SampleRate, Damaged: sc.damaged}
	if !sc.complete || sc.damaged || sc.keep != st.Size() {
		return res, ErrNotComplete
	}
	return res, nil
}
