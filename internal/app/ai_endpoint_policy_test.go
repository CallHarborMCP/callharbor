package app

import (
	"net/http"
	"net/netip"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// loopbackAllowlist is the operator's CALLHARBOR_AI_PRIVATE_NETWORKS value for
// these tests: the loopback simulator is permitted at the operator level, so
// only the per-owner rule decides the outcome.
func loopbackAllowlist(c *config.Config) {
	c.AIPrivateNetworks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
}

// setEndpointPolicy changes the private endpoint setting through the admin API.
func setEndpointPolicy(t *testing.T, env *callTestEnv, h http.Header, access string) {
	t.Helper()
	status, _, body := sendJSON(t, env.client, http.MethodPut, env.base+"/api/v1/admin/ai-endpoint-policy",
		map[string]any{"access": access}, h)
	if status != http.StatusOK {
		t.Fatalf("set endpoint policy %s = %d %s", access, status, body)
	}
}

// TestAIValidatePrivatePolicyByOwner: validation reports endpoint_blocked for a
// user owner under administrators, and verifies it under all_users. An
// admin-owned profile verifies under both settings.
func TestAIValidatePrivatePolicyByOwner(t *testing.T) {
	env := startCallAppPolicy(t, newFakeTelnyx(t, "v3:ctl-policy"), nil, loopbackAllowlist, quietLogger(), 0, 0, realtime.EndpointPolicy{})
	ws := startSim(t)
	admin := env.admin.headers(true)
	key := createKey(t, env, admin, "policy admin key", simKey)
	adminProfile := createProfile(t, env, admin, "admin-private", string(realtime.ProtocolRealtime), ws+"/v1/realtime", key)

	alice := createUser(t, env.admin, "alice")
	ah := alice.headers(true)
	aliceKey := createKey(t, env, ah, "policy alice key", simKey)
	aliceProfile := createProfile(t, env, ah, "alice-private", string(realtime.ProtocolRealtime), ws+"/v1/realtime", aliceKey)

	// The harness sets all_users. Start from the fresh-install default, which
	// blocks the user owner.
	setEndpointPolicy(t, env, admin, "administrators")
	expectValidation(t, env, ah, aliceProfile, "failed", "endpoint_blocked")
	expectValidation(t, env, admin, adminProfile, "verified", "")

	setEndpointPolicy(t, env, admin, "all_users")
	expectValidation(t, env, ah, aliceProfile, "verified", "")
	expectValidation(t, env, admin, adminProfile, "verified", "")

	setEndpointPolicy(t, env, admin, "administrators")
	expectValidation(t, env, ah, aliceProfile, "failed", "endpoint_blocked")
	expectValidation(t, env, admin, adminProfile, "verified", "")
}

// TestAIEndpointPolicyAdminOnly: a user cannot read or change the private
// endpoint policy. The admin-only routes answer 403.
func TestAIEndpointPolicyAdminOnly(t *testing.T) {
	env := startCallAppPolicy(t, newFakeTelnyx(t, "v3:ctl-policy-role"), nil, loopbackAllowlist, quietLogger(), 0, 0, realtime.EndpointPolicy{})
	alice := createUser(t, env.admin, "alice")
	ah := alice.headers(true)
	status, _, _ := sendJSON(t, env.client, http.MethodPut, env.base+"/api/v1/admin/ai-endpoint-policy",
		map[string]any{"access": "administrators"}, ah)
	if status != http.StatusForbidden {
		t.Fatalf("user set policy = %d, want 403", status)
	}
	status, _, _ = sendJSON(t, env.client, http.MethodGet, env.base+"/api/v1/admin/ai-endpoint-policy", nil, alice.headers(false))
	if status != http.StatusForbidden {
		t.Fatalf("user get policy = %d, want 403", status)
	}
}

// TestGranteeCallOnSharedAIProfile: a grantee with no AI profile of their own
// places a call on the owner's telephony profile. The stored call carries the
// shared AI profile, and a non-grantee is refused.
func TestGranteeCallOnSharedAIProfile(t *testing.T) {
	const ctl = "v3:ctl-grantee-ai"
	tel := newFakeTelnyx(t, ctl)
	ai := newFakeAI(t, realtime.ProtocolRealtime)
	env := startCallApp(t, tel, nil)
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	adminAIID := createSharedAIProfile(t, env, h, realtime.ProtocolRealtime, ai.endpoint())

	bob := createUser(t, env.admin, "bob")
	bh := bob.headers(true)
	carol := createUser(t, env.admin, "carol")
	ch := carol.headers(true)

	status, _, body := send(t, env.client, http.MethodPut, env.base+"/api/v1/telephony-profiles/"+tpID+"/grants/"+bobID(t, bob), nil, h)
	if status != http.StatusNoContent {
		t.Fatalf("grant telephony to bob = %d %s", status, body)
	}
	status, _, body = send(t, env.client, http.MethodPut, env.base+"/api/v1/ai-profiles/"+adminAIID+"/grants/"+bobID(t, bob), nil, h)
	if status != http.StatusNoContent {
		t.Fatalf("grant ai to bob = %d %s", status, body)
	}

	// Carol has no grant on the AI profile, so her call is refused.
	status, _, body = sendJSON(t, env.client, http.MethodPost, env.base+"/api/v1/calls", makeCallBody(tpID), withIdempotency(ch, "carol-ai-1"))
	if status == http.StatusAccepted {
		t.Fatalf("ungranted call accepted: %s", body)
	}

	status, _, body = sendJSON(t, env.client, http.MethodPost, env.base+"/api/v1/calls", makeCallBody(tpID), withIdempotency(bh, "bob-ai-1"))
	if status != http.StatusAccepted {
		t.Fatalf("grantee call = %d %s", status, body)
	}
	callID, _ := decodeObject(t, body)["call_id"].(string)

	status, _, body = sendJSON(t, env.client, http.MethodGet, env.base+"/api/v1/calls/"+callID, nil, bh)
	if status != http.StatusOK {
		t.Fatalf("grantee call detail = %d %s", status, body)
	}
	if got := decodeObject(t, body)["ai_profile_id"]; got != adminAIID {
		t.Fatalf("stored ai_profile_id = %v, want %s", got, adminAIID)
	}
}

// createSharedAIProfile creates an admin-owned AI profile with the admin's key
// and returns its id, read back from the owner's listing by name.
func createSharedAIProfile(t *testing.T, env *callTestEnv, h http.Header, protocol realtime.Protocol, endpoint string) string {
	t.Helper()
	createAIFixture(t, env, h, protocol, endpoint)
	status, _, body := sendJSON(t, env.client, http.MethodGet, env.base+"/api/v1/ai-profiles", nil, h)
	if status != http.StatusOK {
		t.Fatalf("list ai profiles = %d %s", status, body)
	}
	profiles, _ := decodeObject(t, body)["profiles"].([]any)
	for _, raw := range profiles {
		p, _ := raw.(map[string]any)
		if id, _ := p["id"].(string); id != "" && p["access"] == "owner" {
			return id
		}
	}
	t.Fatal("no admin ai profile listed as owner")
	return ""
}
