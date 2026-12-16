package keyrotate

import (
	"bytes"
	"context"
	"crypto/hmac"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Options is one rotation request. Keys are never logged or returned.
type Options struct {
	DataDir string
	OldKey  []byte
	NewKey  []byte
	Now     func() time.Time
}

// Summary reports what a rotation did. It holds counts only.
type Summary struct {
	FromVersion         int `json:"from_version"`
	ToVersion           int `json:"to_version"`
	SecretsRotated      int `json:"secrets_rotated"`
	RecordingsRewritten int `json:"recordings_rewritten"`
	RecordingsRowsOnly  int `json:"recordings_row_only"`
	FailedFilesLeft     int `json:"failed_recording_files_left"`
	DamagedCopies       int `json:"damaged_copies_left"`
}

// Rotate moves the data directory from the current master key to the new key.
// It is resumable: after an interruption, a second call with the same two keys
// finishes the work. A different new key on a resumed run is refused.
func Rotate(ctx context.Context, opts Options) (Summary, error) {
	if len(opts.OldKey) != secrets.KeySize || len(opts.NewKey) != secrets.KeySize {
		return Summary{}, secrets.ErrInvalidMasterKey
	}
	if bytes.Equal(opts.OldKey, opts.NewKey) {
		return Summary{}, errors.New("keyrotate: the new key is the same as the current key")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}

	lock, err := datadir.AcquireLock(opts.DataDir)
	if errors.Is(err, datadir.ErrLocked) {
		return Summary{}, errors.New("keyrotate: the server or another maintenance command is using the data directory; stop it first")
	}
	if err != nil {
		return Summary{}, err
	}
	defer func() { _ = lock.Close() }()

	if err := refuseUnsafeDataDir(opts.DataDir); err != nil {
		return Summary{}, err
	}
	oldCheck, err := secrets.KeyCheck(opts.OldKey)
	if err != nil {
		return Summary{}, err
	}
	newCheck, err := secrets.KeyCheck(opts.NewKey)
	if err != nil {
		return Summary{}, err
	}

	// storage.Open creates a missing database, so the existence check above must
	// come first. Migrate applies any pending schema migrations, so the rotation
	// reads the schema the server expects. Run rotate-key with the same image
	// that serves the data, so the migrations it applies match the server's.
	st, err := storage.Open(ctx, filepath.Join(opts.DataDir, datadir.DatabaseFile))
	if err != nil {
		return Summary{}, fmt.Errorf("keyrotate: open database: %w", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Migrate(ctx); err != nil {
		return Summary{}, fmt.Errorf("keyrotate: migrate database: %w", err)
	}

	state, err := st.GetMasterKeyState(ctx)
	if err != nil {
		return Summary{}, err
	}
	m, err := readMarker(opts.DataDir)
	if err != nil {
		return Summary{}, err
	}
	if m != nil {
		if !hmac.Equal([]byte(m.OldCheck), []byte(oldCheck)) || !hmac.Equal([]byte(m.NewCheck), []byte(newCheck)) {
			return Summary{}, errors.New("keyrotate: a rotation is in progress for different keys; resume with the same old and new keys")
		}
		// The final transaction committed but the marker was not removed. The
		// rotation is complete; only the marker is left to remove.
		if state.Version == m.TargetVersion {
			return finishCommitted(ctx, st, opts.DataDir, state, newCheck, opts.NewKey)
		}
		if state.Version+1 != m.TargetVersion {
			return Summary{}, fmt.Errorf("keyrotate: the database is at key version %d but the marker expects %d", state.Version, m.TargetVersion-1)
		}
	}
	if state.Check != "" {
		ok, err := secrets.KeyCheckMatches(state.Check, opts.OldKey)
		if err != nil {
			return Summary{}, err
		}
		if !ok {
			return Summary{}, fmt.Errorf("keyrotate: the old key does not match this database (key version %d)", state.Version)
		}
	}
	cur, target := state.Version, state.Version+1

	oldRing, err := secrets.NewKeyring(cur, map[int][]byte{cur: opts.OldKey})
	if err != nil {
		return Summary{}, err
	}
	newRing, err := secrets.NewKeyring(target, map[int][]byte{target: opts.NewKey})
	if err != nil {
		return Summary{}, err
	}
	if err := preflight(ctx, st, opts.DataDir, cur, target, oldRing, newRing); err != nil {
		return Summary{}, err
	}
	if m == nil {
		if err := writeMarker(opts.DataDir, marker{TargetVersion: target, OldCheck: oldCheck, NewCheck: newCheck}); err != nil {
			return Summary{}, err
		}
	}

	sum := Summary{FromVersion: cur, ToVersion: target}
	if err := rotateSecrets(ctx, st, cur, target, oldRing, newRing, now(), &sum); err != nil {
		return sum, err
	}
	if err := crashPoint(pointAfterSecretsTx); err != nil {
		return sum, err
	}
	if err := rotateRecordings(ctx, st, opts.DataDir, cur, target, oldRing, newRing, &sum); err != nil {
		return sum, err
	}
	if err := finish(ctx, st, cur, target, newCheck, now()); err != nil {
		return sum, err
	}
	if err := crashPoint(pointAfterFinalTx); err != nil {
		return sum, err
	}
	if err := removeMarker(opts.DataDir); err != nil {
		return sum, err
	}
	if err := countLeftBehind(ctx, st, opts.DataDir, &sum); err != nil {
		return sum, err
	}
	return sum, nil
}

// rotateSecrets re-seals every secret below target in one transaction. Each
// secret opens under the key its row names and is sealed again under target
// with a fresh nonce. The AAD binds id, owner and purpose, which do not change.
func rotateSecrets(ctx context.Context, st *storage.Store, cur, target int, oldRing, newRing *secrets.Keyring, at time.Time, sum *Summary) error {
	rows, err := st.ListAllSecretRows(ctx)
	if err != nil {
		return err
	}
	oldBox, err := secrets.NewBox(oldRing)
	if err != nil {
		return err
	}
	newBox, err := secrets.NewBox(newRing)
	if err != nil {
		return err
	}
	rotatedAt := at.UTC().Format(storage.TimeLayout)
	var rotated int
	err = st.RunInTx(ctx, func(tx *sql.Tx) error {
		for _, r := range rows {
			if r.KeyVersion == target {
				continue
			}
			if r.KeyVersion != cur {
				return fmt.Errorf("keyrotate: secret %s is at key version %d; expected %d", r.ID, r.KeyVersion, cur)
			}
			pt, err := oldBox.Open(r.ID, r.OwnerUserID, r.Purpose, secrets.Sealed{
				Ciphertext: r.Ciphertext, Nonce: r.Nonce, KeyVersion: r.KeyVersion,
			})
			if err != nil {
				return fmt.Errorf("keyrotate: secret %s does not open under the old key", r.ID)
			}
			sealed, err := newBox.Seal(r.ID, r.OwnerUserID, r.Purpose, pt)
			clear(pt)
			if err != nil {
				return fmt.Errorf("keyrotate: seal secret %s: %w", r.ID, err)
			}
			if err := storage.ResealSecretTx(ctx, tx, r.ID, sealed.Ciphertext, sealed.Nonce, target, rotatedAt); err != nil {
				return err
			}
			rotated++
		}
		return nil
	})
	if err != nil {
		return err
	}
	sum.SecretsRotated = rotated
	return nil
}

// rotateRecordings brings each complete or partial file to target, then sets
// its row's key version. The file header is the source of truth, so a row that
// lags a rewritten file is brought up to date without a second rewrite.
func rotateRecordings(ctx context.Context, st *storage.Store, dataDir string, cur, target int, oldRing, newRing *secrets.Keyring, sum *Summary) error {
	rows, err := st.ListRecordingFileRows(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Status != storage.RecordingStatusComplete && r.Status != storage.RecordingStatusPartial {
			continue
		}
		rewritten, err := rewriteRecording(dataDir, r, cur, target, oldRing, newRing)
		if err != nil {
			return err
		}
		if err := st.RunInTx(ctx, func(tx *sql.Tx) error {
			return storage.SetRecordingKeyVersionTx(ctx, tx, r.ID, target)
		}); err != nil {
			return err
		}
		if rewritten {
			sum.RecordingsRewritten++
		} else {
			sum.RecordingsRowsOnly++
		}
	}
	return nil
}

// finish asserts that no secret or complete/partial recording is below target,
// and persists the new key state, in one transaction. A database that records
// target therefore has no rows behind it.
func finish(ctx context.Context, st *storage.Store, cur, target int, newCheck string, at time.Time) error {
	return st.RunInTx(ctx, func(tx *sql.Tx) error {
		secretRows, recRows, err := storage.CountRowsBelowVersion(ctx, tx, target)
		if err != nil {
			return err
		}
		if secretRows != 0 || recRows != 0 {
			return fmt.Errorf("keyrotate: %d secret(s) and %d recording(s) remain below key version %d (was %d)", secretRows, recRows, target, cur)
		}
		return storage.SetMasterKeyState(ctx, tx, storage.MasterKeyState{Version: target, Check: newCheck}, at)
	})
}

// countLeftBehind counts the files deliberately left under their old key: the
// files of failed recording rows, and .damaged copies on disk. Neither is
// rotated, and neither is served or verified by restore. A deleted row has no
// file, so it is not counted.
func countLeftBehind(ctx context.Context, st *storage.Store, dataDir string, sum *Summary) error {
	rows, err := st.ListRecordingFileRows(ctx)
	if err != nil {
		return err
	}
	failedFiles := 0
	for _, r := range rows {
		if r.Status != storage.RecordingStatusFailed {
			continue
		}
		// #nosec G304 -- StoragePath is a row value; the stat only reads metadata.
		_, err := os.Lstat(filepath.Join(dataDir, filepath.FromSlash(r.StoragePath)))
		switch {
		case err == nil:
			failedFiles++
		case errors.Is(err, fs.ErrNotExist):
		default:
			return fmt.Errorf("keyrotate: stat failed recording %s: %w", r.ID, err)
		}
	}
	sum.FailedFilesLeft = failedFiles
	damaged := 0
	root := filepath.Join(dataDir, "recordings")
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".chrec.damaged") {
			damaged++
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("keyrotate: count damaged copies: %w", err)
	}
	sum.DamagedCopies = damaged
	return nil
}

// finishCommitted completes a rotation whose final transaction already committed
// but whose marker removal did not happen. The committed check must name the new
// key, and no row may be below the target.
func finishCommitted(ctx context.Context, st *storage.Store, dataDir string, state storage.MasterKeyState, newCheck string, newKey []byte) (Summary, error) {
	ok, err := secrets.KeyCheckMatches(state.Check, newKey)
	if err != nil {
		return Summary{}, err
	}
	if !ok || !hmac.Equal([]byte(state.Check), []byte(newCheck)) {
		return Summary{}, errors.New("keyrotate: the committed key state does not match the new key")
	}
	sum := Summary{FromVersion: state.Version - 1, ToVersion: state.Version}
	if err := removeMarker(dataDir); err != nil {
		return sum, err
	}
	if err := countLeftBehind(ctx, st, dataDir, &sum); err != nil {
		return sum, err
	}
	return sum, nil
}

// refuseUnsafeDataDir refuses a data directory that a rotation must not touch.
// A missing database would be created empty and stamped at key version 2, so
// the check comes before the database is opened. A pending restore means the
// directory is mid-restore, as serve refuses to start in that state.
func refuseUnsafeDataDir(dataDir string) error {
	if _, err := os.Lstat(filepath.Join(dataDir, datadir.DatabaseFile)); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("keyrotate: no database at %s; nothing to rotate", filepath.Join(dataDir, datadir.DatabaseFile))
	} else if err != nil {
		return fmt.Errorf("keyrotate: stat database: %w", err)
	}
	if _, err := os.Lstat(filepath.Join(dataDir, datadir.RestoreMarker)); err == nil {
		return fmt.Errorf("keyrotate: an interrupted restore is present in %s; finish it with callharbor restore before rotating", dataDir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("keyrotate: check restore marker: %w", err)
	}
	return nil
}
