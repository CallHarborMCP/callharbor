package storage

import (
	"context"
	"path/filepath"
	"testing"
)

const hashAttempt = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// openAtVersion17Seeded returns a store at schema 17 with two secrets, an
// api-key profile that references one of them, and a grant. These are the
// shapes an installed system has before 0018 runs. Rows are written at head
// and the schema is rolled back to 17.
func openAtVersion17Seeded(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "m18.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	seedAIGrantUsers(t, s)
	execSeed(t, s,
		`INSERT INTO secrets (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at) VALUES
			('root-tel', 'root', 'tel', 'telnyx_api_key', x'00', x'00', 1, '`+testTime+`'),
			('root-ai', 'root', 'ai', 'ai_api_key', x'00', x'00', 1, '`+testTime+`')`,
		`UPDATE ai_profiles SET api_secret_id = 'root-ai' WHERE id = 'ai-root'`,
	)
	grantAI(t, s, "ai-root", "bob", "root")
	if err := s.MigrateDown(ctx, 17); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 17 {
		t.Fatalf("schema version = %d, want 17", v)
	}
	return s
}

func TestMigration0018UpPreservesSecretsProfilesAndGrants(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion17Seeded(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate to head: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v < 18 {
		t.Fatalf("schema version = %d, want at least 18", v)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM secrets WHERE id IN ('root-tel', 'root-ai')"); n != 2 {
		t.Fatal("seeded secrets lost in rebuild")
	}
	if got := scalarString(t, s, "SELECT api_secret_id FROM ai_profiles WHERE id = 'ai-root'"); got != "root-ai" {
		t.Fatalf("ai profile secret reference = %q", got)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM ai_profile_grants WHERE profile_id = 'ai-root' AND grantee_user_id = 'bob'"); n != 1 {
		t.Fatal("grant lost in migration")
	}
	if got := scalarString(t, s, "SELECT credential_source || '/' || model_source FROM ai_profiles WHERE id = 'ai-root'"); got != "api_key/manual" {
		t.Fatalf("existing profile sources = %q, want api_key/manual", got)
	}
	if err := s.IntegrityCheck(ctx); err != nil {
		t.Fatalf("integrity after upgrade: %v", err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'secrets_owner_idx'"); n != 1 {
		t.Fatal("secrets_owner_idx missing after rebuild")
	}
}

func TestMigration0018DownRestoresPriorShapes(t *testing.T) {
	ctx := context.Background()
	s := openAtVersion17Seeded(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	execSeed(t, s, `INSERT INTO secrets (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at)
		VALUES ('root-chatgpt', 'root', 'chatgpt', 'chatgpt_credentials', x'00', x'00', 1, '`+testTime+`')`)
	if err := s.MigrateDown(ctx, 17); err != nil {
		t.Fatalf("MigrateDown to 17: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 17 {
		t.Fatalf("schema version = %d, want 17", v)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM secrets WHERE id = 'root-chatgpt'"); n != 0 {
		t.Fatal("chatgpt_credentials secret survived rollback")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM secrets WHERE id IN ('root-tel', 'root-ai')"); n != 2 {
		t.Fatal("pre-existing secrets lost across rollback")
	}
	for _, tbl := range []string{"chatgpt_connections", "chatgpt_auth_attempts"} {
		if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", tbl); n != 0 {
			t.Fatalf("%s survived rollback", tbl)
		}
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM pragma_table_info('ai_profiles') WHERE name IN ('credential_source', 'model_source')"); n != 0 {
		t.Fatal("0018 profile columns survived rollback")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'secrets_owner_idx'"); n != 1 {
		t.Fatal("secrets_owner_idx missing after rollback")
	}
	if err := s.IntegrityCheck(ctx); err != nil {
		t.Fatalf("integrity after rollback: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate after rollback: %v", err)
	}
}

func TestMigration0018ChecksRejectBadValues(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "m18check.db"))
	seedTenants(t, s)
	ctx := context.Background()
	exec := func(q string, args ...any) error {
		_, err := s.db.ExecContext(ctx, q, args...)
		return err
	}
	rejected := map[string]string{
		"secrets purpose outside set": `INSERT INTO secrets (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at)
			VALUES ('x1', 'alice', 'x', 'bogus', x'00', x'00', 1, '` + testTime + `')`,
		"credential_source bogus":       `UPDATE ai_profiles SET credential_source = 'bogus' WHERE id = 'alice-ai'`,
		"model_source bogus":            `UPDATE ai_profiles SET model_source = 'bogus' WHERE id = 'alice-ai'`,
		"connection bogus status":       `INSERT INTO chatgpt_connections (owner_user_id, status, updated_at) VALUES ('alice', 'bogus', '` + testTime + `')`,
		"connected without secret":      `INSERT INTO chatgpt_connections (owner_user_id, status, access_expires_at, connected_at, updated_at) VALUES ('alice', 'connected', '` + testTime + `', '` + testTime + `', '` + testTime + `')`,
		"attempt state hash short":      `INSERT INTO chatgpt_auth_attempts (state_hash, owner_user_id, nonce, code_verifier, client_id, created_at, expires_at) VALUES ('abc', 'alice', 'n', 'v', 'c', '` + testTime + `', '` + testTime + `')`,
		"pending attempt without nonce": `INSERT INTO chatgpt_auth_attempts (state_hash, owner_user_id, nonce, code_verifier, client_id, created_at, expires_at) VALUES ('` + hashAttempt + `', 'alice', NULL, 'v', 'c', '` + testTime + `', '` + testTime + `')`,
	}
	for name, stmt := range rejected {
		if err := exec(stmt); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := exec(`UPDATE ai_profiles SET credential_source = 'chatgpt', model_source = 'discovered' WHERE id = 'alice-ai'`); err != nil {
		t.Fatalf("valid sources rejected: %v", err)
	}
}
