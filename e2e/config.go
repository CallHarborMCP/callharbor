//go:build e2e

// Package e2e drives the Compose end-to-end suite. It runs inside the sut
// container on the internal network and talks to callharbor only through the
// Caddy proxy. Every file in this package carries the e2e build tag, so the
// default `go test ./...` never compiles it.
package e2e

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// Environment names the sut reads. compose.test.yaml sets them.
const (
	envBaseURL             = "E2E_BASE_URL"
	envCAFile              = "E2E_CA_FILE"
	envTelnyxControl       = "E2E_TELNYX_CONTROL_URL"
	envTelnyxKeyFile       = "E2E_TELNYX_CONTROL_KEY_FILE"
	envTelnyxRESTKeyFile   = "E2E_TELNYX_REST_KEY_FILE"
	envRealtimeURL         = "E2E_REALTIME_CONTROL_URL"
	envLiveURL             = "E2E_LIVE_CONTROL_URL"
	envVoiceKeyFile        = "E2E_VOICE_KEY_FILE"
	envVoiceControlKeyFile = "E2E_VOICE_CONTROL_KEY_FILE"
	envWebhookKeyFile      = "E2E_WEBHOOK_PRIVATE_KEY_FILE"
	envStateDir            = "E2E_STATE_DIR"
)

// Config is the sut's view of the stack.
type Config struct {
	BaseURL         string
	CAPool          *x509.CertPool
	TelnyxControl   string
	TelnyxKey       string // control API Bearer
	TelnyxRESTKey   string // Telnyx REST Bearer, as callharbor sends it
	RealtimeURL     string
	LiveURL         string
	VoiceKey        string // provider key: stored as the AI secret, sent on /v1
	VoiceControlKey string // /_sim/* control key, separate from VoiceKey
	WebhookKeyFile  string
	StateDir        string
}

// LoadConfig reads the stack configuration from the environment and the files
// it names. Missing values are errors, never defaults, so a misconfigured
// stack fails loudly.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		BaseURL:        getenv(envBaseURL),
		TelnyxControl:  getenv(envTelnyxControl),
		RealtimeURL:    getenv(envRealtimeURL),
		LiveURL:        getenv(envLiveURL),
		WebhookKeyFile: getenv(envWebhookKeyFile),
		StateDir:       getenv(envStateDir),
	}
	for name, v := range map[string]string{
		envBaseURL: cfg.BaseURL, envTelnyxControl: cfg.TelnyxControl, envRealtimeURL: cfg.RealtimeURL,
		envLiveURL: cfg.LiveURL, envWebhookKeyFile: cfg.WebhookKeyFile, envStateDir: cfg.StateDir,
	} {
		if v == "" {
			return Config{}, fmt.Errorf("e2e: %s is required", name)
		}
	}
	ca, err := os.ReadFile(getenv(envCAFile))
	if err != nil {
		return Config{}, fmt.Errorf("e2e: read CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return Config{}, errors.New("e2e: CA file has no certificate")
	}
	cfg.CAPool = pool
	if cfg.TelnyxKey, err = readKey(getenv(envTelnyxKeyFile)); err != nil {
		return Config{}, err
	}
	if cfg.TelnyxRESTKey, err = readKey(getenv(envTelnyxRESTKeyFile)); err != nil {
		return Config{}, err
	}
	if cfg.VoiceKey, err = readKey(getenv(envVoiceKeyFile)); err != nil {
		return Config{}, err
	}
	if cfg.VoiceControlKey, err = readKey(getenv(envVoiceControlKeyFile)); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func readKey(path string) (string, error) {
	// #nosec G304 -- path is a key file the e2e config names (from the init
	// output directory the operator set), never request or user input.
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("e2e: read key: %w", err)
	}
	v := strings.TrimSpace(string(raw))
	if v == "" {
		return "", errors.New("e2e: key file is empty")
	}
	return v, nil
}

// httpClient returns a client that trusts only the test CA and never follows
// redirects, so tests can inspect each 302. Keep-alives are off so an idle
// connection cannot hold up a graceful shutdown of callharbor during recovery.
func (c Config) httpClient() *http.Client {
	return &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig:   tlsConfig(c.CAPool),
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
