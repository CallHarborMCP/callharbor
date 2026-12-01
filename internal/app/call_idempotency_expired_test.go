package app

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// TestRESTReplayAfterContentPurgeIsExpiredConflict: retention purges a call's
// content while its row remains. A replay of its key over REST must return 409
// with the idempotency_key_expired reason, never a server error or a replay of
// the call.
func TestRESTReplayAfterContentPurgeIsExpiredConflict(t *testing.T) {
	tel := newFakeTelnyx(t, "v3:ctl-expired")
	env := startCallAppWith(t, tel, nil, func(c *config.Config) {
		c.CallPolicy = config.DefaultCallPolicy()
	})
	h := env.admin.headers(true)
	tpID := createTelephonyFixture(t, env, h)
	createAIFixture(t, env, h, realtime.ProtocolRealtime, newFakeAI(t, realtime.ProtocolRealtime).endpoint())

	const key = "expired-replay-1"
	status, body := postCall(t, env, h, policyCallBody(tpID, "+14155550111"), key)
	if status != http.StatusAccepted {
		t.Fatalf("first call = %d %s, want 202", status, body)
	}
	callID := decodeObject(t, body)["call_id"].(string)

	// Purge the call's content (brief, transcript, events) and keep the row, as
	// the retention pass does once the transcript window has passed.
	st, err := storage.Open(context.Background(), filepath.Join(env.dataDir, databaseFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.PurgeCallContent(context.Background(), callID, time.Now().UTC().Format(storage.TimeLayout)); err != nil {
		t.Fatalf("purge call content: %v", err)
	}

	status, body = postCall(t, env, h, policyCallBody(tpID, "+14155550111"), key)
	if status != http.StatusConflict {
		t.Fatalf("replay after purge = %d %s, want 409", status, body)
	}
	if !strings.Contains(string(body), service.ReasonIdempotencyKeyExpired) {
		t.Fatalf("replay body lacks %q: %s", service.ReasonIdempotencyKeyExpired, body)
	}
	if strings.Contains(string(body), callID) {
		t.Fatalf("expired replay echoes the purged call id: %s", body)
	}
}
