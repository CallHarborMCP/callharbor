//go:build e2e

package e2e

import (
	"net/http"
	"testing"
)

// Fixture identifiers and values. They are test data, not secrets.
const (
	adminUser    = "admin"
	adminPass    = "correct-horse-battery"
	userPass     = "another-long-passphrase"
	callerNumber = "+14155550100"
	calleeNumber = "+14155550111"
	connectionID = "conn-e2e"
	oauthState   = "e2e-state"
	callbackPath = "/callback"
	mcpPath      = "/mcp"
)

// setupAdmin creates the first admin through the setup endpoint and logs in.
func setupAdmin(t *testing.T, cfg Config) *Session {
	t.Helper()
	s := newSession(t, cfg)
	status, body := s.do(http.MethodPost, "/api/setup", "", map[string]any{"username": adminUser, "password": adminPass})
	expectStatus(t, "setup admin", status, http.StatusCreated, body)
	s.Login(adminUser, adminPass)
	return s
}

// createUser creates a plain user through the admin session.
func createUser(t *testing.T, admin *Session, username string) {
	t.Helper()
	status, body := admin.Call(http.MethodPost, "/api/users",
		map[string]any{"username": username, "password": userPass, "role": "user"})
	expectStatus(t, "create user "+username, status, http.StatusCreated, body)
}

// loginUser logs in as a plain user with its own cookie jar.
func loginUser(t *testing.T, cfg Config, username string) *Session {
	t.Helper()
	s := newSession(t, cfg)
	s.Login(username, userPass)
	return s
}
