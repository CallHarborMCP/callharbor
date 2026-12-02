package storage

import (
	"context"
	"path/filepath"
	"testing"
)

// TestListAIProfileGrantsReturnsOnlyThatProfilesGrantsInOrder proves the grant
// listing that the admin sharing view reads. Grants are ordered by creation
// time, then grantee, and a profile with no grants reads as an empty list.
func TestListAIProfileGrantsReturnsOnlyThatProfilesGrantsInOrder(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "grants.db"))
	seedProfiles(t, s)
	execSeed(t, s,
		`INSERT INTO users (id, username, role, password_hash, created_at, updated_at) VALUES
			('carol', 'carol', 'user', 'hash', '`+testTime+`', '`+testTime+`'),
			('dave', 'dave', 'user', 'hash', '`+testTime+`', '`+testTime+`')`,
		// alice-ai is granted to dave first, then to bob and carol at the same
		// instant. Ties break by grantee id, so bob precedes carol.
		`INSERT INTO ai_profile_grants (profile_id, grantee_user_id, granted_by_user_id, created_at) VALUES
			('alice-ai', 'dave', 'alice', '2026-11-23T10:00:00.000Z'),
			('alice-ai', 'carol', 'alice', '2026-11-23T10:05:00.000Z'),
			('alice-ai', 'bob', 'alice', '2026-11-23T10:05:00.000Z')`,
		// A grant on another profile must not leak into alice-ai's list.
		`INSERT INTO ai_profile_grants (profile_id, grantee_user_id, granted_by_user_id, created_at) VALUES
			('bob-ai', 'alice', 'bob', '2026-11-23T10:01:00.000Z')`,
	)

	got, err := s.ListAIProfileGrants(ctx, "alice-ai")
	if err != nil {
		t.Fatalf("ListAIProfileGrants: %v", err)
	}
	wantGrantees := []string{"dave", "bob", "carol"}
	if len(got) != len(wantGrantees) {
		t.Fatalf("grants = %+v, want grantees %v", got, wantGrantees)
	}
	for i, g := range got {
		if g.ProfileID != "alice-ai" || g.GranteeUserID != wantGrantees[i] || g.GrantedByUserID != "alice" {
			t.Fatalf("grant %d = %+v, want alice-ai to %s by alice", i, g, wantGrantees[i])
		}
	}
	if got[0].CreatedAt != "2026-11-23T10:00:00.000Z" {
		t.Fatalf("first grant created_at = %q", got[0].CreatedAt)
	}

	none, err := s.ListAIProfileGrants(ctx, "no-such-profile")
	if err != nil {
		t.Fatalf("ListAIProfileGrants(unknown): %v", err)
	}
	if none == nil || len(none) != 0 {
		t.Fatalf("grants for unknown profile = %#v, want empty non-nil slice", none)
	}
}
