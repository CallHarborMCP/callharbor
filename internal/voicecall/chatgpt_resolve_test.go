package voicecall_test

import (
	"context"
	"errors"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/voicecall"
)

// fakeChatGPT is a token source with a fixed answer. It records each call so a
// test can prove the resolver asked for the owner's token and nobody else's.
type fakeChatGPT struct {
	token string
	err   error
	calls []string
}

func (f *fakeChatGPT) AccessToken(_ context.Context, owner string) (string, error) {
	f.calls = append(f.calls, owner)
	return f.token, f.err
}

// addChatGPTProfile writes a chatgpt profile owned by owner. Storage refuses a
// key on it, so the profile has no secret bound.
func (f fixture) addChatGPTProfile(t *testing.T, owner, id, endpoint string) {
	t.Helper()
	ts := when.Format("2006-01-02T15:04:05.000Z")
	if err := f.store.CreateAIProfile(context.Background(), storage.AIProfile{
		ID: id, OwnerUserID: owner, Name: id, Protocol: storage.AIProtocolLive, EndpointURL: endpoint,
		Model: "gpt-voice", Voice: "alloy", Instructions: "Be brief.",
		CredentialSource: storage.AICredentialChatGPT, ModelSource: storage.AIModelDiscovered,
		CreatedAt: ts, UpdatedAt: ts,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestResolverChatGPTOwnerUsesOwnerToken(t *testing.T) {
	ctx := context.Background()
	f := newAdminFixture(t)
	f.addChatGPTProfile(t, f.aliceID, "codex-alice", "wss://api.example.test/v1/live")
	tok := &fakeChatGPT{token: "tok-alice-owner"}
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, realtime.EndpointPolicy{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	res.WithChatGPT(tok)

	prof, err := res.Resolve(ctx, f.aliceID, "codex-alice")
	if err != nil {
		t.Fatalf("owner resolve: %v", err)
	}
	if prof.APIKey != "tok-alice-owner" {
		t.Fatalf("bearer = %q, want the owner's ChatGPT token", prof.APIKey)
	}
	if len(tok.calls) != 1 || tok.calls[0] != f.aliceID {
		t.Fatalf("token asked for %v, want exactly the owner", tok.calls)
	}
}

// A grant on a chatgpt profile cannot be written: storage refuses it, so a
// grantee can never be given one. The resolver's own owner-only check is a
// second line for a grantee, and it still refuses without asking for a token.
func TestResolverChatGPTGranteeIsNotFound(t *testing.T) {
	ctx := context.Background()
	f := newAdminFixture(t)
	f.addChatGPTProfile(t, f.adminID, "codex-admin", "wss://api.example.test/v1/live")

	err := f.store.UpsertAIProfileGrant(ctx, storage.AIProfileGrant{
		ProfileID: "codex-admin", GranteeUserID: f.aliceID, GrantedByUserID: f.adminID, CreatedAt: testWhen,
	})
	if !errors.Is(err, storage.ErrAIProfileNotShareable) {
		t.Fatalf("grant on chatgpt profile = %v, want ErrAIProfileNotShareable", err)
	}

	tok := &fakeChatGPT{token: "tok-admin-owner"}
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, realtime.EndpointPolicy{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	res.WithChatGPT(tok)
	if _, err := res.Resolve(ctx, f.aliceID, "codex-admin"); !errors.Is(err, storage.ErrAIProfileNotFound) {
		t.Fatalf("grantee resolve = %v, want not found", err)
	}
	if len(tok.calls) != 0 {
		t.Fatalf("token was requested %v on a grantee path", tok.calls)
	}
}

func TestResolverChatGPTWithoutSourceIsNotConnected(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.addChatGPTProfile(t, f.aliceID, "codex-alice", "wss://api.example.test/v1/live")
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, realtime.EndpointPolicy{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := res.Resolve(ctx, f.aliceID, "codex-alice"); !errors.Is(err, voicecall.ErrChatGPTNotConnected) {
		t.Fatalf("no token source = %v, want ErrChatGPTNotConnected", err)
	}
}

func TestResolverChatGPTEmptyTokenIsNotConnected(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.addChatGPTProfile(t, f.aliceID, "codex-alice", "wss://api.example.test/v1/live")
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, realtime.EndpointPolicy{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	res.WithChatGPT(&fakeChatGPT{token: ""})
	if _, err := res.Resolve(ctx, f.aliceID, "codex-alice"); !errors.Is(err, voicecall.ErrChatGPTNotConnected) {
		t.Fatalf("empty token = %v, want ErrChatGPTNotConnected", err)
	}
}

func TestResolverChatGPTReauthIsPassedThrough(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.addChatGPTProfile(t, f.aliceID, "codex-alice", "wss://api.example.test/v1/live")
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, realtime.EndpointPolicy{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	res.WithChatGPT(&fakeChatGPT{err: voicecall.ErrChatGPTReauthRequired})
	if _, err := res.Resolve(ctx, f.aliceID, "codex-alice"); !errors.Is(err, voicecall.ErrChatGPTReauthRequired) {
		t.Fatalf("reauth = %v, want ErrChatGPTReauthRequired", err)
	}
}

// A chatgpt profile never falls back to an api key: even with a key secret
// present for the owner, a missing token fails the resolve.
func TestResolverChatGPTNeverFallsBackToAPIKey(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.addProfile(t, f.aliceID, "ai-key-alice", storage.AIProtocolLive, "wss://api.example.test/v1/live", "sk-alice-key")
	f.addChatGPTProfile(t, f.aliceID, "codex-alice", "wss://api.example.test/v1/live")
	res, err := voicecall.NewResolver(f.store, f.secrets, pcmu, realtime.EndpointPolicy{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	res.WithChatGPT(&fakeChatGPT{err: voicecall.ErrChatGPTNotConnected})
	prof, err := res.Resolve(ctx, f.aliceID, "codex-alice")
	if !errors.Is(err, voicecall.ErrChatGPTNotConnected) {
		t.Fatalf("resolve = %v, want ErrChatGPTNotConnected", err)
	}
	if prof.APIKey != "" {
		t.Fatalf("resolved a key %q for a chatgpt profile", prof.APIKey)
	}
}
