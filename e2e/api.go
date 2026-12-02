//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"testing"
)

// Session is one logged-in browser-equivalent client against callharbor. It
// keeps the session cookie and the CSRF token that every mutating request
// needs, matching what the web UI does.
type Session struct {
	t        *testing.T
	cfg      Config
	base     string
	client   *http.Client
	csrf     string
	username string
	User     map[string]any
}

// config returns the stack configuration the session was created with.
func (s *Session) config() Config { return s.cfg }

// newSession returns a session with its own cookie jar.
func newSession(t *testing.T, cfg Config) *Session {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.httpClient()
	c.Jar = jar
	return &Session{t: t, cfg: cfg, base: cfg.BaseURL, client: c}
}

// Login posts the credentials and records the CSRF token.
func (s *Session) Login(username, password string) {
	s.t.Helper()
	status, body := s.do(http.MethodPost, "/api/session", "", map[string]any{"username": username, "password": password})
	if status != http.StatusOK {
		s.t.Fatalf("login %s = %d %s", username, status, body)
	}
	var out struct {
		CSRF string         `json:"csrf_token"`
		User map[string]any `json:"user"`
	}
	mustJSON(s.t, body, &out)
	s.csrf, s.User = out.CSRF, out.User
	s.username = username
	if s.csrf == "" {
		s.t.Fatalf("login %s returned no csrf token", username)
	}
}

// Call performs one JSON request. Mutations send the CSRF header.
func (s *Session) Call(method, path string, in any) (int, string) {
	s.t.Helper()
	return s.do(method, path, s.csrf, in)
}

func (s *Session) do(method, path, csrf string, in any) (int, string) {
	s.t.Helper()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			s.t.Fatal(err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, s.base+path, body)
	if err != nil {
		s.t.Fatal(err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" && method != http.MethodGet {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, string(b)
}

// raw performs one request without a body and without the CSRF header. It
// returns the response headers so a test can read a redirect's Location. The
// client never follows redirects, so a 302 is returned as is.
func (s *Session) raw(method, target string) (int, http.Header, string) {
	s.t.Helper()
	req, err := http.NewRequest(method, target, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, resp.Header, string(b)
}

// mustJSON decodes body into v and fails the test on malformed JSON.
func mustJSON(t *testing.T, body string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), v); err != nil {
		t.Fatalf("decode %q: %v", truncate(body), err)
	}
}

// objectID reads a string id field from a JSON object body.
func objectID(t *testing.T, body, field string) string {
	t.Helper()
	var m map[string]any
	mustJSON(t, body, &m)
	id, _ := m[field].(string)
	if id == "" {
		t.Fatalf("no %s in %q", field, truncate(body))
	}
	return id
}

func truncate(s string) string {
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

// expectStatus fails with the body when the status differs.
func expectStatus(t *testing.T, what string, got int, want int, body string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %d, want %d: %s", what, got, want, truncate(body))
	}
}
