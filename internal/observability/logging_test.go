package observability

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLoggerRedactsSensitiveAttributes(t *testing.T) {
	const secretValue = "sk-live-super-secret-value"
	var buf bytes.Buffer
	logger := NewLogger(&buf, slog.LevelDebug)

	logger.Info("provider configured",
		"api_key", secretValue,
		"Authorization", "Bearer "+secretValue,
		"session_id", secretValue,
		"refresh_token", secretValue,
		"db_password", secretValue,
		"client_secret", secretValue,
		"cookie", secretValue,
		"private_key", secretValue,
		"provider", "telnyx",
	)

	out := buf.String()
	if strings.Contains(out, secretValue) {
		t.Fatalf("log output leaked secret: %s", out)
	}

	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("log line is not JSON: %v: %s", err, out)
	}
	if record["api_key"] != redacted {
		t.Errorf("api_key = %v, want %s", record["api_key"], redacted)
	}
	if record["provider"] != "telnyx" {
		t.Errorf("provider = %v, want telnyx (non-sensitive values must survive)", record["provider"])
	}
}

func TestLoggerEmitsStructuredJSONAtConfiguredLevel(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, slog.LevelWarn)

	logger.Info("suppressed")
	logger.Warn("kept", "component", "server")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1: %q", len(lines), buf.String())
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if record["msg"] != "kept" || record["level"] != "WARN" || record["component"] != "server" {
		t.Errorf("unexpected record: %v", record)
	}
}

func TestAccessLogKeepsFirstStatusWrittenBeforeBody(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, slog.LevelInfo)
	handler := AccessLog(logger, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("body"))
		w.WriteHeader(http.StatusTeapot)
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	var record map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &record); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if record["status"] != float64(http.StatusOK) {
		t.Errorf("status = %v, want 200 implicit from body write", record["status"])
	}
	if rec.Body.String() != "body" {
		t.Errorf("body = %q, want body", rec.Body.String())
	}
}

// TestAccessLogOmitsReasonOnAdminContentRoute: admin content reads carry the
// access reason in the query string. A matched route logs its pattern only, so
// the reason, the call id and the query never reach the access log.
func TestAccessLogOmitsReasonOnAdminContentRoute(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, slog.LevelInfo)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/admin/calls/{call_id}/recording/audio", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusPartialContent)
	})
	handler := AccessLog(logger, mux)

	// The reason is sent as the query parameter the admin route reads.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/calls/call_7Q2K9/recording/audio?reason=Support+ticket+4411+for+jane%40example.com", nil)
	handler.ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	for _, leaked := range []string{"Support", "4411", "jane", "example.com", "call_7Q2K9", "reason="} {
		if strings.Contains(out, leaked) {
			t.Fatalf("access log leaked %q: %s", leaked, out)
		}
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &record); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if record["path"] != "GET /api/v1/admin/calls/{call_id}/recording/audio" {
		t.Errorf("path = %v, want the route pattern", record["path"])
	}
}

func TestAccessLogRecordsStatusWithoutQueryString(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, slog.LevelInfo)
	handler := AccessLog(logger, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	req := httptest.NewRequest(http.MethodGet, "/some/path?token=supersecret", nil)
	handler.ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	if strings.Contains(out, "supersecret") {
		t.Fatalf("access log leaked query string: %s", out)
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &record); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	// The request did not match a route pattern, so the path is the fixed label.
	// The raw path is never logged: a media stream token lives in it (B1).
	if record["status"] != float64(http.StatusTeapot) || record["path"] != "unmatched" {
		t.Errorf("unexpected access record: %v", record)
	}
	if strings.Contains(out, "/some/path") {
		t.Fatalf("access log leaked the raw path: %s", out)
	}
}
