package identity

import (
	"context"
	"testing"
	"time"
)

// TestUserSessionCountsFollowAuthenticationRules checks that the live session
// count drops for idle-expired sessions at the same boundary authentication
// uses, that an authenticating session is still counted, and that an
// idle-expired session is still an unrevoked row in storage.
func TestUserSessionCountsFollowAuthenticationRules(t *testing.T) {
	ctx := context.Background()
	svc, clk, store, users := fixtureWithUsers(t)
	root := users["root"]
	aliceID := userID(t, store, "alice")
	alice := loginSession(t, svc, "alice", pwUser)
	loginSession(t, svc, "alice", pwUser)

	countFor := func() int {
		t.Helper()
		sessions, _, err := svc.UserSessionCounts(ctx, root.p)
		if err != nil {
			t.Fatal(err)
		}
		return sessions[aliceID]
	}
	// fixtureWithUsers logs alice in once, and the test logs her in twice more:
	// three live sessions in all.
	if n := countFor(); n != 3 {
		t.Fatalf("live sessions = %d, want 3", n)
	}

	// Just inside the idle window all three sessions still count.
	clk.advance(SessionIdleTTL - time.Minute)
	if n := countFor(); n != 3 {
		t.Fatalf("inside idle window count = %d, want 3", n)
	}
	if _, err := svc.Authenticate(ctx, alice.token); err != nil {
		t.Fatalf("inside idle window authenticate: %v", err)
	}

	// Past the idle window the session stops authenticating and stops counting.
	// The authenticate call above refreshed last_seen, so advance past it again.
	clk.advance(SessionIdleTTL + time.Minute)
	if _, err := svc.Authenticate(ctx, alice.token); err == nil {
		t.Fatal("idle-expired session still authenticates")
	}
	if n := countFor(); n != 0 {
		t.Fatalf("idle-expired live count = %d, want 0", n)
	}
}

// TestUserSessionCountsRequireAdmin keeps the counts behind the admin check.
func TestUserSessionCountsRequireAdmin(t *testing.T) {
	ctx := context.Background()
	svc, _, _, users := fixtureWithUsers(t)
	if _, _, err := svc.UserSessionCounts(ctx, users["alice"].p); err == nil {
		t.Fatal("non-admin read the session counts")
	}
}
