//go:build e2e

package e2e

import (
	"net/http"
	"testing"
)

// createAIProfile stores the voice key as a secret and creates an AI profile
// with the given protocol and endpoint. It does not validate the profile.
func createAIProfile(t *testing.T, admin *Session, cfg Config, name, protocol, endpoint string) string {
	t.Helper()
	status, body := admin.Call(http.MethodPost, "/api/secrets", map[string]any{
		"name": "ai-" + name, "purpose": "ai_api_key", "value": cfg.VoiceKey,
	})
	expectStatus(t, "create ai secret", status, http.StatusCreated, body)
	secretID := objectID(t, body, "id")

	status, body = admin.Call(http.MethodPost, "/api/v1/ai-profiles", map[string]any{
		"name": "agent-" + name, "protocol": protocol, "endpoint_url": endpoint,
		"model": "model-x", "voice": "alloy", "instructions": "You are a careful assistant.",
		"api_secret_id": secretID,
	})
	expectStatus(t, "create ai profile "+name, status, http.StatusCreated, body)
	return objectID(t, body, "id")
}

// validateAIProfile runs the read-only validation and returns the resulting
// connectivity status and reason. It never asserts the status; the caller does.
func validateAIProfile(t *testing.T, admin *Session, id string) (status, reason string) {
	t.Helper()
	code, body := admin.Call(http.MethodPost, "/api/v1/ai-profiles/"+id+"/validate", nil)
	expectStatus(t, "validate ai profile", code, http.StatusOK, body)
	var m map[string]any
	mustJSON(t, body, &m)
	status, _ = m["connectivity_status"].(string)
	reason, _ = m["connectivity_reason"].(string)
	return status, reason
}
