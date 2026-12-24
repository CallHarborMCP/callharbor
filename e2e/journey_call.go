//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// briefContext is 19000 runes, just under the 20000-rune limit on the context
// field, so the rendered brief is over 20 KB and the test covers the
// context-size path the design requires.
var briefContext = strings.Repeat("c", 19000)

// briefInstructions is the second large field in the brief.
var briefInstructions = strings.Repeat("i", 8000)

// callTimeout bounds every wait for the call to progress. It is a poll limit,
// not a sleep.
const callTimeout = 60 * time.Second

// makeCall queues one call through the MCP go-sdk client with record:true, a
// 19000-rune context (the rendered brief is over 20 KB), constraints and a
// language. It returns the call id.
func makeCall(t *testing.T, sess *mcp.ClientSession, profileID, idemKey string) string {
	t.Helper()
	return makeCallTo(t, sess, profileID, calleeNumber, idemKey, "Confirm the appointment", briefContext)
}

// makeCallTo is makeCall with an explicit destination, objective and context.
// Error scenarios use it to script the Telnyx sim per number; concurrency uses
// a unique objective per call so the sim can tell the calls apart.
func makeCallTo(t *testing.T, sess *mcp.ClientSession, profileID, to, idemKey, objective, callContext string) string {
	t.Helper()
	return makeCallRecord(t, sess, profileID, to, idemKey, objective, callContext, true)
}

// makeCallRecord is makeCallTo with the per-call record flag explicit. The
// API contract makes record a request: it never enables recording unless the
// owner opted in, and omitting it or sending false means no recording.
func makeCallRecord(t *testing.T, sess *mcp.ClientSession, profileID, to, idemKey, objective, callContext string, record bool) string {
	t.Helper()
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "make_call",
		Arguments: map[string]any{
			"profile_id":       profileID,
			"to":               to,
			"language":         "en-US",
			"objective":        objective,
			"context":          callContext,
			"instructions":     briefInstructions,
			"constraints":      []string{"Do not share payment details"},
			"success_criteria": []string{"A table for two is booked"},
			"record":           record,
			"idempotency_key":  idemKey,
		},
	})
	if err != nil {
		t.Fatalf("make_call: %v", err)
	}
	if res.IsError {
		t.Fatalf("make_call returned an error result: %s", toolText(res))
	}
	var out struct {
		CallID string `json:"call_id"`
		Status string `json:"status"`
	}
	mustJSON(t, toolJSON(t, res), &out)
	if out.CallID == "" {
		t.Fatalf("make_call returned no call_id: %s", toolText(res))
	}
	return out.CallID
}

// toolText returns the text content of a tool result for failure messages.
func toolText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// toolJSON returns the structured result, or the text when the SDK sent only
// text content. Both carry the same JSON object for these tools.
func toolJSON(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	return toolText(res)
}

// callTool calls any MCP tool and returns the JSON object it produced.
func callTool(t *testing.T, sess *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("%s returned an error result: %s", name, toolText(res))
	}
	return toolJSON(t, res)
}

// getCallByID reads a call through MCP get_call for any call id.
func getCallByID(t *testing.T, sess *mcp.ClientSession, callID string) callView {
	t.Helper()
	var v callView
	mustJSON(t, callTool(t, sess, "get_call", map[string]any{"call_id": callID}), &v)
	return v
}
