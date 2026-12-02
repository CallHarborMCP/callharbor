//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestBoundaries is design scenario 3 for the main phase: the refusal edges.
// Each subtest uses a fresh user and telephony profile, so limits and state
// never interact with another scenario. Calls placed here count against the
// per-user concurrency and hourly limits like any other call.
func TestBoundaries(t *testing.T) {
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
	t.Run("unsigned_webhook", func(t *testing.T) {
		testUnsignedWebhook(t, cfg, admin)
	})
	t.Run("bad_signature_webhook", func(t *testing.T) {
		testBadSignatureWebhook(t, cfg, admin)
	})
	t.Run("replayed_webhook", func(t *testing.T) {
		testReplayedWebhook(t, cfg, admin, signer)
	})
	boundaryAccess(t, cfg, admin)
}

// boundaryCall places one call and dials it, so it has a control id and a live
// state that a forged webhook could try to move. It returns the owner's MCP
// session and REST session, the call id and the control id.
func boundaryCall(t *testing.T, cfg Config, admin *Session, name string) (*mcp.ClientSession, *Session, string, string) {
	t.Helper()
	sess, user, callID, controlID, _ := boundaryDialedCall(t, cfg, admin, name)
	return sess, user, callID, controlID
}

// boundaryDialedCall is boundaryCall that also returns the media stream URL
// the dial carried, for the media subtest.
func boundaryDialedCall(t *testing.T, cfg Config, admin *Session, name string) (*mcp.ClientSession, *Session, string, string, string) {
	t.Helper()
	user, telID := telephonyUser(t, cfg, admin, name)
	aiID := setupAIProfile(t, user, cfg, "realtime_ws", simEndpoint("realtime_ws"))
	setDefaultAIProfile(t, user, aiID)
	sess := errorsMCP(t, cfg, user)
	callID := makeCallTo(t, sess, telID, calleeNumber, name+"-call", "Confirm the appointment", briefContext)
	controlID, streamURL, _, body := dialFor(t, NewTelnyxControl(cfg), callID)
	assertDialBodyTelephonyOnly(t, body)
	signer, err := LoadSigner(cfg.WebhookKeyFile)
	if err != nil {
		t.Fatalf("webhook signer: %v", err)
	}
	t.Cleanup(func() { endBoundaryCall(t, cfg, signer, sess, callID, controlID) })
	return sess, user, callID, controlID, streamURL
}

// endBoundaryCall ends a boundary call with a signed call.hangup carrying a
// unique event id, then waits for a terminal state. No boundary call may stay
// live after its subtest.
func endBoundaryCall(t *testing.T, cfg Config, signer *Signer, sess *mcp.ClientSession, callID, controlID string) {
	t.Helper()
	if err := signer.Webhook(context.Background(), cfg.httpClient(), cfg.BaseURL,
		callID, "call.hangup", "evt-hup-"+callID, controlID); err != nil {
		t.Fatalf("call.hangup for boundary call %s: %v", callID, err)
	}
	pollUntil(t, "boundary call "+callID+" to be terminal", callTimeout, func() bool {
		s := getCallByID(t, sess, callID).TechnicalStatus
		return s == "ended" || s == "failed"
	})
}

// callSnapshot is the call's technical status plus its event list, read
// through MCP for the status and REST for the events. A refused webhook must
// leave every field unchanged.
type callSnapshot struct {
	status   string
	events   int
	lastKind string
}

func snapshotCall(t *testing.T, sess *mcp.ClientSession, user *Session, callID string) callSnapshot {
	t.Helper()
	v := getCallByID(t, sess, callID)
	code, body := user.Call(http.MethodGet, "/api/v1/calls/"+callID+"/events", nil)
	expectStatus(t, "list call events", code, http.StatusOK, body)
	var page struct {
		Events []struct {
			Kind string `json:"kind"`
		} `json:"events"`
	}
	mustJSON(t, body, &page)
	snap := callSnapshot{status: v.TechnicalStatus, events: len(page.Events)}
	if n := len(page.Events); n > 0 {
		snap.lastKind = page.Events[n-1].Kind
	}
	return snap
}

// hangupBody is a call.hangup body with a fresh event id. The id is unique per
// call, so only the signature or the replay decides what happens to it.
func hangupBody(callID, controlID, eventID string) []byte {
	b, _ := json.Marshal(map[string]any{"data": map[string]any{
		"record_type": "event", "id": eventID, "event_type": "call.hangup",
		"occurred_at": time.Now().UTC().Format(time.RFC3339),
		"payload": map[string]any{
			"call_control_id": controlID,
			"client_state":    base64.StdEncoding.EncodeToString([]byte(callID)),
			"hangup_cause":    "normal_clearing",
		},
	}})
	return b
}

// postWebhook sends raw bytes to the call's webhook path with the given
// headers. It returns the status and the response body.
func postWebhook(t *testing.T, cfg Config, callID string, body []byte, hdr http.Header) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		cfg.BaseURL+"/telnyx/calls/"+callID+"/webhook", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new webhook request: %v", err)
	}
	req.Header = hdr.Clone()
	req.Header.Set("Content-Type", "application/json")
	resp, err := cfg.httpClient().Do(req)
	if err != nil {
		t.Fatalf("post webhook: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// signedHeaders signs body with priv, as Telnyx does.
func signedHeaders(priv ed25519.PrivateKey, body []byte) http.Header {
	return telnyx.Sign(priv, time.Now(), body)
}

// testUnsignedWebhook sends a well-formed hangup with no signature headers. The
// endpoint must refuse it with a 4xx, and the call must not move.
func testUnsignedWebhook(t *testing.T, cfg Config, admin *Session) {
	t.Helper()
	sess, user, callID, controlID := boundaryCall(t, cfg, admin, "bnd-unsigned")
	before := snapshotCall(t, sess, user, callID)

	status, body := postWebhook(t, cfg, callID, hangupBody(callID, controlID, "evt-unsigned-"+callID), http.Header{})
	if status < 400 || status > 499 {
		t.Fatalf("unsigned webhook = %d %s, want 4xx", status, truncate(body))
	}
	after := snapshotCall(t, sess, user, callID)
	if after != before {
		t.Fatalf("unsigned webhook changed state: before %+v, after %+v", before, after)
	}
	t.Logf("unsigned webhook refused: status=%d, call %s, events=%d", status, after.status, after.events)
}

// testBadSignatureWebhook signs the body with a key that is not the webhook
// key. The signature is well-formed but wrong, so the endpoint must refuse it
// with a 4xx and leave the call unchanged.
func testBadSignatureWebhook(t *testing.T, cfg Config, admin *Session) {
	t.Helper()
	sess, user, callID, controlID := boundaryCall(t, cfg, admin, "bnd-badsig")
	before := snapshotCall(t, sess, user, callID)

	_, foreign, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("foreign key: %v", err)
	}
	body := hangupBody(callID, controlID, "evt-badsig-"+callID)
	status, respBody := postWebhook(t, cfg, callID, body, signedHeaders(foreign, body))
	if status < 400 || status > 499 {
		t.Fatalf("bad-signature webhook = %d %s, want 4xx", status, truncate(respBody))
	}
	after := snapshotCall(t, sess, user, callID)
	if after != before {
		t.Fatalf("bad-signature webhook changed state: before %+v, after %+v", before, after)
	}
	t.Logf("bad-signature webhook refused: status=%d, call %s, events=%d", status, after.status, after.events)
}

// testReplayedWebhook applies one signed call.initiated and then sends the
// identical signed bytes again. The second delivery must not apply: the event
// list must gain exactly one entry for the first delivery and none for the
// replay, and the call must not move again.
func testReplayedWebhook(t *testing.T, cfg Config, admin *Session, signer *Signer) {
	t.Helper()
	sess, user, callID, controlID := boundaryCall(t, cfg, admin, "bnd-replay")
	before := snapshotCall(t, sess, user, callID)

	body := hangupBody(callID, controlID, "evt-replay-"+callID)
	hdr := signedHeaders(signer.key, body)
	status1, resp1 := postWebhook(t, cfg, callID, body, hdr)
	if status1 != http.StatusOK {
		t.Fatalf("first delivery = %d %s, want 200", status1, truncate(resp1))
	}
	once := snapshotCall(t, sess, user, callID)
	if once.events != before.events+1 {
		t.Fatalf("first delivery added %d events, want 1", once.events-before.events)
	}

	status2, resp2 := postWebhook(t, cfg, callID, body, hdr)
	t.Logf("replay: first=%d second=%d body=%s", status1, status2, truncate(resp2))
	after := snapshotCall(t, sess, user, callID)
	if after != once {
		t.Fatalf("replay changed state: after first %+v, after replay %+v", once, after)
	}
	if status2 >= 500 {
		t.Fatalf("replay = %d, want a refusal or a no-op, not a server fault", status2)
	}
}
