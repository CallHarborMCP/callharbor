//go:build e2e

package e2e

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"
	"time"
)

// pollUntil retries check until it returns true or the deadline passes. It
// never sleeps for a fixed time of day; each wait is a bounded poll.
func pollUntil(t *testing.T, what string, timeout time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if check() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// dialFor returns the recorded dial whose client_state decodes to callID.
// Telnyx echoes the dial's client_state, so this is how the sut finds the
// control id and the stream URL for a call without reading the app's database.
func dialFor(t *testing.T, tc *TelnyxControl, callID string) (controlID, streamURL, webhookURL string, body map[string]any) {
	t.Helper()
	d, err := waitDial(context.Background(), tc, callID, 10*time.Second)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return d.controlID, d.streamURL, d.webhookURL, d.body
}

// dialInfo is one recorded Telnyx dial for a call.
type dialInfo struct {
	controlID, streamURL, webhookURL string
	body                             map[string]any
}

// waitDial polls the Telnyx sim until the dial whose client_state decodes to
// callID has a control id and a stream URL. It never fails a test itself, so
// goroutines can use it; the bound is timeout.
func waitDial(ctx context.Context, tc *TelnyxControl, callID string, timeout time.Duration) (dialInfo, error) {
	deadline := time.Now().Add(timeout)
	for {
		if st, err := tc.State(ctx); err == nil {
			for _, d := range st.Dials {
				raw, _ := d.Body["client_state"].(string)
				b, derr := base64.StdEncoding.DecodeString(raw)
				if derr != nil || string(b) != callID {
					continue
				}
				streamURL, _ := d.Body["stream_url"].(string)
				webhookURL, _ := d.Body["webhook_url"].(string)
				if d.CallControlID != "" && streamURL != "" {
					return dialInfo{d.CallControlID, streamURL, webhookURL, d.Body}, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return dialInfo{}, fmt.Errorf("no dial with control id and stream URL for call %s within %s", callID, timeout)
		}
		select {
		case <-ctx.Done():
			return dialInfo{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
