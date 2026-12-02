//go:build e2e

package e2e

import (
	"context"
	"os"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Destinations for the error scenarios. Each differs from the Journey's callee,
// so a scripted rejection can never touch the Journey's calls.
const (
	dialRejectedTo = "+14155550122"
	noAnswerTo     = "+14155550133"
)

// TestErrors is design scenario 2 for the main phase: calls that fail visibly
// with a reason. Each subtest has its own user, so limits and profiles never
// interact between scenarios. Subtests run in order and share the stack.
func TestErrors(t *testing.T) {
	requirePhase(t, phaseMain)
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ensureAdmin(t, cfg)
	admin := loginAdmin(t, cfg)
	signer, err := LoadSigner(cfg.WebhookKeyFile)
	if err != nil {
		t.Fatalf("webhook signer: %v", err)
	}
	t.Run("dial_rejected", func(t *testing.T) {
		testDialRejected(t, cfg, admin)
	})
	t.Run("no_answer", func(t *testing.T) {
		testNoAnswer(t, cfg, admin, signer)
	})
	runProviderDrop(t, cfg, admin, signer)
	for _, c := range incompatibleCases {
		t.Run("incompatible_protocol/"+c.name, func(t *testing.T) {
			testIncompatibleProtocol(t, cfg, admin, signer, c)
		})
	}
}

// errorsMCP grants the user an OAuth token and connects an MCP session for it.
func errorsMCP(t *testing.T, cfg Config, user *Session) *mcp.ClientSession {
	t.Helper()
	clientID := registerClient(t, cfg, cfg.BaseURL+callbackPath)
	token := oauthGrant(t, cfg, user, clientID, cfg.BaseURL+callbackPath)
	return mcpSession(t, cfg, token)
}

// testDialRejected: Telnyx refuses the dial with HTTP 422. CallHarbor must
// record the call as failed with dial_rejected, and the sim must show one
// rejected dial and nothing unexpected. No control id is ever recorded.
func testDialRejected(t *testing.T, cfg Config, admin *Session) {
	t.Helper()
	user, telID := errorsUser(t, cfg, admin, "errors-dial", "realtime_ws")
	sess := errorsMCP(t, cfg, user)
	tel := NewTelnyxControl(cfg)
	ctx := context.Background()
	if err := tel.Script(ctx, map[string]any{
		dialRejectedTo: map[string]any{"reject_status": 422, "reject_code": "10005"},
	}, map[string]any{}); err != nil {
		t.Fatalf("script dial rejection: %v", err)
	}
	t.Cleanup(func() { _ = tel.Script(context.Background(), map[string]any{}, map[string]any{}) })

	callID := makeCallTo(t, sess, telID, dialRejectedTo, "errors-dial-1", "Confirm the appointment", briefContext)
	v := waitFailed(t, sess, callID)
	assertFailedReason(t, v, "dial_rejected")

	st, err := tel.State(ctx)
	if err != nil {
		t.Fatalf("telnyx state: %v", err)
	}
	if !hasRejectedDialTo(st, dialRejectedTo) {
		t.Fatalf("telnyx sim recorded no rejected dial to %s: %s", dialRejectedTo, jsonOf(st.Dials))
	}
	assertTelnyxClean(t, st)
	t.Logf("call %s failed: technical_status=%s reason=%s", callID, v.TechnicalStatus, v.Details.OutcomeReasonCode)
}

// hasRejectedDialTo reports whether the sim recorded a dial to the number that
// returned no control id, which is what a refused dial looks like.
func hasRejectedDialTo(st TelnyxState, to string) bool {
	for _, d := range st.Dials {
		if got, _ := d.Body["to"].(string); got == to && d.CallControlID == "" && d.KeyMatched {
			return true
		}
	}
	return false
}

// testNoAnswer: the dial is accepted, then the provider reports the call was
// not answered (hangup_cause no_answer) before any answer. CallHarbor must
// record the call as failed with no_answer.
func testNoAnswer(t *testing.T, cfg Config, admin *Session, signer *Signer) {
	t.Helper()
	user, telID := errorsUser(t, cfg, admin, "errors-noanswer", "realtime_ws")
	sess := errorsMCP(t, cfg, user)
	callID := makeCallTo(t, sess, telID, noAnswerTo, "errors-noanswer-1", "Confirm the appointment", briefContext)

	tel := NewTelnyxControl(cfg)
	controlID, _, _, body := dialFor(t, tel, callID)
	assertDialBodyTelephonyOnly(t, body)

	ctx := context.Background()
	hc := cfg.httpClient()
	if err := signer.Webhook(ctx, hc, cfg.BaseURL, callID, "call.initiated", "evt-init-"+callID, controlID); err != nil {
		t.Fatalf("call.initiated: %v", err)
	}
	if err := signer.WebhookWith(ctx, hc, cfg.BaseURL, callID, "call.hangup", "evt-hup-"+callID, controlID,
		map[string]any{"hangup_cause": "no_answer"}); err != nil {
		t.Fatalf("call.hangup no_answer: %v", err)
	}

	v := waitFailed(t, sess, callID)
	assertFailedReason(t, v, "no_answer")
	st, err := tel.State(ctx)
	if err != nil {
		t.Fatalf("telnyx state: %v", err)
	}
	assertTelnyxClean(t, st)
	t.Logf("call %s failed: technical_status=%s reason=%s", callID, v.TechnicalStatus, v.Details.OutcomeReasonCode)
}
