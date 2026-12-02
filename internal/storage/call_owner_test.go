package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// TestCallOwnerResolvesTheOwnerOfAnyCall backs the administrator content owner
// lookup. It is not owner-scoped on purpose: it returns the owner of a call so an
// administrator read can name that owner. A missing call is ErrCallNotFound, which
// the service maps to not_found.
func TestCallOwnerResolvesTheOwnerOfAnyCall(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedTenants(t, s)
	ctx := context.Background()

	owner, err := s.CallOwner(ctx, "alice-call")
	if err != nil {
		t.Fatalf("CallOwner(alice-call): %v", err)
	}
	if owner != "alice" {
		t.Fatalf("owner = %q, want alice", owner)
	}

	if _, err := s.CallOwner(ctx, "no-such-call"); !errors.Is(err, ErrCallNotFound) {
		t.Fatalf("missing call err = %v, want ErrCallNotFound", err)
	}
}

// TestGetUserByIDMissingIsErrNotFound backs the administrator user target
// lookup: a user that does not exist must be ErrNotFound, which the service maps
// to a not_found refusal with no target written.
func TestGetUserByIDMissingIsErrNotFound(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedProfiles(t, s)
	ctx := context.Background()

	u, err := s.GetUserByID(ctx, "alice")
	if err != nil || u.ID != "alice" {
		t.Fatalf("GetUserByID(alice) = %+v, %v", u, err)
	}
	if _, err := s.GetUserByID(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user err = %v, want ErrNotFound", err)
	}
}
