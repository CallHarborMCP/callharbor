package secrets

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// keyCheckInfo domain-separates the key check from every other use of the
// master key. The check is a one-way fingerprint: it lets backup and restore
// refuse a wrong key before any data is written, and it reveals nothing about
// the key. It is part of the backup manifest format, so it must not change.
const keyCheckInfo = "callharbor backup key check v1"

// KeyCheck returns the hex HKDF-SHA256 fingerprint of a master key. It has no
// salt, so the same key always yields the same value. Backup manifests and the
// persisted master key check both use it.
func KeyCheck(master []byte) (string, error) {
	if len(master) != KeySize {
		return "", fmt.Errorf("secrets: master key must be %d bytes", KeySize)
	}
	out, err := hkdf.Key(sha256.New, master, nil, keyCheckInfo, 32)
	if err != nil {
		return "", fmt.Errorf("secrets: derive key check: %w", err)
	}
	return hex.EncodeToString(out), nil
}

// KeyCheckMatches compares a stored key check with the one computed from
// master, in constant time.
func KeyCheckMatches(want string, master []byte) (bool, error) {
	got, err := KeyCheck(master)
	if err != nil {
		return false, err
	}
	return hmac.Equal([]byte(got), []byte(want)), nil
}
