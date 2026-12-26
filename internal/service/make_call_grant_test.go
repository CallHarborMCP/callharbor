package service

import (
	"context"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// bobGrantee is a user with no AI profiles of their own who is granted profiles.
var callerBob = Actor{UserID: "bob", Scopes: []string{ScopeRead, ScopeCall}}

func grantedProfile(id, owner string) storage.AIProfile {
	return storage.AIProfile{ID: id, OwnerUserID: owner, Protocol: storage.AIProtocolRealtime, APISecretID: "sec-" + id}
}

// TestMakeCallGrantedSelectionRules covers the selection rule for a user who
// owns no AI profile. The stored call must carry the chosen profile id.
func TestMakeCallGrantedSelectionRules(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		granted []storage.AIProfile
		def     string
		want    string // expected ai_profile_id, or "" when refused
		wantErr string // reason code when refused
	}{
		{name: "no grants", wantErr: ReasonAIProfileRequired},
		{name: "one grant", granted: []storage.AIProfile{grantedProfile("ai-root", "root")}, want: "ai-root"},
		{
			name:    "several grants no default",
			granted: []storage.AIProfile{grantedProfile("ai-root", "root"), grantedProfile("ai-ops", "ops")},
			wantErr: ReasonAIProfileAmbiguous,
		},
		{
			name:    "several grants installation default granted",
			granted: []storage.AIProfile{grantedProfile("ai-root", "root"), grantedProfile("ai-ops", "ops")},
			def:     "ai-ops", want: "ai-ops",
		},
		{
			name:    "several grants default not granted to bob",
			granted: []storage.AIProfile{grantedProfile("ai-root", "root"), grantedProfile("ai-ops", "ops")},
			def:     "ai-other", wantErr: ReasonAIProfileAmbiguous,
		},
		{
			name:    "one grant and a default that is not granted uses the sole grant",
			granted: []storage.AIProfile{grantedProfile("ai-root", "root")},
			def:     "ai-other", want: "ai-root",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := newFakeCallStore()
			store.granted = c.granted
			store.installationDefault = c.def
			op := newOperator(t, store, fakeResolver{p: readyProfile()})
			res, err := op.MakeCall(ctx, callerBob, validInput())
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want %s", err, c.wantErr)
				}
				if store.inserts != 0 {
					t.Fatalf("refused call was inserted: %d", store.inserts)
				}
				return
			}
			if err != nil {
				t.Fatalf("MakeCall: %v", err)
			}
			if got := store.calls[res.CallID].AIProfileID; got != c.want {
				t.Fatalf("stored ai_profile_id = %q, want %q", got, c.want)
			}
		})
	}
}

// TestMakeCallOwnerWithProfilesKeepsOwnRule: a user who owns profiles ignores
// grants entirely, so the existing owner rule is unchanged.
func TestMakeCallOwnerWithProfilesKeepsOwnRule(t *testing.T) {
	store := newFakeCallStore(oneAI())
	store.granted = []storage.AIProfile{grantedProfile("ai-root", "root")}
	op := newOperator(t, store, fakeResolver{p: readyProfile()})
	res, err := op.MakeCall(context.Background(), callerAlice, validInput())
	if err != nil {
		t.Fatalf("MakeCall: %v", err)
	}
	if got := store.calls[res.CallID].AIProfileID; got != "ai-1" {
		t.Fatalf("owner call used %q, want the owner's own ai-1", got)
	}
}

// TestMakeCallOwnerSeesGrantedRowsOnlyAsOwnRule: an owner with two own profiles
// and no default is still ambiguous even when a grant is present.
func TestMakeCallOwnerAmbiguityUnchangedByGrants(t *testing.T) {
	store := newFakeCallStore(oneAI(), storage.AIProfile{ID: "ai-2", OwnerUserID: "alice", Protocol: storage.AIProtocolRealtime, APISecretID: "sec-ai-2"})
	store.granted = []storage.AIProfile{grantedProfile("ai-root", "root")}
	op := newOperator(t, store, fakeResolver{p: readyProfile()})
	_, err := op.MakeCall(context.Background(), callerAlice, validInput())
	if err == nil || !strings.Contains(err.Error(), ReasonAIProfileAmbiguous) {
		t.Fatalf("err = %v, want ambiguous", err)
	}
}

// TestMakeCallRefusesKeylessOwnDefaultWithoutFallback: the caller's default
// profile has no key, and another own profile does. The call is refused with
// the key reason and no row is written. The keyed profile is never used.
func TestMakeCallRefusesKeylessOwnDefaultWithoutFallback(t *testing.T) {
	keyless := storage.AIProfile{ID: "ai-default", OwnerUserID: "alice", IsDefault: true, Protocol: storage.AIProtocolRealtime}
	keyed := storage.AIProfile{ID: "ai-keyed", OwnerUserID: "alice", Protocol: storage.AIProtocolRealtime, APISecretID: "sec-keyed"}
	store := newFakeCallStore(keyless, keyed)
	op := newOperator(t, store, fakeResolver{p: readyProfile()})
	_, err := op.MakeCall(context.Background(), callerAlice, validInput())
	if err == nil || !strings.Contains(err.Error(), ReasonAIProfileKeyMissing) {
		t.Fatalf("err = %v, want %s", err, ReasonAIProfileKeyMissing)
	}
	if store.inserts != 0 {
		t.Fatalf("refused call was inserted: %d", store.inserts)
	}
}

// TestMakeCallRefusesKeylessGrantedProfile: a grantee whose only usable profile
// is a keyless grant is refused with the key reason and writes no row.
func TestMakeCallRefusesKeylessGrantedProfile(t *testing.T) {
	keyless := storage.AIProfile{ID: "ai-root", OwnerUserID: "root", Protocol: storage.AIProtocolRealtime}
	store := newFakeCallStore()
	store.granted = []storage.AIProfile{keyless}
	op := newOperator(t, store, fakeResolver{p: readyProfile()})
	_, err := op.MakeCall(context.Background(), callerBob, validInput())
	if err == nil || !strings.Contains(err.Error(), ReasonAIProfileKeyMissing) {
		t.Fatalf("err = %v, want %s", err, ReasonAIProfileKeyMissing)
	}
	if store.inserts != 0 {
		t.Fatalf("refused call was inserted: %d", store.inserts)
	}
}
