package secrets

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestMaxPlaintextForBoundsByPurpose(t *testing.T) {
	if got := MaxPlaintextFor(PurposeChatGPTCredentials); got != 16384 {
		t.Fatalf("chatgpt bound = %d, want 16384", got)
	}
	for _, p := range []string{PurposeAIAPIKey, PurposeTelnyxAPIKey, PurposeTelnyxWebhookKey, "unknown"} {
		if got := MaxPlaintextFor(p); got != MaxPlaintext {
			t.Fatalf("bound for %q = %d, want %d", p, got, MaxPlaintext)
		}
	}
	if MaxPlaintext != 4096 {
		t.Fatalf("MaxPlaintext = %d, want 4096", MaxPlaintext)
	}
}

func TestServicePutEnforcesPurposeBounds(t *testing.T) {
	ctx := context.Background()
	ms := newMemStore()
	svc := newTestService(t, ms)

	if _, err := svc.Put(ctx, "alice", "chatgpt", PurposeChatGPTCredentials, bytes.Repeat([]byte("a"), MaxChatGPTPlaintext)); err != nil {
		t.Fatalf("chatgpt value at bound rejected: %v", err)
	}
	if _, err := svc.Put(ctx, "alice", "chatgpt-big", PurposeChatGPTCredentials, bytes.Repeat([]byte("a"), MaxChatGPTPlaintext+1)); !errors.Is(err, ErrInvalidSecret) {
		t.Fatalf("chatgpt value over bound: err = %v, want ErrInvalidSecret", err)
	}
	if _, err := svc.Put(ctx, "alice", "ai-big", PurposeAIAPIKey, bytes.Repeat([]byte("a"), MaxPlaintext+1)); !errors.Is(err, ErrInvalidSecret) {
		t.Fatalf("ai key over 4096: err = %v, want ErrInvalidSecret", err)
	}
}

func TestServiceReplaceKeepsIDAndDecryptsNewValue(t *testing.T) {
	ctx := context.Background()
	ms := newMemStore()
	svc := newTestService(t, ms)

	id, err := svc.Put(ctx, "alice", "openai", PurposeAIAPIKey, []byte("sk-old"))
	if err != nil {
		t.Fatal(err)
	}
	before := ms.rows[id]

	if err := svc.Replace(ctx, "alice", id, PurposeAIAPIKey, []byte("sk-new")); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	after := ms.rows[id]
	if after.ID != id || after.OwnerUserID != "alice" || after.Purpose != PurposeAIAPIKey {
		t.Fatalf("identity changed: %+v", after)
	}
	if bytes.Equal(before.Nonce, after.Nonce) {
		t.Fatal("nonce reused on replace")
	}
	if bytes.Contains(after.Ciphertext, []byte("sk-new")) {
		t.Fatal("replaced row contains plaintext")
	}
	got, err := svc.Resolve(ctx, "alice", id, PurposeAIAPIKey)
	if err != nil || string(got) != "sk-new" {
		t.Fatalf("resolve after replace: %q %v", got, err)
	}
}

func TestServiceReplaceIsOwnerAndPurposeScoped(t *testing.T) {
	ctx := context.Background()
	ms := newMemStore()
	svc := newTestService(t, ms)
	id, err := svc.Put(ctx, "alice", "openai", PurposeAIAPIKey, []byte("sk-alice"))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Replace(ctx, "bob", id, PurposeAIAPIKey, []byte("sk-bob")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other owner replace: err = %v, want ErrNotFound", err)
	}
	if err := svc.Replace(ctx, "alice", id, PurposeTelnyxAPIKey, []byte("x")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong purpose replace: err = %v, want ErrNotFound", err)
	}
	if err := svc.Replace(ctx, "alice", "missing", PurposeAIAPIKey, []byte("x")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing replace: err = %v, want ErrNotFound", err)
	}
	got, err := svc.Resolve(ctx, "alice", id, PurposeAIAPIKey)
	if err != nil || string(got) != "sk-alice" {
		t.Fatalf("refused replace changed the value: %q %v", got, err)
	}
}

func TestServiceDeleteRemovesOwnedSecret(t *testing.T) {
	ctx := context.Background()
	ms := newMemStore()
	svc := newTestService(t, ms)
	id, err := svc.Put(ctx, "alice", "openai", PurposeAIAPIKey, []byte("sk-alice"))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, "bob", id); err != nil {
		t.Fatalf("delete by other owner returned %v", err)
	}
	if _, err := svc.Resolve(ctx, "alice", id, PurposeAIAPIKey); err != nil {
		t.Fatalf("other owner's delete removed the row: %v", err)
	}
	if err := svc.Delete(ctx, "alice", id); err != nil {
		t.Fatalf("owner delete: %v", err)
	}
	if _, err := svc.Resolve(ctx, "alice", id, PurposeAIAPIKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: err = %v, want ErrNotFound", err)
	}
	if err := svc.Delete(ctx, "", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty owner: err = %v, want ErrNotFound", err)
	}
}

func TestSecretAPIRefusesChatGPTCredentialPurpose(t *testing.T) {
	f := newAPIFixture(t, true)
	cookie, csrf := f.login(t, "root", pwAdmin)
	const value = "chatgpt-token-must-not-be-written-via-api"

	rec := f.do(t, http.MethodPost, "/api/secrets", map[string]string{"name": "cg", "purpose": PurposeChatGPTCredentials, "value": value}, cookie, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST chatgpt_credentials: %d %s, want 400", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), value) {
		t.Fatal("rejection echoed the value")
	}
	list := f.do(t, http.MethodGet, "/api/secrets", nil, cookie, "")
	if list.Code != http.StatusOK {
		t.Fatalf("list: %d", list.Code)
	}
	if strings.Contains(list.Body.String(), PurposeChatGPTCredentials) {
		t.Fatal("a chatgpt_credentials secret was created through the API")
	}
}
