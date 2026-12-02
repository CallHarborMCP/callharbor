//go:build e2e

package e2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	var found bool
	pollUntil(t, "dial for "+callID, 10*time.Second, func() bool {
		st, err := tc.State(context.Background())
		if err != nil {
			return false
		}
		for _, d := range st.Dials {
			raw, _ := d.Body["client_state"].(string)
			b, err := base64.StdEncoding.DecodeString(raw)
			if err != nil || string(b) != callID {
				continue
			}
			controlID = d.CallControlID
			streamURL, _ = d.Body["stream_url"].(string)
			webhookURL, _ = d.Body["webhook_url"].(string)
			body = d.Body
			found = true
			return true
		}
		return false
	})
	if !found || controlID == "" || streamURL == "" {
		t.Fatalf("dial for %s has no control id or stream URL", callID)
	}
	return controlID, streamURL, webhookURL, body
}

// mediaStart is the JSON the sut sends first on a media stream. It is built
// with encoding/json so the shape matches the wire contract.
func mediaStart(controlID string) []byte { return streamStart(controlID) }

// jsonRaw formats v for a failure message.
func jsonRaw(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
