// Package keyrotate re-encrypts every master-key-protected item in a data
// directory from key version N to N+1. It runs offline, under the data
// directory lock, and is resumable: a marker file records the old and new key
// fingerprints, and a second run with the same two keys finishes what the first
// started.
package keyrotate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
)

// markerTempSuffix names the temporary file a marker is written to before it is
// renamed into place. A stale one from a crash is removed before the next write.
const markerTempSuffix = ".tmp"

// marker is the JSON content of the rotation marker. It holds fingerprints
// only, never key material.
type marker struct {
	TargetVersion int    `json:"target_version"`
	OldCheck      string `json:"old_check"`
	NewCheck      string `json:"new_check"`
}

// readMarker returns the marker in dir, or nil when none exists. A present but
// unreadable or malformed marker is an error: it is never ignored.
func readMarker(dir string) (*marker, error) {
	raw, err := os.ReadFile(filepath.Join(dir, datadir.RotationMarker)) // #nosec G304 -- fixed name inside the data directory
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("keyrotate: read rotation marker: %w", err)
	}
	var m marker
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("keyrotate: rotation marker is malformed: %w", err)
	}
	if m.TargetVersion < 2 || m.OldCheck == "" || m.NewCheck == "" {
		return nil, errors.New("keyrotate: rotation marker is incomplete")
	}
	return &m, nil
}

// writeMarker makes the marker durable without a window where a partial file is
// visible under its final name. The content is written to a temporary file,
// fsynced, renamed into place, and the directory entry is fsynced. A crash
// leaves either no marker or a complete one; a stale temporary file from an
// earlier crash is removed first.
func writeMarker(dir string, m marker) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("keyrotate: encode rotation marker: %w", err)
	}
	final := filepath.Join(dir, datadir.RotationMarker)
	tmp := final + markerTempSuffix
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("keyrotate: remove stale rotation marker temporary file: %w", err)
	}
	// #nosec G304 -- fixed name inside the data directory
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("keyrotate: create rotation marker: %w", err)
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("keyrotate: write rotation marker: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("keyrotate: sync rotation marker: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("keyrotate: close rotation marker: %w", err)
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("keyrotate: publish rotation marker: %w", err)
	}
	return datadir.SyncDir(dir)
}

// removeMarker deletes the marker and makes the removal durable.
func removeMarker(dir string) error {
	if err := os.Remove(filepath.Join(dir, datadir.RotationMarker)); err != nil {
		return fmt.Errorf("keyrotate: remove rotation marker: %w", err)
	}
	return datadir.SyncDir(dir)
}
