package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// openEmptyMigrated returns a store migrated to head with no users, the state
// of a fresh installation before setup runs.
func openEmptyMigrated(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "m16.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

// endpointAccessValue returns the stored ai_private_endpoint_access value, or
// "" when no row exists.
func endpointAccessValue(t *testing.T, s *Store) string {
	t.Helper()
	var v string
	err := s.db.QueryRowContext(context.Background(), `SELECT value FROM settings WHERE key = ?`,
		AIPrivateEndpointAccessKey).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMigration0016StoresAllUsersForInstallationWithUsers(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion14(t) // seedTenants creates alice and bob before the upgrade
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate to head: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v < 16 {
		t.Fatalf("schema version = %d, want at least 16", v)
	}
	if got := endpointAccessValue(t, s); got != AIPrivateAccessAllUsers {
		t.Fatalf("access after upgrade with users = %q, want %q", got, AIPrivateAccessAllUsers)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM settings WHERE key = ? AND updated_at <> ''", AIPrivateEndpointAccessKey); n != 1 {
		t.Fatalf("access rows with a timestamp = %d, want 1", n)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM settings WHERE key = ?", AIPrivateEndpointUpdatedByKey); n != 0 {
		t.Fatalf("updated_by rows after migration = %d, want 0: no administrator changed the setting", n)
	}
}

func TestMigration0016StoresAdministratorsForEmptyInstallation(t *testing.T) {
	s := openEmptyMigrated(t)
	if got := endpointAccessValue(t, s); got != AIPrivateAccessAdministrators {
		t.Fatalf("access on empty installation = %q, want %q", got, AIPrivateAccessAdministrators)
	}
	pol, err := s.GetAIEndpointPolicy(context.Background())
	if err != nil || pol.Access != AIPrivateAccessAdministrators {
		t.Fatalf("policy = %+v, %v", pol, err)
	}
}

func TestMigration0016DownRemovesDefaultAndCompanionRows(t *testing.T) {
	ctx := context.Background()
	s := openEmptyMigrated(t)
	// A companion row with no users is inserted directly, since the audited
	// setter needs an actor. The down migration must remove it too.
	execSeed(t, s, `INSERT INTO settings (key, value, updated_at) VALUES
		('ai_private_endpoint_access.updated_by', 'root', '`+testTime+`')`)
	if err := s.MigrateDown(ctx, 15); err != nil {
		t.Fatalf("MigrateDown to 15: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 15 {
		t.Fatalf("schema version = %d, want 15", v)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM settings WHERE key IN (?, ?)", AIPrivateEndpointAccessKey, AIPrivateEndpointUpdatedByKey); n != 0 {
		t.Fatalf("endpoint setting rows after rollback = %d, want 0", n)
	}
}

func TestAIEndpointPolicyFallsBackToAdministratorsWithoutRow(t *testing.T) {
	ctx := context.Background()
	s := openEmptyMigrated(t)
	execSeed(t, s, `DELETE FROM settings WHERE key = 'ai_private_endpoint_access'`)
	pol, err := s.GetAIEndpointPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pol.Access != AIPrivateAccessAdministrators {
		t.Fatalf("fallback access = %q, want %q", pol.Access, AIPrivateAccessAdministrators)
	}
	if pol.UpdatedAt != "" || pol.UpdatedBy != "" {
		t.Fatalf("fallback carries stored metadata: %+v", pol)
	}
}
