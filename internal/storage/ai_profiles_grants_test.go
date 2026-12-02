package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// seedAIGrantUsers creates admin root (owns profile ai-root), admin ops (owns
// ai-ops), user alice (owns ai-alice) and user bob. Every user starts active.
func seedAIGrantUsers(t *testing.T, s *Store) {
	t.Helper()
	execSeed(t, s,
		`INSERT INTO users (id, username, role, password_hash, created_at, updated_at) VALUES
			('root', 'root', 'admin', 'hash', '`+testTime+`', '`+testTime+`'),
			('ops', 'ops', 'admin', 'hash', '`+testTime+`', '`+testTime+`'),
			('alice', 'alice', 'user', 'hash', '`+testTime+`', '`+testTime+`'),
			('bob', 'bob', 'user', 'hash', '`+testTime+`', '`+testTime+`')`,
		`INSERT INTO ai_profiles (id, owner_user_id, name, protocol, endpoint_url, model, voice, created_at, updated_at) VALUES
			('ai-root', 'root', 'root-live', 'live_ws', 'https://ai.example.test', 'm', 'v', '`+testTime+`', '`+testTime+`'),
			('ai-ops', 'ops', 'ops-live', 'live_ws', 'https://ai.example.test', 'm', 'v', '`+testTime+`', '`+testTime+`'),
			('ai-alice', 'alice', 'alice-live', 'live_ws', 'https://ai.example.test', 'm', 'v', '`+testTime+`', '`+testTime+`')`,
	)
}

func grantAI(t *testing.T, s *Store, profile, grantee, by string) {
	t.Helper()
	if err := s.UpsertAIProfileGrant(context.Background(), AIProfileGrant{
		ProfileID: profile, GranteeUserID: grantee, GrantedByUserID: by, CreatedAt: testTime,
	}); err != nil {
		t.Fatal(err)
	}
}

func usableIDs(t *testing.T, s *Store, user string) map[string]string {
	t.Helper()
	rows, err := s.ListUsableAIProfiles(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.ID] = r.Access
	}
	return out
}

func setUserState(t *testing.T, s *Store, id, role string, active int) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(),
		"UPDATE users SET role = ?, active = ? WHERE id = ?", role, active, id); err != nil {
		t.Fatal(err)
	}
}

func TestUsableAIProfilesOwnerAndGrantAccess(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-usable.db"))
	seedAIGrantUsers(t, s)
	grantAI(t, s, "ai-root", "bob", "root")

	got := usableIDs(t, s, "bob")
	if len(got) != 1 || got["ai-root"] != AIAccessGranted {
		t.Fatalf("bob usable = %v, want only ai-root as granted", got)
	}
	got = usableIDs(t, s, "root")
	if len(got) != 1 || got["ai-root"] != AIAccessOwner {
		t.Fatalf("root usable = %v, want only ai-root as owner", got)
	}
	// Alice owns her profile and has no grant on another.
	if got := usableIDs(t, s, "alice"); len(got) != 1 || got["ai-alice"] != AIAccessOwner {
		t.Fatalf("alice usable = %v", got)
	}
}

func TestUsableAIProfileGrantOnlyForAdminOwner(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-nonadmin.db"))
	seedAIGrantUsers(t, s)
	// A grant on a non-admin owner's profile is stored but never usable.
	grantAI(t, s, "ai-alice", "bob", "alice")
	if got := usableIDs(t, s, "bob"); len(got) != 0 {
		t.Fatalf("grant on a user-owned profile is usable: %v", got)
	}
}

func TestUsableAIProfileRevokedGrantStops(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-revoke.db"))
	seedAIGrantUsers(t, s)
	grantAI(t, s, "ai-root", "bob", "root")
	if err := s.DeleteAIProfileGrant(context.Background(), "ai-root", "bob"); err != nil {
		t.Fatal(err)
	}
	if got := usableIDs(t, s, "bob"); len(got) != 0 {
		t.Fatalf("revoked grant still usable: %v", got)
	}
	if err := s.DeleteAIProfileGrant(context.Background(), "ai-root", "bob"); !errors.Is(err, ErrAIProfileGrantNotFound) {
		t.Fatalf("second revoke = %v, want not found", err)
	}
}

func TestUsableAIProfileDemotedOrDeactivatedOwnerSilencesGrants(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-demote.db"))
	seedAIGrantUsers(t, s)
	grantAI(t, s, "ai-root", "bob", "root")
	grantAI(t, s, "ai-ops", "bob", "ops")

	// Demoting ops silences its grant without deleting it.
	setUserState(t, s, "ops", "user", 1)
	if got := usableIDs(t, s, "bob"); got["ai-ops"] != "" || got["ai-root"] != AIAccessGranted {
		t.Fatalf("after demotion bob = %v", got)
	}
	// Restoring the role restores the grant: the row was never removed.
	setUserState(t, s, "ops", "admin", 1)
	if got := usableIDs(t, s, "bob"); got["ai-ops"] != AIAccessGranted {
		t.Fatalf("after restore bob = %v", got)
	}
	// Deactivating the owner silences the grant as well.
	setUserState(t, s, "root", "admin", 0)
	if got := usableIDs(t, s, "bob"); got["ai-root"] != "" {
		t.Fatalf("after deactivation bob = %v", got)
	}
}

func TestUsableAIProfileDeactivatedGranteeLosesAccess(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-grantee.db"))
	seedAIGrantUsers(t, s)
	grantAI(t, s, "ai-root", "bob", "root")
	setUserState(t, s, "bob", "user", 0)
	if got := usableIDs(t, s, "bob"); len(got) != 0 {
		t.Fatalf("deactivated grantee usable = %v", got)
	}
	// The owner path also needs an active user.
	setUserState(t, s, "root", "admin", 1)
	if got := usableIDs(t, s, "root"); got["ai-root"] != AIAccessOwner {
		t.Fatalf("owner usable = %v", got)
	}
}

func TestResolveUsableAIProfileRefusesWithoutAccess(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-resolve.db"))
	seedAIGrantUsers(t, s)
	ctx := context.Background()

	u, err := s.ResolveUsableAIProfile(ctx, "bob", "ai-root")
	if !errors.Is(err, ErrAIProfileUnusable) {
		t.Fatalf("ungranted resolve = %v, %+v", err, u)
	}
	grantAI(t, s, "ai-root", "bob", "root")
	u, err = s.ResolveUsableAIProfile(ctx, "bob", "ai-root")
	if err != nil {
		t.Fatal(err)
	}
	if u.Access != AIAccessGranted || u.OwnerUserID != "root" {
		t.Fatalf("granted resolve = %+v", u)
	}
}

func TestInstallationAIDefaultRules(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-default.db"))
	seedAIGrantUsers(t, s)
	ctx := context.Background()
	audit := func(action string) AuditEvent {
		return AuditEvent{OccurredAt: testTime, ActorUserID: "root", ActorRole: "admin", Action: action,
			ResourceType: "ai_profile", Outcome: "success", DetailJSON: "{}"}
	}

	id := "ai-root"
	if err := s.SetInstallationAIDefault(ctx, &id, testTime, audit("ai_profile.installation_default")); err != nil {
		t.Fatal(err)
	}
	def, err := s.GetInstallationAIDefault(ctx)
	if err != nil || def.ProfileID != "ai-root" {
		t.Fatalf("default = %+v, %v", def, err)
	}
	// Setting the default grants nothing.
	if got := usableIDs(t, s, "bob"); len(got) != 0 {
		t.Fatalf("installation default granted to bob: %v", got)
	}

	userOwned := "ai-alice"
	if err := s.SetInstallationAIDefault(ctx, &userOwned, testTime, audit("ai_profile.installation_default")); !errors.Is(err, ErrAIDefaultNotAdminOwned) {
		t.Fatalf("user-owned default = %v, want ErrAIDefaultNotAdminOwned", err)
	}
	missing := "ai-missing"
	if err := s.SetInstallationAIDefault(ctx, &missing, testTime, audit("ai_profile.installation_default")); !errors.Is(err, ErrAIProfileNotFound) {
		t.Fatalf("unknown default = %v, want ErrAIProfileNotFound", err)
	}

	if err := s.SetInstallationAIDefault(ctx, nil, testTime, audit("ai_profile.installation_default")); err != nil {
		t.Fatal(err)
	}
	if def, _ := s.GetInstallationAIDefault(ctx); def.ProfileID != "" {
		t.Fatalf("cleared default = %+v", def)
	}
}

func TestAIEndpointPolicyDefaultsAndActor(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "ai-policy.db"))
	seedAIGrantUsers(t, s)
	ctx := context.Background()

	// openMigrated runs on an empty database, so migration 0016 stores administrators.
	def, err := s.GetAIEndpointPolicy(ctx)
	if err != nil || def.Access != AIPrivateAccessAdministrators {
		t.Fatalf("default policy = %+v, %v", def, err)
	}
	if err := s.SetAIEndpointPolicy(ctx, AIPrivateAccessAdministrators, testTime, AuditEvent{
		OccurredAt: testTime, ActorUserID: "root", ActorRole: "admin", Action: "ai_endpoint_policy.update",
		ResourceType: "ai_endpoint_policy", Outcome: "success", DetailJSON: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAIEndpointPolicy(ctx)
	if err != nil || got.Access != AIPrivateAccessAdministrators || got.UpdatedBy != "root" {
		t.Fatalf("policy = %+v, %v", got, err)
	}
	if err := s.SetAIEndpointPolicy(ctx, "everyone", testTime, AuditEvent{}); err == nil {
		t.Fatal("unknown access accepted")
	}
}
