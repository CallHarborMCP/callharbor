package identity

import (
	"context"
	"errors"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// A password-less (OIDC-only) account must never sign in with a password, and
// in particular not with the public constant behind the timing-equalizer hash.
func TestPasswordLessAccountCannotPasswordLogin(t *testing.T) {
	svc, _, store := newFixture(t)
	ctx := context.Background()
	now := ts(svc.now())
	u := storage.User{
		ID: "usr_oidc_only", Username: "carol", Role: RoleUser, Active: true,
		CreatedAt: now, UpdatedAt: now, RecordingRetentionDays: 30, TranscriptRetentionDays: 90,
		OIDCIssuer: "https://idp.example.com", OIDCSubject: "sub-carol",
	}
	if err := store.CreateUser(ctx, u, storage.AuditEvent{OccurredAt: now, Action: "test", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	for _, pw := range []string{"callharbor-timing-equalizer", "", "anything at all"} {
		if _, err := svc.Login(ctx, "carol", pw, "203.0.113.9"); !errors.Is(err, ErrInvalidLogin) {
			t.Fatalf("password %q for OIDC-only account = %v, want ErrInvalidLogin", pw, err)
		}
	}
}

func TestSanitizeReturnTo(t *testing.T) {
	cases := map[string]string{
		"/":                    "/",
		"/calls/abc?x=1":       "/calls/abc?x=1",
		"":                     "/",
		"//evil.example":       "/",
		"/\\evil.example":      "/",
		"https://evil.example": "/",
		"javascript:alert(1)":  "/",
		"relative/path":        "/",
		"/ok\r\nSet-Cookie: x": "/",
		"/tab\there":           "/",
		"/" + repeat("a", 600): "/",
	}
	for in, want := range cases {
		if got := SanitizeReturnTo(in); got != want {
			t.Errorf("SanitizeReturnTo(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeUsername(t *testing.T) {
	cases := map[string]string{
		"Alice Smith": "Alice-Smith",
		"..bob..":     "bob",
		"!!!":         "",
		"carol@corp":  "carol-corp",
	}
	for in, want := range cases {
		if got := sanitizeUsername(in); got != want {
			t.Errorf("sanitizeUsername(%q) = %q, want %q", in, got, want)
		}
	}
	if got := sanitizeUsername(repeat("x", 200)); len(got) > 48 {
		t.Errorf("username not bounded: %d", len(got))
	}
}

func repeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for i := 0; i < n; i++ {
		out = append(out, s...)
	}
	return string(out)
}
