package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// checkKeyState refuses to start when the configured master key is not the one
// the database was rotated to. An installation that was never rotated has no
// stored check and accepts any configured key, as before. A missing key is not
// an error here: openSecrets and the recording and stream paths already fail
// closed without one.
func checkKeyState(ctx context.Context, store *storage.Store, getenv func(string) string) (storage.MasterKeyState, error) {
	state, err := store.GetMasterKeyState(ctx)
	if err != nil {
		return storage.MasterKeyState{}, err
	}
	if state.Check == "" {
		return state, nil
	}
	key, err := secrets.LoadMasterKey(getenv)
	if errors.Is(err, secrets.ErrNoMasterKey) {
		return state, nil
	}
	if err != nil {
		return storage.MasterKeyState{}, err
	}
	ok, err := secrets.KeyCheckMatches(state.Check, key)
	if err != nil {
		return storage.MasterKeyState{}, err
	}
	if !ok {
		return storage.MasterKeyState{}, fmt.Errorf("the configured master key does not match this database, which was rotated to key version %d; start the server with the new key", state.Version)
	}
	return state, nil
}

// refuseRotationMarker fails when a key rotation was interrupted or is in
// progress in dir. The server must not run over a partly re-encrypted data
// directory. The check uses Lstat, so a symlink counts as present.
func refuseRotationMarker(dir string) error {
	_, err := os.Lstat(filepath.Join(dir, datadir.RotationMarker))
	switch {
	case err == nil:
		return fmt.Errorf("a master key rotation is in progress in %s (%s exists); finish it with `callharbor rotate-key --new-key-file <path>` before starting the server", dir, datadir.RotationMarker)
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("data directory %s: check rotation marker: %w", dir, err)
	}
	return nil
}
