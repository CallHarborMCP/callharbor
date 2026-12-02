//go:build e2e

package e2e

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// errorsUser sets up a fresh plain user with one telephony profile and one AI
// profile of the given protocol. Every error scenario gets its own user, so
// one scenario's calls never count against another's limits.
func errorsUser(t *testing.T, cfg Config, admin *Session, name, protocol string) (*Session, string) {
	t.Helper()
	user, telID := telephonyUser(t, cfg, admin, name)
	aiID := setupAIProfile(t, user, cfg, protocol, simEndpoint(protocol))
	setDefaultAIProfile(t, user, aiID)
	return user, telID
}

// telephonyUser sets up a fresh user with recording opted in and one telephony
// profile, and no AI profile. Scenarios that need to control every AI probe
// use it, so the simulators see only their own attempts.
func telephonyUser(t *testing.T, cfg Config, admin *Session, name string) (*Session, string) {
	t.Helper()
	createUser(t, admin, name)
	user := loginUser(t, cfg, name)
	optInRecording(t, user)
	telID := setupTelephony(t, user, readPublicFile(t, "telnyx-webhook.pub"))
	registerRunUser(user)
	return user, telID
}

// registerRunUser records the session's username in sut-state. TestCleanup
// reads that list to find every run user's calls, so cleanup does not depend
// on process memory.
func registerRunUser(s *Session) {
	if s.username != "" {
		recordRunUsername(s.username)
	}
}

// waitFailed polls get_call until the call is failed, bounded by callTimeout,
// and returns the view. It never fails inside the poll.
func waitFailed(t *testing.T, sess *mcp.ClientSession, callID string) callView {
	t.Helper()
	var v callView
	pollUntil(t, "call "+callID+" to fail", callTimeout, func() bool {
		v = getCallByID(t, sess, callID)
		return v.TechnicalStatus == "failed"
	})
	return v
}

// jsonOf renders v compactly for a failure message.
func jsonOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "<unmarshalable>"
	}
	return string(b)
}

// assertFailedReason checks a failed call carries the expected reason code.
func assertFailedReason(t *testing.T, v callView, reason string) {
	t.Helper()
	if v.Details.OutcomeReasonCode != reason {
		t.Fatalf("reason = %q, want %q", v.Details.OutcomeReasonCode, reason)
	}
}
