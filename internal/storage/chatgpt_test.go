package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

const (
	attemptHashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	attemptHashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	attemptHashC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	attemptHashD = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	attemptHashE = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	attemptHashF = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	attemptHashG = "1111111111111111111111111111111111111111111111111111111111111111"
	attemptHashH = "2222222222222222222222222222222222222222222222222222222222222222"
	attemptHashI = "3333333333333333333333333333333333333333333333333333333333333333"
)

const (
	tNow     = "2026-12-18T10:00:00.000Z"
	tLater   = "2026-12-18T10:05:00.000Z"
	tExpiry  = "2026-12-18T10:10:00.000Z"
	tAfter   = "2026-12-18T10:11:00.000Z"
	nonce32  = "nonce-nonce-nonce-nonce-nonce-12"
	verifier = "verifier-verifier-verifier-verifier-verifier-verifier-ab"
)

// seedChatGPTSecret inserts a chatgpt_credentials secret for owner.
func seedChatGPTSecret(t *testing.T, s *Store, id, owner string) {
	t.Helper()
	if err := s.InsertSecret(context.Background(), Secret{
		ID: id, OwnerUserID: owner, Name: "chatgpt-" + id, Purpose: "chatgpt_credentials",
		Ciphertext: []byte{1}, Nonce: make([]byte, 12), KeyVersion: 1, CreatedAt: testTime,
	}); err != nil {
		t.Fatal(err)
	}
}

func attempt(hash, owner, expires string) ChatGPTAuthAttempt {
	return ChatGPTAuthAttempt{
		StateHash: hash, OwnerUserID: owner, Nonce: nonce32, CodeVerifier: verifier,
		ClientID: "dynamic_agent_client", CreatedAt: tNow, ExpiresAt: expires,
	}
}

func TestChatGPTConnectionUpsertGetAndStatus(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-conn.db"))
	seedTenants(t, s)
	ctx := context.Background()

	if _, err := s.GetChatGPTConnection(ctx, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no connection: err = %v, want ErrNotFound", err)
	}
	seedChatGPTSecret(t, s, "alice-chatgpt", "alice")
	c := ChatGPTConnection{
		OwnerUserID: "alice", ClientID: "oaiapp_1", Subject: "user-sub-1", Email: "a@example.test",
		Status: ChatGPTStatusConnected, CredentialsSecretID: "alice-chatgpt",
		Scopes: "openid profile chatgpt.tokens.use.direct", AccessExpiresAt: tExpiry,
		ConnectedAt: tNow, UpdatedAt: tNow,
	}
	audit := AuditEvent{OccurredAt: tNow, ActorUserID: "alice", ActorRole: "user", TargetUserID: "alice",
		Action: "chatgpt.connect", ResourceType: "chatgpt_connection", Outcome: "success", DetailJSON: "{}"}
	if err := s.UpsertChatGPTConnection(ctx, c, &audit); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err := s.GetChatGPTConnection(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != ChatGPTStatusConnected || got.ClientID != "oaiapp_1" || got.Subject != "user-sub-1" ||
		got.CredentialsSecretID != "alice-chatgpt" || got.AccessExpiresAt != tExpiry {
		t.Fatalf("round trip = %+v", got)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM audit_events WHERE action = 'chatgpt.connect'"); n != 1 {
		t.Fatalf("audit rows = %d, want 1", n)
	}

	if err := s.SetChatGPTConnectionStatus(ctx, "alice", ChatGPTStatusReauthRequired, tLater); err != nil {
		t.Fatalf("status: %v", err)
	}
	got, _ = s.GetChatGPTConnection(ctx, "alice")
	if got.Status != ChatGPTStatusReauthRequired || got.UpdatedAt != tLater {
		t.Fatalf("status change = %+v", got)
	}
	if err := s.SetChatGPTConnectionStatus(ctx, "bob", ChatGPTStatusDisconnected, tLater); !errors.Is(err, ErrNotFound) {
		t.Fatalf("status for user without connection = %v, want ErrNotFound", err)
	}
}

func TestChatGPTConnectionRejectsForeignSecretAndBadStatus(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-conn-fk.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedChatGPTSecret(t, s, "bob-chatgpt", "bob")

	foreign := ChatGPTConnection{OwnerUserID: "alice", Status: ChatGPTStatusConnected,
		CredentialsSecretID: "bob-chatgpt", AccessExpiresAt: tExpiry, ConnectedAt: tNow, UpdatedAt: tNow}
	if err := s.UpsertChatGPTConnection(ctx, foreign, nil); err == nil {
		t.Fatal("connection referencing another owner's secret accepted")
	}
	bad := ChatGPTConnection{OwnerUserID: "alice", Status: "bogus", UpdatedAt: tNow}
	if err := s.UpsertChatGPTConnection(ctx, bad, nil); err == nil {
		t.Fatal("unknown status accepted")
	}
}

func TestChatGPTSecretPurposeNeverBindsAsAIKey(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-bind.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedChatGPTSecret(t, s, "alice-chatgpt", "alice")

	p := aiProfile("bind-ai", "alice", "realtime_ws", "wss://ai.example.test/x")
	p.APISecretID = "alice-chatgpt"
	if err := s.CreateAIProfile(ctx, p); !errors.Is(err, ErrInvalidAIProfile) {
		t.Fatalf("chatgpt secret bound as ai key: err = %v, want ErrInvalidAIProfile", err)
	}
	if err := s.UpdateAIProfile(ctx, AIProfile{ID: "alice-ai", OwnerUserID: "alice", Name: "live",
		Protocol: AIProtocolLive, EndpointURL: "wss://ai.example.test/live", Model: "m", Voice: "v",
		APISecretID: "alice-chatgpt", CreatedAt: testTime, UpdatedAt: tNow}); !errors.Is(err, ErrInvalidAIProfile) {
		t.Fatalf("update binding chatgpt secret: err = %v, want ErrInvalidAIProfile", err)
	}
}

func TestChatGPTAttemptIsSingleUseAndOwnerScoped(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-attempt.db"))
	seedTenants(t, s)
	ctx := context.Background()
	if err := s.CreateChatGPTAuthAttempt(ctx, attempt(attemptHashA, "alice", tExpiry), 5); err != nil {
		t.Fatal(err)
	}

	if _, err := s.ConsumeChatGPTAuthAttempt(ctx, attemptHashA, "bob", tNow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other owner: err = %v, want ErrNotFound", err)
	}
	a, err := s.ConsumeChatGPTAuthAttempt(ctx, attemptHashA, "alice", tNow)
	if err != nil {
		t.Fatalf("owner consume: %v", err)
	}
	if a.Nonce != nonce32 || a.CodeVerifier != verifier || a.ClientID != "dynamic_agent_client" {
		t.Fatalf("consumed attempt = %+v", a)
	}
	if _, err := s.ConsumeChatGPTAuthAttempt(ctx, attemptHashA, "alice", tNow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replay: err = %v, want ErrNotFound", err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM chatgpt_auth_attempts WHERE state_hash = ? AND nonce IS NULL AND code_verifier IS NULL AND consumed_at IS NOT NULL", attemptHashA); n != 1 {
		t.Fatal("consumed attempt still holds nonce or verifier")
	}
}

func TestChatGPTAttemptExpiredAndUnknownLookLikeEachOther(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-expired.db"))
	seedTenants(t, s)
	ctx := context.Background()
	if err := s.CreateChatGPTAuthAttempt(ctx, attempt(attemptHashB, "alice", tExpiry), 5); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeChatGPTAuthAttempt(ctx, attemptHashB, "alice", tAfter); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired: err = %v, want ErrNotFound", err)
	}
	if _, err := s.ConsumeChatGPTAuthAttempt(ctx, attemptHashI, "alice", tNow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: err = %v, want ErrNotFound", err)
	}
}

func TestChatGPTAttemptPerUserLimitAndPurge(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-limit.db"))
	seedTenants(t, s)
	ctx := context.Background()
	hashes := []string{attemptHashA, attemptHashB, attemptHashC, attemptHashD, attemptHashE}
	for _, h := range hashes {
		if err := s.CreateChatGPTAuthAttempt(ctx, attempt(h, "alice", tExpiry), 5); err != nil {
			t.Fatalf("attempt under limit: %v", err)
		}
	}
	if err := s.CreateChatGPTAuthAttempt(ctx, attempt(attemptHashF, "alice", tExpiry), 5); !errors.Is(err, ErrChatGPTAttemptLimit) {
		t.Fatalf("sixth pending attempt: err = %v, want ErrChatGPTAttemptLimit", err)
	}
	if err := s.CreateChatGPTAuthAttempt(ctx, attempt(attemptHashG, "bob", tExpiry), 5); err != nil {
		t.Fatalf("another owner is limited by alice's count: %v", err)
	}
	// Consuming one attempt frees its slot: four stay pending, so one more fits.
	if _, err := s.ConsumeChatGPTAuthAttempt(ctx, attemptHashA, "alice", tNow); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateChatGPTAuthAttempt(ctx, attempt(attemptHashF, "alice", tExpiry), 5); err != nil {
		t.Fatalf("consumed attempt did not free a slot: %v", err)
	}
	if err := s.CreateChatGPTAuthAttempt(ctx, attempt(attemptHashH, "alice", tExpiry), 5); !errors.Is(err, ErrChatGPTAttemptLimit) {
		t.Fatalf("sixth pending attempt after consume: err = %v, want ErrChatGPTAttemptLimit", err)
	}

	// Alice has six rows (five plus F) and Bob has one. All expire at tExpiry,
	// so purging after it removes all seven. Consumed A is removed too.
	n, err := s.PurgeChatGPTAuthAttempts(ctx, tAfter)
	if err != nil {
		t.Fatal(err)
	}
	if n != 7 {
		t.Fatalf("purged %d rows, want 7", n)
	}
	if err := s.CreateChatGPTAuthAttempt(ctx, attempt(attemptHashH, "alice", tExpiry), 5); err != nil {
		t.Fatalf("slot not freed after purge: %v", err)
	}
}

func TestChatGPTAttemptConcurrentStartsRespectLimit(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-race.db"))
	seedTenants(t, s)
	ctx := context.Background()
	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount, limited := 0, 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h := fmt.Sprintf("%064x", i+1)
			err := s.CreateChatGPTAuthAttempt(ctx, attempt(h, "alice", tExpiry), 3)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				okCount++
			case errors.Is(err, ErrChatGPTAttemptLimit):
				limited++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if okCount != 3 || limited != workers-3 {
		t.Fatalf("created %d, limited %d; want 3 and %d", okCount, limited, workers-3)
	}
}

func TestChatGPTHostIDIsStableUnderConcurrentCreators(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-host.db"))
	seedTenants(t, s)
	ctx := context.Background()
	const workers = 8
	var wg sync.WaitGroup
	ids := make([]string, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ids[i], errs[i] = s.ChatGPTHostID(ctx, func() (string, error) {
				return fmt.Sprintf("urn:uuid:00000000-0000-4000-8000-%012d", i), nil
			}, tNow)
		}(i)
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil {
			t.Fatalf("creator %d: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("host id differs: %q vs %q", ids[i], ids[0])
		}
	}
	again, err := s.ChatGPTHostID(ctx, func() (string, error) { return "urn:uuid:never", nil }, tLater)
	if err != nil || again != ids[0] {
		t.Fatalf("later read = %q, %v; want %q", again, err, ids[0])
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM settings WHERE key = 'chatgpt.ext_agent_host_id'"); n != 1 {
		t.Fatalf("host id rows = %d, want 1", n)
	}
}

func TestChatGPTProfileSourceValidation(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-profile.db"))
	seedTenants(t, s)
	ctx := context.Background()

	cg := aiProfile("alice-cg", "alice", "live_ws", "wss://api.openai.com/v1/live/sessions")
	cg.APISecretID = ""
	cg.CredentialSource = AICredentialChatGPT
	cg.ModelSource = AIModelDiscovered
	if err := s.CreateAIProfile(ctx, cg); err != nil {
		t.Fatalf("valid chatgpt profile: %v", err)
	}
	got, err := s.GetAIProfile(ctx, "alice", "alice-cg")
	if err != nil || got.CredentialSource != AICredentialChatGPT || got.ModelSource != AIModelDiscovered || got.APISecretID != "" {
		t.Fatalf("round trip = %+v, %v", got, err)
	}

	legacy := aiProfile("alice-legacy", "alice", "live_ws", "wss://ai.example.test/live")
	if err := s.CreateAIProfile(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAIProfile(ctx, "alice", "alice-legacy")
	if got.CredentialSource != AICredentialAPIKey || got.ModelSource != AIModelManual {
		t.Fatalf("empty sources on write = %q/%q, want api_key/manual", got.CredentialSource, got.ModelSource)
	}

	rt := aiProfile("alice-rt-cg", "alice", "realtime_ws", "wss://api.openai.com/v1/realtime")
	rt.APISecretID = ""
	rt.CredentialSource = AICredentialChatGPT
	if err := s.CreateAIProfile(ctx, rt); !errors.Is(err, ErrInvalidAIProfile) {
		t.Fatalf("chatgpt on realtime_ws: err = %v, want ErrInvalidAIProfile", err)
	}
	keyed := aiProfile("alice-keyed-cg", "alice", "live_ws", "wss://api.openai.com/v1/live/sessions")
	keyed.CredentialSource = AICredentialChatGPT
	keyed.APISecretID = "alice-ai-key"
	if err := s.CreateAIProfile(ctx, keyed); !errors.Is(err, ErrInvalidAIProfile) {
		t.Fatalf("chatgpt with api key: err = %v, want ErrInvalidAIProfile", err)
	}
	bogus := aiProfile("alice-bogus", "alice", "live_ws", "wss://ai.example.test/live")
	bogus.CredentialSource = "bogus"
	if err := s.CreateAIProfile(ctx, bogus); !errors.Is(err, ErrInvalidAIProfile) {
		t.Fatalf("unknown credential source: err = %v", err)
	}
	bogus.CredentialSource = ""
	bogus.ModelSource = "bogus"
	if err := s.CreateAIProfile(ctx, bogus); !errors.Is(err, ErrInvalidAIProfile) {
		t.Fatalf("unknown model source: err = %v", err)
	}
}

func TestChatGPTProfileNeverReachesGranteeOrGrantPath(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-grant.db"))
	seedAIGrantUsers(t, s)
	ctx := context.Background()
	execSeed(t, s, `INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, credential_source, created_at, updated_at)
		VALUES ('ai-cg', 'alice', 'cg', 'live_ws', 'wss://api.openai.com/v1/live/sessions', 'm', 'v', 'chatgpt', '`+testTime+`', '`+testTime+`')`)

	// Owner still sees and resolves its own ChatGPT profile.
	if got := usableIDs(t, s, "alice"); got["ai-cg"] != "owner" {
		t.Fatalf("owner usable = %v, want ai-cg as owner", got)
	}
	if _, err := s.ResolveUsableAIProfile(ctx, "alice", "ai-cg"); err != nil {
		t.Fatalf("owner resolve: %v", err)
	}

	// A grant row inserted directly (bypassing the storage refusal) must not
	// make the profile usable by the grantee.
	execSeed(t, s, `INSERT INTO ai_profile_grants (profile_id, grantee_user_id, granted_by_user_id, created_at)
		VALUES ('ai-cg', 'bob', 'alice', '`+testTime+`')`)
	if got := usableIDs(t, s, "bob"); len(got) != 0 {
		t.Fatalf("grantee usable = %v, want none", got)
	}
	if _, err := s.ResolveUsableAIProfile(ctx, "bob", "ai-cg"); !errors.Is(err, ErrAIProfileUnusable) {
		t.Fatalf("grantee resolve = %v, want ErrAIProfileUnusable", err)
	}
	if err := s.UpsertAIProfileGrant(ctx, AIProfileGrant{ProfileID: "ai-cg", GranteeUserID: "bob", GrantedByUserID: "alice", CreatedAt: testTime}); !errors.Is(err, ErrAIProfileNotShareable) {
		t.Fatalf("grant chatgpt profile = %v, want ErrAIProfileNotShareable", err)
	}
}

func TestChatGPTProfileRefusedAsInstallationDefault(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-default.db"))
	seedAIGrantUsers(t, s)
	execSeed(t, s, `UPDATE ai_profiles SET credential_source = 'chatgpt' WHERE id = 'ai-root'`)
	id := "ai-root"
	err := s.SetInstallationAIDefault(context.Background(), &id, testTime, AuditEvent{OccurredAt: testTime,
		ActorUserID: "root", ActorRole: "admin", Action: "ai_profile.installation_default", ResourceType: "ai_profile",
		Outcome: "success", DetailJSON: "{}"})
	if !errors.Is(err, ErrAIProfileNotShareable) {
		t.Fatalf("chatgpt default = %v, want ErrAIProfileNotShareable", err)
	}
	if def, _ := s.GetInstallationAIDefault(context.Background()); def.ProfileID != "" {
		t.Fatalf("default changed on refusal: %+v", def)
	}
}

func TestSwitchToChatGPTConflictsWhileShared(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-switch.db"))
	seedAIGrantUsers(t, s)
	ctx := context.Background()
	grantAI(t, s, "ai-alice", "bob", "alice")

	p, err := s.GetAIProfile(ctx, "alice", "ai-alice")
	if err != nil {
		t.Fatal(err)
	}
	p.CredentialSource = AICredentialChatGPT
	p.Protocol = AIProtocolLive
	p.EndpointURL = "wss://api.openai.com/v1/live/sessions"
	p.APISecretID = ""
	p.UpdatedAt = tLater
	if err := s.UpdateAIProfile(ctx, p); !errors.Is(err, ErrAIProfileShared) {
		t.Fatalf("switch with grant = %v, want ErrAIProfileShared", err)
	}
	if n := scalarInt(t, s, "SELECT COUNT(*) FROM ai_profiles WHERE id = 'ai-alice' AND credential_source = 'api_key'"); n != 1 {
		t.Fatal("refused switch changed the profile")
	}

	if err := s.DeleteAIProfileGrant(ctx, "ai-alice", "bob"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAIProfile(ctx, p); err != nil {
		t.Fatalf("switch after grant removed: %v", err)
	}
}

func TestSwitchToChatGPTConflictsWhileInstallationDefault(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "chatgpt-switch-default.db"))
	seedAIGrantUsers(t, s)
	ctx := context.Background()
	id := "ai-root"
	if err := s.SetInstallationAIDefault(ctx, &id, testTime, AuditEvent{OccurredAt: testTime,
		ActorUserID: "root", ActorRole: "admin", Action: "ai_profile.installation_default", ResourceType: "ai_profile",
		Outcome: "success", DetailJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	p, err := s.GetAIProfile(ctx, "root", "ai-root")
	if err != nil {
		t.Fatal(err)
	}
	p.CredentialSource = AICredentialChatGPT
	p.Protocol = AIProtocolLive
	p.EndpointURL = "wss://api.openai.com/v1/live/sessions"
	p.APISecretID = ""
	p.UpdatedAt = tLater
	if err := s.UpdateAIProfile(ctx, p); !errors.Is(err, ErrAIProfileShared) {
		t.Fatalf("switch while installation default = %v, want ErrAIProfileShared", err)
	}
}

func TestSecretReplaceKeepsIDAndDecryptsAsOwner(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "secret-replace.db"))
	seedTenants(t, s)
	ctx := context.Background()
	seedChatGPTSecret(t, s, "alice-chatgpt", "alice")

	if err := s.UpdateSecretValue(ctx, "alice", "alice-chatgpt", []byte{9, 9}, make([]byte, 12), 2, tLater); err != nil {
		t.Fatalf("owner update: %v", err)
	}
	got, err := s.GetSecret(ctx, "alice", "alice-chatgpt")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "alice-chatgpt" || got.KeyVersion != 2 || got.RotatedAt != tLater || len(got.Ciphertext) != 2 {
		t.Fatalf("after replace = %+v", got)
	}
	if err := s.UpdateSecretValue(ctx, "bob", "alice-chatgpt", []byte{1}, make([]byte, 12), 2, tLater); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other owner update = %v, want ErrNotFound", err)
	}
	if err := s.UpdateSecretValue(ctx, "alice", "missing", []byte{1}, make([]byte, 12), 2, tLater); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing update = %v, want ErrNotFound", err)
	}
}
