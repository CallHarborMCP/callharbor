package mcp

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// noRecordingStore satisfies service.RecordingStore for an MCP fixture with no
// recordings. The owner check runs before this store is read, so a foreign call
// never reaches it. It records audit rows through the shared fake.
type noRecordingStore struct{ f *fakeStore }

func (n noRecordingStore) GetRecordingForCall(_ context.Context, _, _ string) (storage.Recording, error) {
	return storage.Recording{}, storage.ErrRecordingNotFound
}

func (n noRecordingStore) InsertAudit(ctx context.Context, e storage.AuditEvent) error {
	return n.f.InsertAudit(ctx, e)
}

// testServerWithRecordings is testServer with a recording store attached, so
// get_recording takes its real owner-check path instead of the unavailable
// answer a server with no recordings returns.
func testServerWithRecordings(t *testing.T, store *fakeStore, logger *slog.Logger, tokens testTokens) *httptest.Server {
	t.Helper()
	svc := service.New(store).WithTranscripts(store).WithRecordings(noRecordingStore{f: store}, nil, t.TempDir())
	h := New(svc, "test", logger)
	ts := httptest.NewServer(auth.RequireBearerToken(tokens.verifier(), nil)(h))
	t.Cleanup(ts.Close)
	return ts
}

// TestMCPOwnerToolsStayOwnerScopedForAnyToken is the MCP side of the
// administrator content boundary. MCP builds its actor from the token alone
// (actorFromRequest) and never sets the administrator flag, so no MCP token
// reaches another user's call content. The test reads bob's call c-b1 through
// each call-content tool from two non-owner sessions. Each read is refused as
// not_found, returns no content, and writes no admin.content_access row.
func TestMCPOwnerToolsStayOwnerScopedForAnyToken(t *testing.T) {
	tools := []struct {
		name string
		args map[string]any
	}{
		{ToolGetCall, map[string]any{"call_id": "c-b1"}},
		{ToolGetTranscript, map[string]any{"call_id": "c-b1"}},
		{ToolGetRecording, map[string]any{"call_id": "c-b1"}},
	}
	// alice is an ordinary user; the second token belongs to a second user so the
	// same foreign-call read is exercised from two separate sessions.
	for _, token := range []string{"tok-alice", "tok-carol"} {
		for _, tool := range tools {
			t.Run(token+"/"+tool.name, func(t *testing.T) {
				store := transcriptFixture()
				logger, _ := captureLogger()
				ts := testServerWithRecordings(t, store, logger, testTokens{
					"tok-alice": tokenFor("alice", service.ScopeRead),
					"tok-carol": tokenFor("carol", service.ScopeRead),
				})
				sess := connect(t, ts, token)

				code, msg, text := failure(t, call(t, sess, tool.name, tool.args))
				if code != "not_found" || msg != "call not found" {
					t.Fatalf("%s envelope = %q %q, want not_found", tool.name, code, msg)
				}
				if strings.Contains(text, "hello from") || strings.Contains(text, "callee reply") {
					t.Fatalf("%s leaked another owner's transcript: %s", tool.name, text)
				}
				for _, a := range store.audits {
					if a.Action == "admin.content_access" {
						t.Fatalf("MCP wrote an admin.content_access row: %+v", a)
					}
				}
			})
		}
	}
}
