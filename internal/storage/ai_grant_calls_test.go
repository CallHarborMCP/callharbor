package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

var testWhenTime = time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)

// grantedCallFixture seeds root (admin, owns ai-root), bob (granted ai-root and
// owns a telephony profile) and carol (no grant, owns her own telephony profile).
func grantedCallFixture(t *testing.T) *Store {
	t.Helper()
	s := openMigrated(t, filepath.Join(t.TempDir(), "granted-call.db"))
	execSeed(t, s,
		`INSERT INTO users (id, username, role, password_hash, created_at, updated_at) VALUES
			('root', 'root', 'admin', 'hash', '`+testTime+`', '`+testTime+`'),
			('bob', 'bob', 'user', 'hash', '`+testTime+`', '`+testTime+`'),
			('carol', 'carol', 'user', 'hash', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO secrets (id, owner_user_id, name, purpose, ciphertext, nonce, key_version, created_at) VALUES
			('root-ai-key', 'root', 'ai', 'ai_api_key', x'00', x'00', 1, '`+testTime+`'),
			('bob-key', 'bob', 'key', 'telnyx_api_key', x'00', x'00', 1, '`+testTime+`'),
			('carol-key', 'carol', 'key', 'telnyx_api_key', x'00', x'00', 1, '`+testTime+`')`,
		`INSERT INTO telephony_profiles (id, owner_user_id, name, provider, caller_number, api_secret_id, created_at, updated_at) VALUES
			('bob-tel', 'bob', 'main', 'telnyx', '+14155550200', 'bob-key', '`+testTime+`', '`+testTime+`'),
			('carol-tel', 'carol', 'main', 'telnyx', '+14155550300', 'carol-key', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, api_secret_id, created_at, updated_at) VALUES
			('ai-root', 'root', 'shared', 'live_ws', 'https://ai.example.test', 'm', 'v', 'root-ai-key', '`+testTime+`', '`+testTime+`')`,
	)
	if err := s.UpsertAIProfileGrant(context.Background(), AIProfileGrant{
		ProfileID: "ai-root", GranteeUserID: "bob", GrantedByUserID: "root", CreatedAt: testTime,
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestGranteeCallInsertsAndLoadsOutcomeFacts: a call a grantee places on a
// shared profile is accepted by the access trigger, the outcome facts join on
// the shared profile's protocol, and the detail read returns the shared id.
func TestGranteeCallInsertsAndLoadsOutcomeFacts(t *testing.T) {
	ctx := context.Background()
	s := grantedCallFixture(t)
	if err := s.InsertCall(ctx, CallInsert{
		ID: "bob-shared-call", OwnerUserID: "bob", TelephonyProfileID: "bob-tel", AIProfileID: "ai-root",
		IdempotencyKey: "bob-1", ToNumber: "+14155550111", MaxDurationSeconds: 300,
		BriefJSON: "{}", BriefSHA256: "0000000000000000000000000000000000000000000000000000000000000000", BriefVersion: 1,
		CreatedAt: testWhenTime,
		Limits:    CallLimits{OwnerMaxConcurrent: 5, GlobalMaxConcurrent: 50, OwnerMaxPerHour: 50},
	}); err != nil {
		t.Fatalf("grantee call insert: %v", err)
	}
	facts, err := s.LoadOutcomeFacts(ctx, "bob-shared-call")
	if err != nil {
		t.Fatalf("LoadOutcomeFacts for a granted call: %v", err)
	}
	if facts.Protocol != "live_ws" {
		t.Fatalf("protocol = %q, want the shared profile's live_ws", facts.Protocol)
	}
	got, err := s.GetCall(ctx, "bob", "bob-shared-call")
	if err != nil {
		t.Fatal(err)
	}
	if got.AIProfileID != "ai-root" {
		t.Fatalf("detail ai_profile_id = %q, want ai-root", got.AIProfileID)
	}
}

// TestUngrantedCallOnSharedProfileRefused: carol owns a valid telephony profile
// and has no grant on ai-root, so only the AI access trigger can refuse the
// insert. The call must not be stored.
func TestUngrantedCallOnSharedProfileRefused(t *testing.T) {
	ctx := context.Background()
	s := grantedCallFixture(t)
	err := s.InsertCall(ctx, CallInsert{
		ID: "carol-call", OwnerUserID: "carol", TelephonyProfileID: "carol-tel", AIProfileID: "ai-root",
		IdempotencyKey: "carol-1", ToNumber: "+14155550111", MaxDurationSeconds: 300,
		BriefJSON: "{}", BriefSHA256: "0000000000000000000000000000000000000000000000000000000000000000", BriefVersion: 1,
		CreatedAt: testWhenTime,
		Limits:    CallLimits{OwnerMaxConcurrent: 5, GlobalMaxConcurrent: 50, OwnerMaxPerHour: 50},
	})
	if err == nil {
		t.Fatal("ungranted call stored against a shared profile")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM calls WHERE id = 'carol-call'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("carol-call rows = %d, want 0", n)
	}
}
