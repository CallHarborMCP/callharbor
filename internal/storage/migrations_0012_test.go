package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

const o12Hash = "0000000000000000000000000000000000000000000000000000000000000000"

// o12Insert inserts one oidc_login_states row with the given purpose and link
// columns. Each call gets a distinct state_hash, so a failure can only come
// from a CHECK constraint, never from the primary key.
func o12Insert(s *Store, purpose string, linkUser, linkSession any) error {
	o12Seq++
	stateHash := fmt.Sprintf("%064d", o12Seq)
	_, err := s.db.ExecContext(context.Background(),
		`INSERT INTO oidc_login_states (state_hash, provider_id, purpose, nonce, code_verifier, return_to,
		   binding_hash, link_user_id, link_session_hash, created_at, expires_at)
		 VALUES (?, 'corp', ?, ?, ?, '/', ?, ?, ?, ?, ?)`,
		stateHash, purpose, strings.Repeat("n", 32), strings.Repeat("v", 43), o12Hash,
		linkUser, linkSession, testTime, testTime)
	return err
}

var o12Seq int

func TestMigration0012CreatesOIDCLoginStates(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "m12.db"))
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'oidc_login_states'"); n != 1 {
		t.Fatal("oidc_login_states missing")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'oidc_login_states_expires_idx'"); n != 1 {
		t.Fatal("oidc_login_states_expires_idx missing")
	}
}

func TestMigration0012LoginStateChecks(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "m12check.db"))
	seedTenants(t, s)

	if err := o12Insert(s, "login", nil, nil); err != nil {
		t.Fatalf("valid login state rejected: %v", err)
	}
	if err := o12Insert(s, "link", "alice", o12Hash); err != nil {
		t.Fatalf("valid link state rejected: %v", err)
	}
	if err := o12Insert(s, "link", nil, o12Hash); err == nil {
		t.Fatal("link without user accepted")
	}
	if err := o12Insert(s, "login", "alice", nil); err == nil {
		t.Fatal("login with link user accepted")
	}
	if err := o12Insert(s, "bogus", nil, nil); err == nil {
		t.Fatal("unknown purpose accepted")
	}
}

func TestMigration0012RollbackRestoresPriorSchema(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "m12down.db"))
	if err := s.MigrateDown(ctx, 11); err != nil {
		t.Fatalf("rollback 0012: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 11 {
		t.Fatalf("schema after rollback = %d, want 11", v)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE name = 'oidc_login_states'"); n != 0 {
		t.Fatal("oidc_login_states survived rollback")
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE name = 'oidc_login_states'"); n != 1 {
		t.Fatal("oidc_login_states missing after re-migrate")
	}
}
