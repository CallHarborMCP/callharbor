//go:build e2e

package e2e

import (
	"net/http"
	"testing"
)

// setupTelephony creates the telephony profile with the REST key and the
// webhook public key, then validates it. Validation must report verified.
func setupTelephony(t *testing.T, admin *Session, webhookPub string) string {
	t.Helper()
	cfg := admin.config()
	status, body := admin.Call(http.MethodPost, "/api/v1/telephony-profiles", map[string]any{
		"name": "main", "caller_number": callerNumber, "connection_id": connectionID,
		"api_key": cfg.TelnyxRESTKey, "webhook_public_key": webhookPub,
	})
	expectStatus(t, "create telephony", status, http.StatusCreated, body)
	id := objectID(t, body, "id")

	status, body = admin.Call(http.MethodPost, "/api/v1/telephony-profiles/"+id+"/validate", nil)
	expectStatus(t, "validate telephony", status, http.StatusOK, body)
	if got := objectField(t, body, "connectivity_status"); got != "verified" {
		t.Fatalf("telephony validation = %q, want verified: %s", got, truncate(body))
	}
	return id
}

// setupAIProfile stores the voice key as the AI secret, creates an AI profile
// of the given protocol against the matching simulator, and validates it.
func setupAIProfile(t *testing.T, admin *Session, cfg Config, protocol, endpoint string) string {
	t.Helper()
	id := createAIProfile(t, admin, cfg, protocol, protocol, endpoint)
	status, body := admin.Call(http.MethodPost, "/api/v1/ai-profiles/"+id+"/validate", nil)
	expectStatus(t, "validate ai profile "+protocol, status, http.StatusOK, body)
	if got := objectField(t, body, "connectivity_status"); got != "verified" {
		t.Fatalf("ai validation %s = %q, want verified: %s", protocol, got, truncate(body))
	}
	return id
}

// setDefaultAIProfile makes the profile the owner's default. make_call uses the
// default profile, and the first profile a user creates is the default
// automatically, so each mode's profile must be set explicitly before its call.
func setDefaultAIProfile(t *testing.T, user *Session, id string) {
	t.Helper()
	status, body := user.Call(http.MethodPut, "/api/v1/ai-profiles/"+id+"/default", nil)
	expectStatus(t, "set default ai profile", status, http.StatusOK, body)
}

// objectField reads a string field from a JSON object body.
func objectField(t *testing.T, body, field string) string {
	t.Helper()
	var m map[string]any
	mustJSON(t, body, &m)
	s, _ := m[field].(string)
	return s
}

// setEndpointPolicy sets the operator's private AI endpoint access through the
// admin API. The value is administrators or all_users.
func setEndpointPolicy(t *testing.T, admin *Session, access string) {
	t.Helper()
	status, body := admin.Call(http.MethodPut, "/api/v1/admin/ai-endpoint-policy",
		map[string]any{"access": access})
	expectStatus(t, "set ai endpoint policy", status, http.StatusOK, body)
}

// optInRecording sets the user's recording preference with acknowledgement.
func optInRecording(t *testing.T, s *Session) {
	t.Helper()
	status, body := s.Call(http.MethodPut, "/api/preferences/recording",
		map[string]any{"enabled": true, "acknowledged": true})
	expectStatus(t, "recording opt-in", status, http.StatusOK, body)
}

// simLabel maps an API protocol name onto the voice simulator's connection label.
func simLabel(protocol string) string {
	if protocol == "live_ws" {
		return "live"
	}
	return "realtime"
}

// voiceBase is the control base URL of the simulator that serves a protocol.
func voiceBase(cfg Config, protocol string) string {
	if protocol == "live_ws" {
		return cfg.LiveURL
	}
	return cfg.RealtimeURL
}

// simEndpoint is the AI profile endpoint for a protocol: the WebSocket URL the
// app dials on the internal network, which the probe validated for each mode.
func simEndpoint(protocol string) string {
	if protocol == "live_ws" {
		return "wss://live-sim/v1/live/sessions"
	}
	return "wss://realtime-sim/v1/realtime"
}

// readPublicFile reads a public file from the secrets volume. Only the
// certificate and the webhook public key are public; they are not secrets.
func readPublicFile(t *testing.T, name string) string {
	t.Helper()
	v, err := readKey("/run/secrets/" + name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return v
}
