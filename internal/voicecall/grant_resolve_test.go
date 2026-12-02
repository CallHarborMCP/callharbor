package voicecall_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// newAdminFixture returns the call fixture with the root admin's id filled in.
// The root admin owns the admin-owned profiles these tests share with alice.
func newAdminFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	root, err := f.store.GetUserByUsername(context.Background(), "root")
	if err != nil {
		t.Fatal(err)
	}
	f.adminID = root.ID
	return f
}

const testWhen = "2026-11-24T10:00:00.000Z"

// setUser changes a user's role and active flag through the storage update
// path, the same call the identity service makes for a demotion or deactivation.
func setUser(t *testing.T, f fixture, id, role string, active bool) {
	t.Helper()
	r := role
	a := active
	if err := f.store.UpdateUser(context.Background(), id, &r, &a, testWhen, storage.AuditEvent{
		OccurredAt: testWhen, ActorUserID: f.aliceID, ActorRole: "user", Action: "user.update",
		ResourceType: "user", ResourceID: id, Outcome: "success", DetailJSON: "{}",
	}); err != nil {
		t.Fatal(err)
	}
}

func grant(t *testing.T, f fixture, profile, grantee, by string) {
	t.Helper()
	if err := f.store.UpsertAIProfileGrant(context.Background(), storage.AIProfileGrant{
		ProfileID: profile, GranteeUserID: grantee, GrantedByUserID: by, CreatedAt: testWhen,
	}); err != nil {
		t.Fatal(err)
	}
}

func setPolicy(t *testing.T, f fixture, access string) {
	t.Helper()
	if err := f.store.SetAIEndpointPolicy(context.Background(), access, testWhen, storage.AuditEvent{
		OccurredAt: testWhen, ActorUserID: f.adminID, ActorRole: "admin",
		Action: "ai_endpoint_policy.update", ResourceType: "ai_endpoint_policy", Outcome: "success", DetailJSON: "{}",
	}); err != nil {
		t.Fatal(err)
	}
}

// loopbackServer runs a realtime upgrade endpoint on loopback. It returns the
// ws profile endpoint and the http base the same server answers plain requests on.
func loopbackServer(t *testing.T) (wsURL, httpURL string) {
	t.Helper()
	p := newFakeProvider()
	srv := httptest.NewServer(p.realtimeHandler(nil))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/voice", srv.URL + "/"
}

// dialAllowed reports whether a resolved profile's client may reach httpURL.
// The client is built from the policy the resolver chose, so a refusal here is
// the dial-time SSRF check, not a resolve error.
func dialAllowed(t *testing.T, prof realtime.Profile, httpURL string) bool {
	t.Helper()
	resp, err := prof.HTTPClient.Get(httpURL)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

// TestResolverGranteeUsesOwnerSecret: a grantee with no profile of their own
// resolves an admin-owned profile with the owner's key, never their own.
func TestResolverGranteeUsesOwnerSecret(t *testing.T) {
	ctx := context.Background()
	f := newAdminFixture(t)
	const adminKey = "test-admin-owner-key-not-real"
	f.addProfile(t, f.adminID, "ai-admin", storage.AIProtocolRealtime, "wss://ai.example.test/v1", adminKey)
	f.addProfile(t, f.bobID, "ai-bob", storage.AIProtocolRealtime, "wss://ai.example.test/v1", "sk-bob-own-3307")
	grant(t, f, "ai-admin", f.aliceID, f.adminID)

	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, realtime.EndpointPolicy{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	prof, err := res.Resolve(ctx, f.aliceID, "ai-admin")
	if err != nil {
		t.Fatalf("grantee resolve: %v", err)
	}
	if prof.APIKey != adminKey {
		t.Fatalf("grantee resolved key %q, want the owner's key", prof.APIKey)
	}
	if _, err := res.Resolve(ctx, f.bobID, "ai-admin"); !errors.Is(err, storage.ErrAIProfileNotFound) {
		t.Fatalf("ungranted resolve = %v, want not found", err)
	}
}

// TestResolverRevokedGrantRefusesNewCalls: a revoke takes effect at resolve.
func TestResolverRevokedGrantRefusesNewCalls(t *testing.T) {
	ctx := context.Background()
	f := newAdminFixture(t)
	f.addProfile(t, f.adminID, "ai-admin", storage.AIProtocolRealtime, "wss://ai.example.test/v1", "owner-key")
	grant(t, f, "ai-admin", f.aliceID, f.adminID)
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, realtime.EndpointPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := res.Resolve(ctx, f.aliceID, "ai-admin"); err != nil {
		t.Fatalf("granted resolve: %v", err)
	}
	if err := f.store.DeleteAIProfileGrant(ctx, "ai-admin", f.aliceID); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Resolve(ctx, f.aliceID, "ai-admin"); !errors.Is(err, storage.ErrAIProfileNotFound) {
		t.Fatalf("revoked resolve = %v, want not found", err)
	}
}

// TestResolverDemotedOwnerRefusesGrantees: a demoted or deactivated owner stops
// the grant at resolve time. The grant row is kept.
func TestResolverDemotedOwnerRefusesGrantees(t *testing.T) {
	ctx := context.Background()
	f := newAdminFixture(t)
	f.addProfile(t, f.adminID, "ai-admin", storage.AIProtocolRealtime, "wss://ai.example.test/v1", "owner-key")
	grant(t, f, "ai-admin", f.aliceID, f.adminID)
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, realtime.EndpointPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	// Storage refuses to remove the last active admin, so a second admin keeps
	// the installation administrable while root is demoted.
	if err := f.store.CreateUser(context.Background(), storage.User{
		ID: "ops", Username: "ops", Role: "admin", PasswordHash: "hash", Active: true,
		CreatedAt: testWhen, UpdatedAt: testWhen,
	}, storage.AuditEvent{OccurredAt: testWhen, ActorUserID: f.adminID, ActorRole: "admin",
		Action: "user.create", ResourceType: "user", ResourceID: "ops", Outcome: "success", DetailJSON: "{}"}); err != nil {
		t.Fatal(err)
	}

	setUser(t, f, f.adminID, "user", true)
	if _, err := res.Resolve(ctx, f.aliceID, "ai-admin"); !errors.Is(err, storage.ErrAIProfileNotFound) {
		t.Fatalf("demoted owner resolve = %v, want not found", err)
	}
	setUser(t, f, f.adminID, "admin", false)
	if _, err := res.Resolve(ctx, f.aliceID, "ai-admin"); !errors.Is(err, storage.ErrAIProfileNotFound) {
		t.Fatalf("deactivated owner resolve = %v, want not found", err)
	}
}

// TestResolverPrivateEndpointPolicy covers the dial-time rule. The operator
// allowlist covers loopback. It applies when the profile owner is an active
// admin, or when the setting is all_users. Otherwise the dial is public-only and
// loopback is refused. An unset setting reads as administrators.
func TestResolverPrivateEndpointPolicy(t *testing.T) {
	ctx := context.Background()
	allowlist := realtime.EndpointPolicy{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}

	cases := []struct {
		name      string
		access    string // "" leaves the setting unset
		owner     string // "user" (alice) or "admin"
		caller    string // "user" or "admin"; a grantee when it differs from the owner
		wantAllow bool
	}{
		{"user owner, all_users", storage.AIPrivateAccessAllUsers, "user", "user", true},
		{"user owner, unset defaults to administrators", "", "user", "user", false},
		{"user owner, administrators", storage.AIPrivateAccessAdministrators, "user", "user", false},
		{"admin owner, administrators", storage.AIPrivateAccessAdministrators, "admin", "admin", true},
		{"admin owner, all_users", storage.AIPrivateAccessAllUsers, "admin", "admin", true},
		{"granted admin profile, administrators", storage.AIPrivateAccessAdministrators, "admin", "user", true},
		{"granted admin profile, all_users", storage.AIPrivateAccessAllUsers, "admin", "user", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newAdminFixture(t)
			wsURL, httpURL := loopbackServer(t)
			ownerID := f.aliceID
			if c.owner == "admin" {
				ownerID = f.adminID
			}
			f.addProfile(t, ownerID, "ai-private", storage.AIProtocolRealtime, wsURL, "owner-key")
			if c.owner == "admin" && c.caller == "user" {
				grant(t, f, "ai-private", f.aliceID, f.adminID)
			}
			if c.access != "" {
				setPolicy(t, f, c.access)
			}
			callerID := f.aliceID
			if c.caller == "admin" {
				callerID = f.adminID
			}
			res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, allowlist)
			if err != nil {
				t.Fatal(err)
			}
			res.WithPrivateEndpointStore(f.store)
			prof, err := res.Resolve(ctx, callerID, "ai-private")
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if got := dialAllowed(t, prof, httpURL); got != c.wantAllow {
				t.Fatalf("loopback dial allowed = %v, want %v", got, c.wantAllow)
			}
		})
	}
}

// TestResolverPrivateNoStoreKeepsConfiguredPolicy: without a setting store the
// configured allowlist applies unchanged, as before per-owner rules existed.
func TestResolverPrivateNoStoreKeepsConfiguredPolicy(t *testing.T) {
	ctx := context.Background()
	f := newAdminFixture(t)
	wsURL, httpURL := loopbackServer(t)
	f.addProfile(t, f.aliceID, "ai-private", storage.AIProtocolRealtime, wsURL, "owner-key")
	allowlist := realtime.EndpointPolicy{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, allowlist)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := res.Resolve(ctx, f.aliceID, "ai-private")
	if err != nil {
		t.Fatal(err)
	}
	if !dialAllowed(t, prof, httpURL) {
		t.Fatal("configured allowlist refused loopback with no setting store")
	}
}

// TestResolverPolicyChangeTakesEffectOnNextResolve: the setting and the owner
// role are read on every resolve, so a change applies to the next call.
func TestResolverPolicyChangeTakesEffectOnNextResolve(t *testing.T) {
	ctx := context.Background()
	f := newAdminFixture(t)
	wsURL, httpURL := loopbackServer(t)
	f.addProfile(t, f.aliceID, "ai-private", storage.AIProtocolRealtime, wsURL, "owner-key")
	allowlist := realtime.EndpointPolicy{AllowPrefixes: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, allowlist)
	if err != nil {
		t.Fatal(err)
	}
	res.WithPrivateEndpointStore(f.store)
	setPolicy(t, f, storage.AIPrivateAccessAllUsers)

	prof, err := res.Resolve(ctx, f.aliceID, "ai-private")
	if err != nil {
		t.Fatal(err)
	}
	if !dialAllowed(t, prof, httpURL) {
		t.Fatal("all_users refused loopback for a user owner")
	}
	setPolicy(t, f, storage.AIPrivateAccessAdministrators)
	prof, err = res.Resolve(ctx, f.aliceID, "ai-private")
	if err != nil {
		t.Fatal(err)
	}
	if dialAllowed(t, prof, httpURL) {
		t.Fatal("administrators policy still allowed loopback for a user owner")
	}
}
