package backup

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

// keyCheckInfo domain-separates the backup key check from every other use of
// the master key. The check is a one-way fingerprint: it lets restore refuse a
// wrong key before any data is written, and it reveals nothing about the key.
const keyCheckInfo = "callharbor backup key check v1"

// keyCheck returns the hex HKDF-SHA256 fingerprint of the master key used in
// the backup manifest. It has no salt, so the same key always yields the same
// check value.
func keyCheck(master []byte) (string, error) {
	if len(master) != secrets.KeySize {
		return "", fmt.Errorf("backup: master key must be %d bytes", secrets.KeySize)
	}
	out, err := hkdf.Key(sha256.New, master, nil, keyCheckInfo, 32)
	if err != nil {
		return "", fmt.Errorf("backup: derive key check: %w", err)
	}
	return hex.EncodeToString(out), nil
}

// keyCheckMatches compares a manifest key check with the one computed from the
// restoring key, in constant time.
func keyCheckMatches(want string, master []byte) (bool, error) {
	got, err := keyCheck(master)
	if err != nil {
		return false, err
	}
	return hmac.Equal([]byte(got), []byte(want)), nil
}
