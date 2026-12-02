package e2esim

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

// File names written by init into the output directory. The suite and the
// services read these exact names, so they are part of the contract.
const (
	FileCACert         = "ca.pem"
	FileLeafCert       = "leaf.pem"
	FileLeafKey        = "leaf.key"
	FileMasterKey      = "master.key"
	FileTelnyxREST     = "telnyx-rest.key"
	FileTelnyxControl  = "telnyx-control.key"
	FileVoiceKey       = "voice-sim.key"
	FileVoiceControl   = "voice-control.key"
	FileWebhookPublic  = "telnyx-webhook.pub"
	FileWebhookPrivate = "telnyx-webhook.key"
	// Every reader of the bundle (init, the simulators, the sut, callharbor,
	// the proxy) runs as uid 65532, the distroless nonroot uid. Secrets are
	// owned by that uid and kept 0600; only public certificate material is
	// world-readable.
	publicFileMode  = 0o644
	privateFileMode = 0o600
	dirMode         = 0o700
	masterKeyBytes  = secrets.KeySize
	simKeyBytes     = 32
)

// ErrOutDirNotEmpty refuses init over an existing bundle, so a re-run cannot
// silently mix old and new keys.
var ErrOutDirNotEmpty = errors.New("e2esim: output directory is not empty; init writes a fresh bundle only")

// Bundle is the set of per-run secrets init produces.
type Bundle struct {
	Certs      Certs
	MasterKey  []byte
	RESTKey    string
	ControlKey string
	VoiceKey   string
	// VoiceControl guards the voice simulators' /_sim/* routes. It is a
	// separate key so the provider key callharbor stores cannot drive them.
	VoiceControl string
	WebhookPub   ed25519.PublicKey
	WebhookKey   ed25519.PrivateKey
}

// NewBundle generates every per-run secret from crypto/rand. Keys are random
// and printable so they can be passed as Bearer tokens.
func NewBundle(now time.Time, random io.Reader) (Bundle, error) {
	certs, err := NewCerts(now)
	if err != nil {
		return Bundle{}, err
	}
	master := make([]byte, masterKeyBytes)
	if _, err := io.ReadFull(random, master); err != nil {
		return Bundle{}, fmt.Errorf("e2esim: master key: %w", err)
	}
	rest, err := randomToken(random)
	if err != nil {
		return Bundle{}, err
	}
	control, err := randomToken(random)
	if err != nil {
		return Bundle{}, err
	}
	voice, err := randomToken(random)
	if err != nil {
		return Bundle{}, err
	}
	voiceControl, err := randomToken(random)
	if err != nil {
		return Bundle{}, err
	}
	pub, priv, err := ed25519.GenerateKey(random)
	if err != nil {
		return Bundle{}, fmt.Errorf("e2esim: webhook key: %w", err)
	}
	return Bundle{Certs: certs, MasterKey: master, RESTKey: rest, ControlKey: control, VoiceKey: voice, VoiceControl: voiceControl, WebhookPub: pub, WebhookKey: priv}, nil
}

func randomToken(random io.Reader) (string, error) {
	raw := make([]byte, simKeyBytes)
	if _, err := io.ReadFull(random, raw); err != nil {
		return "", fmt.Errorf("e2esim: token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// WriteBundle writes the bundle into dir. dir must exist empty or be creatable.
// Only the CA certificate, leaf certificate and webhook public key are 0644;
// every secret (master key, sim keys, webhook seed, leaf key) is 0600. All
// readers run as uid 65532, so the files are owned by that uid in the volume.
func WriteBundle(dir string, b Bundle, now time.Time) error {
	if err := ensureEmptyDir(dir); err != nil {
		return err
	}
	if err := VerifyLeaf(b.Certs.CAPEM, b.Certs.LeafCertPEM, now); err != nil {
		return err
	}
	files := []struct {
		name string
		data []byte
		mode os.FileMode
	}{
		{FileCACert, b.Certs.CAPEM, publicFileMode},
		{FileLeafCert, b.Certs.LeafCertPEM, publicFileMode},
		{FileLeafKey, b.Certs.LeafKeyPEM, privateFileMode},
		{FileMasterKey, []byte(base64.StdEncoding.EncodeToString(b.MasterKey) + "\n"), privateFileMode},
		{FileTelnyxREST, []byte(b.RESTKey + "\n"), privateFileMode},
		{FileTelnyxControl, []byte(b.ControlKey + "\n"), privateFileMode},
		{FileVoiceKey, []byte(b.VoiceKey + "\n"), privateFileMode},
		{FileVoiceControl, []byte(b.VoiceControl + "\n"), privateFileMode},
		{FileWebhookPublic, []byte(base64.StdEncoding.EncodeToString(b.WebhookPub) + "\n"), publicFileMode},
		{FileWebhookPrivate, []byte(base64.StdEncoding.EncodeToString(b.WebhookKey.Seed()) + "\n"), privateFileMode},
	}
	for _, f := range files {
		if err := writeFile(filepath.Join(dir, f.name), f.data, f.mode); err != nil {
			return err
		}
	}
	return nil
}

// ensureEmptyDir creates dir if missing and refuses a non-empty one.
func ensureEmptyDir(dir string) error {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("e2esim: create output dir: %w", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("e2esim: read output dir: %w", err)
	}
	if len(entries) != 0 {
		return ErrOutDirNotEmpty
	}
	return nil
}

// writeFile creates path exclusively and sets the mode explicitly, because
// the process umask could otherwise narrow a mode the container must read.
func writeFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) // #nosec G304 -- path is inside the output directory the operator names on the command line
	if err != nil {
		return fmt.Errorf("e2esim: create %s: %w", filepath.Base(path), err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("e2esim: write %s: %w", filepath.Base(path), err)
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return fmt.Errorf("e2esim: chmod %s: %w", filepath.Base(path), err)
	}
	return f.Close()
}

// RunInit is the init role. It reads no environment and takes no secret on
// the command line; the only input is the output directory.
func RunInit(args []string, stdout, stderr io.Writer, now time.Time, random io.Reader) int {
	if len(args) != 1 {
		_, _ = fmt.Fprintln(stderr, "usage: e2esim init <output-dir>")
		return 2
	}
	b, err := NewBundle(now, random)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "e2esim init:", err)
		return 1
	}
	if err := WriteBundle(args[0], b, now); err != nil {
		_, _ = fmt.Fprintln(stderr, "e2esim init:", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "e2esim init: wrote bundle to", args[0])
	return 0
}
