//go:build e2e

package e2e

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
)

// Signer holds the Ed25519 webhook key. Only the sut holds it; callharbor
// verifies with the public half stored on the telephony profile.
type Signer struct {
	key ed25519.PrivateKey
}

// LoadSigner reads the base64 Ed25519 seed written by e2esim init.
func LoadSigner(path string) (*Signer, error) {
	raw, err := readKey(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("e2e: webhook seed is not a base64 Ed25519 seed")
	}
	return &Signer{key: ed25519.NewKeyFromSeed(seed)}, nil
}

// Webhook posts one signed Telnyx event for callID. clientState is echoed on
// every event the way Telnyx echoes the dial's client_state.
func (s *Signer) Webhook(ctx context.Context, hc *http.Client, base, callID, eventType, eventID, controlID string) error {
	return s.WebhookWith(ctx, hc, base, callID, eventType, eventID, controlID, nil)
}

// WebhookWith is Webhook with extra payload fields, such as hangup_cause.
func (s *Signer) WebhookWith(ctx context.Context, hc *http.Client, base, callID, eventType, eventID, controlID string, extra map[string]any) error {
	payload := map[string]any{
		"call_control_id": controlID,
		"client_state":    base64.StdEncoding.EncodeToString([]byte(callID)),
	}
	for k, v := range extra {
		payload[k] = v
	}
	body, err := json.Marshal(map[string]any{"data": map[string]any{
		"record_type": "event", "id": eventID, "event_type": eventType,
		"occurred_at": time.Now().UTC().Format(time.RFC3339),
		"payload":     payload,
	}})
	if err != nil {
		return err
	}
	h := telnyx.Sign(s.key, time.Now(), body)
	h.Set("Content-Type", "application/json")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/telnyx/calls/"+callID+"/webhook", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header = h
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("webhook %s = %d", eventType, resp.StatusCode)
	}
	return nil
}

// MediaStream opens a signed media stream to streamURL. The signature covers
// the exact URL string the dial carried.
func (s *Signer) MediaStream(ctx context.Context, cfg Config, streamURL string) (*telnyxfake.Stream, error) {
	return telnyxfake.DialMedia(ctx, streamURL, s.key, time.Now(),
		telnyxfake.WithHTTPClient(cfg.httpClient()))
}

// streamStart is the start frame Telnyx sends before any media.
func streamStart(controlID string) []byte {
	b, _ := json.Marshal(map[string]any{
		"event": "start", "sequence_number": "1", "stream_id": "s1",
		"start": map[string]any{
			"call_control_id": controlID,
			"media_format":    map[string]any{"encoding": "PCMU", "sample_rate": 8000, "channels": 1},
		},
	})
	return b
}

// streamMedia is one inbound caller media frame carrying base64 PCMU. Each 20 ms
// frame is 160 samples on the 8 kHz RTP clock, so its timestamp advances by 160.
func streamMedia(seq int, payload string) []byte {
	b, _ := json.Marshal(map[string]any{
		"event": "media", "sequence_number": fmt.Sprint(seq), "stream_id": "s1",
		"media": map[string]any{"track": "inbound", "chunk": fmt.Sprint(seq), "timestamp": fmt.Sprint(seq * 160), "payload": payload},
	})
	return b
}
