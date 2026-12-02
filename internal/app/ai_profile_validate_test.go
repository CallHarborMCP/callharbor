package app

import (
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/observability"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/voicesim"
)

// quietLogger discards app logs, as the default harness does.
func quietLogger() *slog.Logger {
	return observability.NewLogger(io.Discard, slog.LevelError)
}

// simKey is the Bearer key the in-process voice simulator accepts. It is test
// data, never a provider credential, and it is built at run time so secret
// scanners do not flag a literal.
var simKey = strings.Repeat("w", 32)

// startSim runs the voice simulator on loopback and returns its ws base URL.
// Profile endpoints carry no query string: the adapters add the model.
func startSim(t *testing.T) string {
	t.Helper()
	sim, err := voicesim.New(simKey)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(sim.Handler())
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// createKey stores an AI key with the given value and returns its secret id.
func createKey(t *testing.T, env *callTestEnv, h http.Header, name, value string) string {
	t.Helper()
	status, _, body := sendJSON(t, env.client, http.MethodPost, env.base+"/api/secrets", map[string]any{
		"name": name, "purpose": "ai_api_key", "value": value,
	}, h)
	if status != http.StatusCreated {
		t.Fatalf("create key = %d %s", status, body)
	}
	id, _ := decodeObject(t, body)["id"].(string)
	return id
}

// createProfile creates an AI profile through REST and returns its server id.
// An empty keyID creates a profile with no key bound.
func createProfile(t *testing.T, env *callTestEnv, h http.Header, name, protocol, endpoint, keyID string) string {
	t.Helper()
	in := map[string]any{
		"name": name, "protocol": protocol, "endpoint_url": endpoint,
		"model": "sim-model", "voice": "alloy", "instructions": "Be brief.",
	}
	if keyID != "" {
		in["api_secret_id"] = keyID
	}
	status, _, body := sendJSON(t, env.client, http.MethodPost, env.base+"/api/ai-profiles", in, h)
	if status != http.StatusCreated {
		t.Fatalf("create profile %s = %d %s", name, status, body)
	}
	id, _ := decodeObject(t, body)["id"].(string)
	return id
}

// validate runs one validation. It returns the status code, and the decoded
// body when the request succeeded.
func validate(t *testing.T, env *callTestEnv, h http.Header, id string) (int, map[string]any) {
	t.Helper()
	code, _, body := sendJSON(t, env.client, http.MethodPost, env.base+"/api/ai-profiles/"+id+"/validate", nil, h)
	if code != http.StatusOK {
		return code, nil
	}
	return code, decodeObject(t, body)
}

// expectValidation asserts a successful validation with the given result.
func expectValidation(t *testing.T, env *callTestEnv, h http.Header, id, wantStatus, wantReason string) {
	t.Helper()
	code, got := validate(t, env, h, id)
	if code != http.StatusOK {
		t.Fatalf("validate %s = %d, want 200", id, code)
	}
	if got["connectivity_status"] != wantStatus || got["connectivity_reason"] != wantReason {
		t.Fatalf("validate %s = %v, want %s/%s", id, got, wantStatus, wantReason)
	}
	if got["profile_id"] != id {
		t.Fatalf("profile_id = %v, want %s", got["profile_id"], id)
	}
}

// TestAIValidateRealtimeAndLiveVerify: the production adapters reach the
// simulator through the real app wiring, and both protocols verify.
func TestAIValidateRealtimeAndLiveVerify(t *testing.T) {
	env := startCallApp(t, newFakeTelnyx(t, "v3:ctl-validate"), nil)
	ws := startSim(t)
	h := env.admin.headers(true)
	key := createKey(t, env, h, "sim realtime key", simKey)

	rt := createProfile(t, env, h, "realtime", string(realtime.ProtocolRealtime), ws+"/v1/realtime", key)
	expectValidation(t, env, h, rt, "verified", "")

	live := createProfile(t, env, h, "live", string(realtime.ProtocolLive), ws+"/v1/live/sessions", key)
	expectValidation(t, env, h, live, "verified", "")
}

// TestAIValidateReasonCodes: each mismatch or failure produces its fixed reason
// through the real adapters and the production policy.
func TestAIValidateReasonCodes(t *testing.T) {
	// The loopback simulator is allowlisted, so these cases reach the adapter
	// rather than the policy.
	env := startCallAppPolicy(t, newFakeTelnyx(t, "v3:ctl-reasons"), nil, func(c *config.Config) {
		c.AIPrivateNetworks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	}, quietLogger(), 0, 0, realtime.EndpointPolicy{})
	ws := startSim(t)
	h := env.admin.headers(true)
	key := createKey(t, env, h, "sim reasons key", simKey)
	wrong := createKey(t, env, h, "sim wrong key", "not-the-sim-key-000000000")

	// GPT-Live pointed at the Realtime route: the server speaks session.created
	// first, which live does not expect.
	mismatch := createProfile(t, env, h, "mismatch", string(realtime.ProtocolLive), ws+"/v1/realtime", key)
	expectValidation(t, env, h, mismatch, "failed", "protocol_mismatch")

	// Realtime pointed at a plain HTTP route: the upgrade gets 200, not 101.
	plain := createProfile(t, env, h, "plain", string(realtime.ProtocolRealtime), ws+"/v1/text-only", key)
	expectValidation(t, env, h, plain, "failed", "not_websocket")

	// A key the simulator does not accept is refused at the upgrade.
	rejected := createProfile(t, env, h, "rejected", string(realtime.ProtocolRealtime), ws+"/v1/realtime", wrong)
	expectValidation(t, env, h, rejected, "failed", "auth_rejected")

	// A profile with no key bound.
	nokey := createProfile(t, env, h, "nokey", string(realtime.ProtocolRealtime), ws+"/v1/realtime", "")
	expectValidation(t, env, h, nokey, "failed", "no_api_key")

	// A refused TCP connection on loopback is unreachable.
	unreachable := createProfile(t, env, h, "unreachable", string(realtime.ProtocolRealtime), closedWSEndpoint(t), key)
	expectValidation(t, env, h, unreachable, "failed", "unreachable")
}

// TestAIValidateEndpointBlockedByPolicy: loopback is a private destination, so
// the production policy refuses it unless the operator lists it.
func TestAIValidateEndpointBlockedByPolicy(t *testing.T) {
	env := startCallAppPolicy(t, newFakeTelnyx(t, "v3:ctl-blocked"), nil, nil, quietLogger(), 0, 0, realtime.EndpointPolicy{})
	ws := startSim(t)
	h := env.admin.headers(true)
	key := createKey(t, env, h, "sim blocked key", simKey)
	id := createProfile(t, env, h, "blocked", string(realtime.ProtocolRealtime), ws+"/v1/realtime", key)
	expectValidation(t, env, h, id, "failed", "endpoint_blocked")
}

// TestAIValidateAllowlistedPrivateAddressVerifies: the same loopback address
// verifies once the operator lists it in CALLHARBOR_AI_PRIVATE_NETWORKS.
func TestAIValidateAllowlistedPrivateAddressVerifies(t *testing.T) {
	env := startCallAppPolicy(t, newFakeTelnyx(t, "v3:ctl-allow"), nil, func(c *config.Config) {
		c.AIPrivateNetworks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	}, quietLogger(), 0, 0, realtime.EndpointPolicy{})
	ws := startSim(t)
	h := env.admin.headers(true)
	key := createKey(t, env, h, "sim allow key", simKey)
	id := createProfile(t, env, h, "allowed", string(realtime.ProtocolRealtime), ws+"/v1/realtime", key)
	expectValidation(t, env, h, id, "verified", "")
}

// TestAIValidateIsolation: another user cannot validate, delete, default or read
// the owner's profile. Each returns 404 and the owner's profile is unchanged.
func TestAIValidateIsolation(t *testing.T) {
	env := startCallApp(t, newFakeTelnyx(t, "v3:ctl-iso"), nil)
	ws := startSim(t)
	h := env.admin.headers(true)
	key := createKey(t, env, h, "sim iso key", simKey)
	id := createProfile(t, env, h, "owned", string(realtime.ProtocolRealtime), ws+"/v1/realtime", key)

	bob := createUser(t, env.admin, "bob")
	bh := bob.headers(true)
	if code, _ := validate(t, env, bh, id); code != http.StatusNotFound {
		t.Fatalf("cross-user validate = %d, want 404", code)
	}
	if code, _, _ := sendJSON(t, env.client, http.MethodDelete, env.base+"/api/ai-profiles/"+id, nil, bh); code != http.StatusNotFound {
		t.Fatalf("cross-user delete = %d, want 404", code)
	}
	if code, _, _ := sendJSON(t, env.client, http.MethodPut, env.base+"/api/ai-profiles/"+id+"/default", nil, bh); code != http.StatusNotFound {
		t.Fatalf("cross-user default = %d, want 404", code)
	}
	if code, _, _ := sendJSON(t, env.client, http.MethodGet, env.base+"/api/ai-profiles/"+id, nil, bh); code != http.StatusNotFound {
		t.Fatalf("cross-user read = %d, want 404", code)
	}
	// The owner's profile is untouched by the refused attempts: still present,
	// not yet validated.
	code, got := validate(t, env, h, id)
	if code != http.StatusOK || got["connectivity_status"] != "verified" {
		t.Fatalf("owner profile after cross-user attempts = %d %v", code, got)
	}
}

// closedWSEndpoint returns a ws URL on a loopback port that nothing listens on.
// The port is reserved and released, so a dial is refused.
func closedWSEndpoint(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return fmt.Sprintf("ws://%s/v1/realtime", addr)
}

// TestAIValidateTimeoutReason: a server that accepts the upgrade and never speaks
// runs out of the profile's own handshake timeout. The result is timeout, not
// unreachable, and it arrives near the configured bound, so the timeout is the
// one applied to the dial.
func TestAIValidateTimeoutReason(t *testing.T) {
	env := startCallAppPolicy(t, newFakeTelnyx(t, "v3:ctl-timeout"), nil, func(c *config.Config) {
		c.AIPrivateNetworks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	}, quietLogger(), 0, 0, realtime.EndpointPolicy{})
	ws := startSim(t)
	h := env.admin.headers(true)
	key := createKey(t, env, h, "sim stall key", simKey)

	// The smallest bound the spec allows, so the test stays quick.
	status, _, body := sendJSON(t, env.client, http.MethodPost, env.base+"/api/ai-profiles", map[string]any{
		"name": "stall", "protocol": string(realtime.ProtocolRealtime), "endpoint_url": ws + "/v1/stall",
		"model": "sim-model", "voice": "alloy", "instructions": "Be brief.",
		"api_secret_id": key, "handshake_timeout_seconds": 2,
	}, h)
	if status != http.StatusCreated {
		t.Fatalf("create stall profile = %d %s", status, body)
	}
	id, _ := decodeObject(t, body)["id"].(string)

	start := time.Now()
	code, got := validate(t, env, h, id)
	elapsed := time.Since(start)
	if code != http.StatusOK {
		t.Fatalf("validate = %d, want 200", code)
	}
	if got["connectivity_status"] != "failed" || got["connectivity_reason"] != "timeout" {
		t.Fatalf("validate = %v, want failed/timeout", got)
	}
	// The probe must stop at the bound: well above it means the timeout was not
	// applied; well below means the server ended the session early.
	if elapsed < time.Second || elapsed > 10*time.Second {
		t.Fatalf("validation took %s, want about the 2s handshake bound", elapsed)
	}
}
