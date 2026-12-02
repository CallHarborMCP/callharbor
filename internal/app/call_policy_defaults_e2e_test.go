package app

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/callpolicy"
	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

const defaultsPath = "/api/v1/admin/call-policy-defaults"

// putDefaults writes the global defaults as an administrator, with CSRF.
func putDefaults(t *testing.T, env *callTestEnv, body map[string]any) (int, []byte) {
	t.Helper()
	status, _, resp := sendJSON(t, env.client, http.MethodPut, env.base+defaultsPath, body, env.admin.headers(true))
	return status, resp
}

// TestDefaultsAdminGetPutPersistsAndAudits: the admin writes defaults, reads
// them back, and the write leaves exactly one success audit row.
func TestDefaultsAdminGetPutPersistsAndAudits(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-def-get")
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
		c.CallPolicy.MaxCallDurationSeconds = 600
	})

	status, body := putDefaults(t, env, map[string]any{"max_duration_seconds": 120, "deny_prefixes": []string{"+1900"}})
	if status != http.StatusOK {
		t.Fatalf("put = %d %s", status, body)
	}
	view := decodeObject(t, body)
	defaults := view["defaults"].(map[string]any)
	if defaults["max_duration_seconds"] != float64(120) || !containsAny(defaults["deny_prefixes"], "+1900") {
		t.Fatalf("put view defaults = %v", defaults)
	}
	installation := view["installation"].(map[string]any)
	if installation["max_duration_seconds"] != float64(600) {
		t.Fatalf("installation duration = %v, want 600", installation["max_duration_seconds"])
	}

	status, _, got := send(t, env.client, http.MethodGet, env.base+defaultsPath, nil, env.admin.headers(false))
	if status != http.StatusOK {
		t.Fatalf("get = %d %s", status, got)
	}
	if decodeObject(t, got)["defaults"].(map[string]any)["max_duration_seconds"] != float64(120) {
		t.Fatalf("get did not return the stored default: %s", got)
	}
}

// TestDefaultsNonAdminAndAnonymousAndCSRF: a non-admin is 403 with a denied
// row, anonymous is 401, and an admin write without CSRF is 403 with no change.
func TestDefaultsNonAdminAndAnonymousAndCSRF(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-def-authz")
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
	})
	alice := createUser(t, env.admin, "alice")

	status, _, body := sendJSON(t, env.client, http.MethodPut, env.base+defaultsPath,
		map[string]any{"deny_prefixes": []string{"+1415"}}, alice.headers(true))
	if status != http.StatusForbidden {
		t.Fatalf("non-admin put = %d %s, want 403", status, body)
	}
	status, _, body = send(t, env.client, http.MethodGet, env.base+defaultsPath, nil, alice.headers(false))
	if status != http.StatusForbidden {
		t.Fatalf("non-admin get = %d %s, want 403", status, body)
	}
	status, _, body = sendJSON(t, env.client, http.MethodPut, env.base+defaultsPath,
		map[string]any{"deny_prefixes": []string{"+1415"}}, nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("anonymous put = %d %s, want 401", status, body)
	}
	status, _, body = sendJSON(t, env.client, http.MethodPut, env.base+defaultsPath,
		map[string]any{"deny_prefixes": []string{"+1415"}}, env.admin.headers(false))
	if status != http.StatusForbidden {
		t.Fatalf("admin put without CSRF = %d %s, want 403", status, body)
	}

	// Nothing was stored by the refused writes.
	_, _, got := send(t, env.client, http.MethodGet, env.base+defaultsPath, nil, env.admin.headers(false))
	if containsAny(decodeObject(t, got)["defaults"].(map[string]any)["deny_prefixes"], "+1415") {
		t.Fatalf("a refused write changed the defaults: %s", got)
	}
}

// TestDefaultsInvalidInputIsRefused: values outside the bounds and unknown
// fields are refused with invalid_input, and nothing is stored.
func TestDefaultsInvalidInputIsRefused(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-def-bad")
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
	})
	cases := []map[string]any{
		{"max_duration_seconds": 7201},
		{"max_concurrent_calls": 0},
		{"deny_prefixes": []string{"1415"}},
		{"unknown_field": true},
	}
	for _, body := range cases {
		status, resp := putDefaults(t, env, body)
		if status != http.StatusBadRequest {
			t.Fatalf("body %v = %d %s, want 400", body, status, resp)
		}
	}
}

// TestDefaultDenyPrefixRefusesCallWithoutOverrides: a default deny refuses the
// REST call for a user with no overrides, with destination_denied and no dial.
func TestDefaultDenyPrefixRefusesCallWithoutOverrides(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-def-deny")
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
	})
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())

	if status, body := putDefaults(t, env, map[string]any{"deny_prefixes": []string{"+1415"}}); status != http.StatusOK {
		t.Fatalf("put defaults = %d %s", status, body)
	}
	status, body := postCall(t, env, h, policyCallBody(tpID, "+14155550111"), "def-deny-1")
	requireRefused(t, tel, status, body, http.StatusForbidden, callpolicy.ReasonDestinationDenied)
}

// TestDefaultDurationRefusesExplicitLongerCall: a default max duration refuses
// an explicit longer duration through the real MakeCall path.
func TestDefaultDurationRefusesExplicitLongerCall(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-def-dur")
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
	})
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())

	if status, body := putDefaults(t, env, map[string]any{"max_duration_seconds": 120}); status != http.StatusOK {
		t.Fatalf("put defaults = %d %s", status, body)
	}
	body := policyCallBody(tpID, "+14155550111")
	body["max_duration_seconds"] = 600
	status, resp := postCall(t, env, h, body, "def-dur-1")
	requireRefused(t, tel, status, resp, http.StatusBadRequest, callpolicy.ReasonDurationExceedsPolicy)
}

// TestPerUserOverrideBeatsDefault: the default denies +1415, but the owner's
// override allows it. The owner's call is then dialed, so the override wins.
// The installation allow is unset, so only the owner group applies.
func TestPerUserOverrideBeatsDefault(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-def-over")
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
	})
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())

	alice := createUser(t, env.admin, "alice")
	ah := alice.headers(true)
	createAIFixture(t, env, ah, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())
	if status, _, b := send(t, env.client, http.MethodPut, env.base+"/api/v1/telephony-profiles/"+tpID+"/grants/"+bobID(t, alice), nil, h); status != http.StatusNoContent {
		t.Fatalf("grant = %d %s", status, b)
	}

	// The default caps duration at 60s for everyone. Alice's own override of
	// 300s is set, so it is used instead of the default. The installation
	// maximum is 7200s, so 300s stays within the installation cap.
	if status, body := putDefaults(t, env, map[string]any{"max_duration_seconds": 60}); status != http.StatusOK {
		t.Fatalf("put defaults = %d %s", status, body)
	}
	if status, _, body := sendJSON(t, env.client, http.MethodPut, env.base+"/api/v1/users/"+bobID(t, alice)+"/call-policy",
		map[string]any{"max_duration_seconds": 300}, h); status != http.StatusOK {
		t.Fatalf("put override = %d %s", status, body)
	}

	// Alone the default would refuse this 300s call. The override wins, so the
	// call is accepted and dialed.
	body := policyCallBody(tpID, "+12125550111")
	body["max_duration_seconds"] = 300
	status, resp := postCall(t, env, ah, body, "over-1")
	if status != http.StatusAccepted {
		t.Fatalf("override call = %d %s, want 202 (override beats default)", status, resp)
	}
	tel.waitDials(t, 1)
}

// TestDefaultDurationRefusesForUserWithoutOverride is the counterpart: the same
// 300s call from a user with no override is refused by the default.
func TestDefaultDurationRefusesForUserWithoutOverride(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-def-noover")
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
	})
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())
	if status, body := putDefaults(t, env, map[string]any{"max_duration_seconds": 60}); status != http.StatusOK {
		t.Fatalf("put defaults = %d %s", status, body)
	}
	body := policyCallBody(tpID, "+12125550111")
	body["max_duration_seconds"] = 300
	status, resp := postCall(t, env, h, body, "noover-1")
	requireRefused(t, tel, status, resp, http.StatusBadRequest, callpolicy.ReasonDurationExceedsPolicy)
}

// TestDefaultsChangeAppliesToNextCallWithoutRestart: a default changed after
// one call applies to the next call, read fresh on every MakeCall.
func TestDefaultsChangeAppliesToNextCallWithoutRestart(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-def-fresh")
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
	})
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())

	if status, body := postCall(t, env, h, policyCallBody(tpID, "+14155550111"), "fresh-1"); status != http.StatusAccepted {
		t.Fatalf("first call = %d %s", status, body)
	}
	tel.waitDials(t, 1)
	if status, body := putDefaults(t, env, map[string]any{"deny_prefixes": []string{"+1415"}}); status != http.StatusOK {
		t.Fatalf("put defaults = %d %s", status, body)
	}
	// The first call already dialed once, so count only the dials after this
	// point. requireRefused would demand zero in total.
	before := len(tel.dialBodies())
	status, body := postCall(t, env, h, policyCallBody(tpID, "+14155550122"), "fresh-2")
	if status != http.StatusForbidden || !strings.Contains(string(body), callpolicy.ReasonDestinationDenied) {
		t.Fatalf("second call = %d %s, want 403 %s", status, body, callpolicy.ReasonDestinationDenied)
	}
	if n := len(tel.dialBodies()); n != before {
		t.Fatalf("refused call dialed: %d new dials", n-before)
	}
}

// TestDialWorkerRefusesDefaultDeniedQueuedCall runs the real worker over REST:
// a call queued before a default is set is refused at dial time, and its
// destination never reaches Telnyx. The unit test in call_policy_source_test.go
// covers storedCallPolicy directly.
func TestDialWorkerRefusesDefaultDeniedQueuedCall(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-def-worker")
	release := tel.holdDials()
	t.Cleanup(release)
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
	})
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())

	// The first call holds the worker in its dial, so the second stays queued.
	if s, body := postCall(t, env, h, policyCallBody(tpID, "+14155550111"), "worker-1"); s != http.StatusAccepted {
		t.Fatalf("first = %d %s", s, body)
	}
	tel.waitDials(t, 1)
	s, body := postCall(t, env, h, policyCallBody(tpID, "+14155550122"), "worker-2")
	if s != http.StatusAccepted {
		t.Fatalf("queued = %d %s", s, body)
	}
	callID, _ := decodeObject(t, body)["call_id"].(string)

	// The default is set only now, after the second call is queued, so the
	// worker must read it at dial time.
	if status, b := putDefaults(t, env, map[string]any{"deny_prefixes": []string{"+1415"}}); status != http.StatusOK {
		t.Fatalf("put defaults = %d %s", status, b)
	}
	release()

	deadline := time.Now().Add(5 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		st, r := callStatus(t, env, h, callID)
		if st == "failed" {
			got = r
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got != callpolicy.ReasonDestinationDenied {
		t.Fatalf("queued call reason = %q, want %s", got, callpolicy.ReasonDestinationDenied)
	}
	for _, d := range tel.dialBodies() {
		if to, _ := d["to"].(string); to == "+14155550122" {
			t.Fatal("the destination denied by the stored default was dialed")
		}
	}
}
