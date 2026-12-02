//go:build e2e

package e2e

import (
	"sync"
	"testing"
)

// adminOnce guards first-admin setup. The setup endpoint creates one admin per
// stack, and every main-phase test that needs an admin shares it. Go runs
// tests in file-name order, so TestErrors (errors_test.go) runs before
// TestJourney (journey_test.go); both call ensureAdmin.
var adminOnce sync.Once

// ensureAdmin creates the first admin and sets the private AI endpoint policy
// to all_users, once per process. The test stack's endpoints are private
// simulators, so the operator setting must allow them. The
// CALLHARBOR_AI_PRIVATE_NETWORKS allowlist still bounds which private addresses
// can be dialled.
func ensureAdmin(t *testing.T, cfg Config) {
	t.Helper()
	adminOnce.Do(func() {
		admin := setupAdmin(t, cfg)
		setEndpointPolicy(t, admin, "all_users")
	})
}

// loginAdmin returns a fresh admin session with its own cookie jar.
func loginAdmin(t *testing.T, cfg Config) *Session {
	t.Helper()
	s := newSession(t, cfg)
	s.Login(adminUser, adminPass)
	return s
}
