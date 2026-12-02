//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestMain runs once per sut process, before any test. It waits, bounded by
// callTimeout, until the stack is ready: CallHarbor answers /readyz through the
// proxy, and each simulator's control endpoint answers with the sut's key. A
// test never starts against a stack that is still coming up. If the stack never
// becomes ready the process exits non-zero, so every phase fails loudly.
func TestMain(m *testing.M) {
	if os.Getenv("E2E_PHASE") != "" {
		if err := waitStack(); err != nil {
			fmt.Fprintln(os.Stderr, "e2e: stack not ready:", err)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

// waitStack polls every dependency until it is ready or callTimeout passes. It
// is a bounded poll, not a sleep, and it returns the last error it saw.
func waitStack() error {
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	hc := cfg.httpClient()
	deadline := time.Now().Add(callTimeout)
	checks := []struct {
		name  string
		check func(ctx context.Context) error
	}{
		{"callharbor /readyz", func(ctx context.Context) error {
			return getStatus(ctx, hc, cfg.BaseURL+"/readyz", http.StatusOK)
		}},
		{"telnyx control", func(ctx context.Context) error {
			_, err := NewTelnyxControl(cfg).State(ctx)
			return err
		}},
		{"realtime voice control", func(ctx context.Context) error {
			_, err := NewVoiceControl(hc, cfg.RealtimeURL, cfg.VoiceControlKey).Connections(ctx)
			return err
		}},
		{"live voice control", func(ctx context.Context) error {
			_, err := NewVoiceControl(hc, cfg.LiveURL, cfg.VoiceControlKey).Connections(ctx)
			return err
		}},
	}
	for _, c := range checks {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err = c.check(ctx)
			cancel()
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("%s: %w", c.name, err)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	return nil
}

// getStatus performs a GET and requires the given status code.
func getStatus(ctx context.Context, hc *http.Client, url string, want int) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != want {
		return fmt.Errorf("GET %s = %d, want %d", url, resp.StatusCode, want)
	}
	return nil
}
