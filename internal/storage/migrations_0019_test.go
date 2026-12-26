package storage

import (
	"context"
	"errors"
	"testing"
)

// otherSecretsQuery reads every column of the secrets that 0019 must keep.
const otherSecretsQuery = `SELECT group_concat(row, char(10)) FROM (SELECT id || '|' || owner_user_id || '|' || name || '|' || purpose || '|' || hex(ciphertext) || '|' || hex(nonce) || '|' || key_version || '|' || created_at || '|' || COALESCE(rotated_at, 'NULL') AS row FROM secrets WHERE purpose <> 'chatgpt_credentials' ORDER BY id)`

// seedMixedAt18 builds the installed state 0019 must handle. It has one
// ChatGPT-credentialed profile and one API-key profile. Each has its own
// dependents: a verified connection, a grant, an installation default, a call
// and an audit row. The rows are written at schema 18.
func seedMixedAt18(t *testing.T) *Store {
	t.Helper()
	s := openAt18(t, "m19.db")
	seedAIGrantUsers(t, s)
	execSeed(t, s,
		// alice's Telnyx key and telephony profile, which the call row needs.
		`INSERT INTO secrets (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at) VALUES
			('alice-key', 'alice', 'key', 'telnyx_api_key', x'00', x'00', 1, '`+testTime+`'),
			('bob-ai', 'bob', 'ai', 'ai_api_key', x'0c0d', x'02', 1, '`+testTime+`'),
			('alice-cred', 'alice', 'cred', 'chatgpt_credentials', x'0e0f', x'03', 1, '`+testTime+`')`,
		`INSERT INTO telephony_profiles (id, owner_user_id, name, provider, caller_number, api_secret_id, created_at, updated_at)
			VALUES ('alice-tel', 'alice', 'main', 'telnyx', '+14155550100', 'alice-key', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO chatgpt_connections (owner_user_id, client_id, subject, email, status, credentials_secret_id, scopes, access_expires_at, connected_at, updated_at)
			VALUES ('alice', 'cid', 'sub-alice', 'alice@example.test', 'connected', 'alice-cred', 'plan', '`+testTime+`', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO chatgpt_auth_attempts (state_hash, owner_user_id, nonce, code_verifier, client_id, created_at, expires_at, consumed_at)
			VALUES ('`+hashAttempt+`', 'alice', NULL, NULL, 'cid', '`+testTime+`', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO chatgpt_auth_attempts (state_hash, owner_user_id, nonce, code_verifier, client_id, created_at, expires_at)
			VALUES ('bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 'alice', 'nonce-nonce-nonce-nonce-nonce-nonce-1', 'verifier-verifier-verifier-verifier-verifier', 'cid', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO settings (key, value, updated_at) VALUES ('chatgpt.ext_agent_host_id', 'urn:uuid:11111111-1111-4111-8111-111111111111', '`+testTime+`')`,
	)
	// alice's ChatGPT profile is her default and has a verified connectivity
	// result. The row is written at schema 18, where the source columns exist.
	execSeed(t, s,
		`INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, instructions, headers_json, api_secret_id, created_at, updated_at, is_default, connectivity_status, connectivity_reason, connectivity_checked_at, handshake_timeout_seconds, api_key_owned, credential_source, model_source)
			VALUES ('alice-chatgpt', 'alice', 'gpt', 'live_ws', 'https://chatgpt.example.test/live', 'gpt-live', 'alloy', 'be brief', '{"X-Trace":"1"}', NULL, '`+testTime+`', '`+testTime+`', 1, 'verified', 'ok', '`+testTime+`', 12, 0, 'chatgpt', 'discovered')`,
		// bob's API-key profile is his default, verified, shared by a grant and
		// set as the installation default.
		`INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, api_secret_id, created_at, updated_at, is_default, connectivity_status, connectivity_reason, connectivity_checked_at, handshake_timeout_seconds, api_key_owned, credential_source, model_source)
			VALUES ('bob-ai-profile', 'bob', 'key', 'realtime_ws', 'https://ai.example.test/rt', 'm', 'v', 'bob-ai', '`+testTime+`', '`+testTime+`', 1, 'verified', '', '`+testTime+`', 10, 0, 'api_key', 'manual')`,
		`UPDATE ai_profiles SET is_default = 0 WHERE id = 'ai-root'`,
		`UPDATE secrets SET key_version = 3, rotated_at = '`+testTime+`' WHERE id = 'bob-ai'`,
		`INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at)
			VALUES ('alice-call', 'alice', 'alice-tel', 'alice-chatgpt', 'k-mixed', '+14155550111', 'queued', 300, '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO audit_events (occurred_at, actor_user_id, actor_role, target_user_id, action, resource_type, resource_id, outcome, detail_json)
			VALUES ('`+testTime+`', 'alice', 'user', 'alice', 'chatgpt.connect', 'chatgpt_connection', 'alice', 'success', '{}')`,
	)
	grantAI(t, s, "bob-ai-profile", "alice", "bob")
	execSeed(t, s, `INSERT INTO settings (key, value, updated_at) VALUES ('`+AIProfileInstallationDefaultKey+`', 'bob-ai-profile', '`+testTime+`')`)
	return s
}

func TestMigration0019UpgradesMixedProfilesAndRemovesChatGPT(t *testing.T) {
	ctx := context.Background()
	s := seedMixedAt18(t)
	before := map[string]string{
		"install default": scalarString(t, s, "SELECT value FROM settings WHERE key = ?", AIProfileInstallationDefaultKey),
		"audit count":     scalarString(t, s, "SELECT COUNT(*) FROM audit_events"),
		"other secrets":   scalarString(t, s, otherSecretsQuery),
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate to head: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 19 {
		t.Fatalf("schema version = %d, want 19", v)
	}

	// ChatGPT tables, the host id setting, the credential secret, and the
	// profile source columns are gone.
	for _, tbl := range []string{"chatgpt_connections", "chatgpt_auth_attempts"} {
		if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", tbl); n != 0 {
			t.Fatalf("%s survived the upgrade", tbl)
		}
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM settings WHERE key = 'chatgpt.ext_agent_host_id'"); n != 0 {
		t.Fatal("chatgpt host id setting survived")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM secrets WHERE purpose = 'chatgpt_credentials' OR id = 'alice-cred'"); n != 0 {
		t.Fatal("chatgpt credential secret survived")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM pragma_table_info('ai_profiles') WHERE name IN ('credential_source', 'model_source')"); n != 0 {
		t.Fatal("source columns survived the upgrade")
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'secrets_owner_idx'"); n != 1 {
		t.Fatal("secrets_owner_idx missing after rebuild")
	}

	// The legacy profile keeps its fields and default flag, and loses its key
	// and connectivity result.
	legacy := scalarString(t, s, `SELECT name || '|' || protocol || '|' || endpoint_url || '|' || model || '|' || voice || '|' || instructions || '|' || headers_json || '|' || handshake_timeout_seconds || '|' || is_default || '|' || updated_at FROM ai_profiles WHERE id = 'alice-chatgpt'`)
	if want := "gpt|live_ws|https://chatgpt.example.test/live|gpt-live|alloy|be brief|{\"X-Trace\":\"1\"}|12|1|" + testTime; legacy != want {
		t.Fatalf("legacy profile fields = %q, want %q", legacy, want)
	}
	if got := scalarString(t, s, "SELECT COALESCE(api_secret_id, 'NULL') || '/' || api_key_owned || '/' || connectivity_status || '/' || connectivity_reason || '/' || COALESCE(connectivity_checked_at, 'NULL') FROM ai_profiles WHERE id = 'alice-chatgpt'"); got != "NULL/0/unknown//NULL" {
		t.Fatalf("legacy key and connectivity = %q, want NULL/0/unknown//NULL", got)
	}

	// The API-key profile keeps its key reference, status, grant and default.
	if got := scalarString(t, s, "SELECT api_secret_id || '/' || connectivity_status || '/' || is_default FROM ai_profiles WHERE id = 'bob-ai-profile'"); got != "bob-ai/verified/1" {
		t.Fatalf("api-key profile = %q, want bob-ai/verified/1", got)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM ai_profile_grants WHERE profile_id = 'bob-ai-profile' AND grantee_user_id = 'alice'"); n != 1 {
		t.Fatal("grant on api-key profile lost")
	}
	if got := scalarString(t, s, "SELECT value FROM settings WHERE key = ?", AIProfileInstallationDefaultKey); got != before["install default"] {
		t.Fatalf("installation default = %q, want %q", got, before["install default"])
	}

	// Call history, audit rows and every column of the other secrets are unchanged.
	if got := scalarString(t, s, otherSecretsQuery); got != before["other secrets"] {
		t.Fatalf("other secrets = %q, want %q", got, before["other secrets"])
	}
	if got := scalarString(t, s, "SELECT ai_profile_id FROM calls WHERE id = 'alice-call'"); got != "alice-chatgpt" {
		t.Fatalf("call ai profile = %q, want alice-chatgpt", got)
	}
	if got := scalarString(t, s, "SELECT COUNT(*) FROM audit_events"); got != before["audit count"] {
		t.Fatalf("audit rows changed: %q, want %q", got, before["audit count"])
	}
	if got := scalarString(t, s, "SELECT hex(ciphertext) || '/' || hex(nonce) FROM secrets WHERE id = 'bob-ai'"); got != "0C0D/02" {
		t.Fatalf("unrelated secret = %q, want 0C0D/02", got)
	}
	if got := scalarString(t, s, "SELECT hex(ciphertext) || '/' || hex(nonce) FROM secrets WHERE id = 'alice-key'"); got != "00/00" {
		t.Fatalf("telnyx secret = %q, want 00/00", got)
	}

	// The narrowed purpose CHECK rejects the removed purpose.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO secrets (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at)
		VALUES ('x-cred', 'alice', 'x', 'chatgpt_credentials', x'00', x'00', 1, '`+testTime+`')`); err == nil {
		t.Fatal("chatgpt_credentials purpose accepted after upgrade")
	}
	if err := s.IntegrityCheck(ctx); err != nil {
		t.Fatalf("integrity after upgrade: %v", err)
	}
}

func TestMigration0019DownAndUpAgain(t *testing.T) {
	ctx := context.Background()
	s := seedMixedAt18(t)
	otherSecrets := scalarString(t, s, otherSecretsQuery)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate to head: %v", err)
	}
	if err := s.MigrateDown(ctx, 18); err != nil {
		t.Fatalf("MigrateDown to 18: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 18 {
		t.Fatalf("schema version = %d, want 18", v)
	}
	// The 0018 shapes are back. The legacy profile is keyless and takes the
	// column defaults. No credential is restored.
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('chatgpt_connections', 'chatgpt_auth_attempts')"); n != 2 {
		t.Fatal("0018 ChatGPT tables not restored")
	}
	if got := scalarString(t, s, "SELECT credential_source || '/' || model_source FROM ai_profiles WHERE id = 'alice-chatgpt'"); got != "api_key/manual" {
		t.Fatalf("legacy profile sources after rollback = %q, want api_key/manual", got)
	}
	if got := scalarString(t, s, "SELECT COALESCE(api_secret_id, 'NULL') FROM ai_profiles WHERE id = 'alice-chatgpt'"); got != "NULL" {
		t.Fatalf("legacy profile key after rollback = %q, want NULL", got)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM secrets WHERE id = 'alice-cred'"); n != 0 {
		t.Fatal("chatgpt credential restored by rollback")
	}
	if got := scalarString(t, s, otherSecretsQuery); got != otherSecrets {
		t.Fatalf("other secrets after rollback = %q, want %q", got, otherSecrets)
	}
	if err := s.IntegrityCheck(ctx); err != nil {
		t.Fatalf("integrity after rollback: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("re-migrate after rollback: %v", err)
	}
	if v, _ := s.SchemaVersion(ctx); v != 19 {
		t.Fatalf("schema version after re-migrate = %d, want 19", v)
	}
}

// TestAIProfileHasKeyReportsPresenceOnly: the dial-time key read reports only
// whether a key is referenced. A missing profile returns ErrNotFound, never a
// key value.
func TestAIProfileHasKeyReportsPresenceOnly(t *testing.T) {
	ctx := context.Background()
	s := seedMixedAt18(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if has, err := s.AIProfileHasKey(ctx, "bob-ai-profile"); err != nil || !has {
		t.Fatalf("keyed profile = %v %v, want true", has, err)
	}
	if has, err := s.AIProfileHasKey(ctx, "alice-chatgpt"); err != nil || has {
		t.Fatalf("keyless legacy profile = %v %v, want false", has, err)
	}
	if _, err := s.AIProfileHasKey(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing profile err = %v, want ErrNotFound", err)
	}
}
