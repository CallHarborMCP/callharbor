package keyrotate

import (
	"context"
	"fmt"

	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// preflight proves the data directory can be rotated before anything is
// written. It changes nothing, so a failure leaves the directory exactly as it
// was. oldRing holds the current key and newRing the target key. On a resumed
// run some rows and files are already at the target; those must authenticate
// under the new key instead.
func preflight(ctx context.Context, st *storage.Store, dataDir string, cur, target int, oldRing, newRing *secrets.Keyring) error {
	nonTerminal, err := st.CountNonTerminalCalls(ctx)
	if err != nil {
		return err
	}
	if nonTerminal > 0 {
		return fmt.Errorf("keyrotate: %d call(s) are not finished; stop the server, let calls end, then retry", nonTerminal)
	}
	inProgress, err := st.CountRecordingsByStatus(ctx, storage.RecordingStatusRecording)
	if err != nil {
		return err
	}
	if inProgress > 0 {
		return fmt.Errorf("keyrotate: %d recording(s) are still in progress; start the server once so its startup sweep settles them, then stop it and retry", inProgress)
	}
	if err := preflightSecrets(ctx, st, cur, target, oldRing, newRing); err != nil {
		return err
	}
	return preflightRecordings(ctx, st, dataDir, cur, target, oldRing, newRing)
}

// preflightSecrets opens every secret row. A row at the current version opens
// under the old key; a row at the target opens under the new key. Any other
// version is refused.
func preflightSecrets(ctx context.Context, st *storage.Store, cur, target int, oldRing, newRing *secrets.Keyring) error {
	rows, err := st.ListAllSecretRows(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		var ring *secrets.Keyring
		switch r.KeyVersion {
		case cur:
			ring = oldRing
		case target:
			ring = newRing
		default:
			return fmt.Errorf("keyrotate: secret %s is at key version %d; expected %d or %d", r.ID, r.KeyVersion, cur, target)
		}
		box, err := secrets.NewBox(ring)
		if err != nil {
			return err
		}
		if _, err := box.Open(r.ID, r.OwnerUserID, r.Purpose, secrets.Sealed{
			Ciphertext: r.Ciphertext, Nonce: r.Nonce, KeyVersion: r.KeyVersion,
		}); err != nil {
			return fmt.Errorf("keyrotate: secret %s does not open under its key (wrong key or damaged row)", r.ID)
		}
	}
	return nil
}

// preflightRecordings authenticates every complete or partial file under the key
// its header names. A missing or unauthenticated file stops the rotation, so
// nothing is re-encrypted from an unproven source.
func preflightRecordings(ctx context.Context, st *storage.Store, dataDir string, cur, target int, oldRing, newRing *secrets.Keyring) error {
	rows, err := st.ListRecordingFileRows(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Status != storage.RecordingStatusComplete && r.Status != storage.RecordingStatusPartial {
			continue
		}
		if _, _, err := inspect(dataDir, r, cur, target, oldRing, newRing); err != nil {
			return fmt.Errorf("keyrotate: recording %s: %w", r.ID, err)
		}
	}
	return nil
}
