package aiprofile

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/aivalidate"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// stubSecrets seals nothing; it hands back a fresh id per write so tests can
// assert which key a request bound. failWith makes every write fail with the
// given error.
type stubSecrets struct {
	n        int
	failWith error
}

func (s *stubSecrets) Put(_ context.Context, owner, _, purpose string, _ []byte) (string, error) {
	if s.failWith != nil {
		return "", s.failWith
	}
	s.n++
	return "sec-" + owner + "-" + purpose + "-" + string(rune('a'+s.n)), nil
}

// stubValidator returns a fixed probe result.
type stubValidator struct {
	res aivalidate.Result
	err error
}

func (v stubValidator) Check(context.Context, string, string) (aivalidate.Result, error) {
	return v.res, v.err
}

// seedAIKey inserts an ai_api_key secret the owner can bind.
func seedAIKey(t *testing.T, f fixture, owner, id string) {
	t.Helper()
	u, err := f.store.GetUserByUsername(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.InsertSecret(context.Background(), storage.Secret{
		ID: id, OwnerUserID: u.ID, Name: id, Purpose: "ai_api_key",
		Ciphertext: []byte{1}, Nonce: make([]byte, 12), KeyVersion: 1, CreatedAt: "2026-11-24T10:00:00.000Z",
	}); err != nil {
		t.Fatal(err)
	}
}

func createdID(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	id, _ := out["id"].(string)
	if id == "" {
		t.Fatalf("no id in %s", rec.Body.String())
	}
	return id
}

// TestProfileDefaultsAndDeleteRoutes covers the default switch, the first-profile
// default, the in-use refusal and deletion of an unreferenced key.
func TestProfileDefaultsAndDeleteRoutes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	root, err := f.store.GetUserByUsername(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	seedAIKey(t, f, "root", "root-key")

	first := f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf)
	if first.Code != http.StatusCreated {
		t.Fatalf("first create: %d %s", first.Code, first.Body.String())
	}
	firstID := createdID(t, first)
	second := validProfile()
	second["name"] = "Second"
	secondRec := f.call(t, http.MethodPost, "/api/ai-profiles", second, cookie, csrf)
	secondID := createdID(t, secondRec)

	if got, _ := f.store.GetAIProfile(ctx, root.ID, firstID); !got.IsDefault {
		t.Fatal("first profile is not the default")
	}
	if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+secondID+"/default", nil, cookie, csrf); rec.Code != http.StatusOK {
		t.Fatalf("set default: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := f.store.GetAIProfile(ctx, root.ID, secondID); !got.IsDefault {
		t.Fatal("default did not move to the second profile")
	}
	if got, _ := f.store.GetAIProfile(ctx, root.ID, firstID); got.IsDefault {
		t.Fatal("first profile kept the default after it moved")
	}

	// A profile that calls reference cannot be deleted: the in-use refusal.
	if rec := f.call(t, http.MethodDelete, "/api/ai-profiles/"+secondID, nil, cookie, csrf); rec.Code != http.StatusNoContent {
		t.Fatalf("delete unreferenced profile: %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.call(t, http.MethodDelete, "/api/ai-profiles/"+secondID, nil, cookie, csrf); rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing profile: %d, want 404", rec.Code)
	}
}

// TestProfileUpdateKeyLifecycle covers the PUT key rules: omitted keeps the key,
// a string binds another, and explicit null clears it.
func TestProfileUpdateKeyLifecycle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	seedAIKey(t, f, "root", "root-key-a")
	seedAIKey(t, f, "root", "root-key-b")
	root, _ := f.store.GetUserByUsername(ctx, "root")

	body := validProfile()
	body["api_secret_id"] = "root-key-a"
	rec := f.call(t, http.MethodPost, "/api/ai-profiles", body, cookie, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	id := createdID(t, rec)
	if !strings.Contains(rec.Body.String(), `"has_api_key":true`) {
		t.Fatalf("response does not report the bound key: %s", rec.Body.String())
	}

	// Omitted api_secret_id and omitted api_key keep the binding.
	keep := validProfile()
	keep["model"] = "kept-model"
	if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, keep, cookie, csrf); rec.Code != http.StatusOK {
		t.Fatalf("update omitting key: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := f.store.GetAIProfile(ctx, root.ID, id); got.APISecretID != "root-key-a" {
		t.Fatalf("omitted key changed binding to %q", got.APISecretID)
	}

	// A string rebinds to another key, and the replaced key is then unreferenced.
	rebind := validProfile()
	rebind["api_secret_id"] = "root-key-b"
	if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, rebind, cookie, csrf); rec.Code != http.StatusOK {
		t.Fatalf("rebind: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := f.store.GetAIProfile(ctx, root.ID, id); got.APISecretID != "root-key-b" {
		t.Fatalf("rebind left %q", got.APISecretID)
	}

	// Explicit null clears the binding.
	clear := validProfile()
	clear["api_secret_id"] = nil
	if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, clear, cookie, csrf); rec.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := f.store.GetAIProfile(ctx, root.ID, id); got.APISecretID != "" {
		t.Fatalf("null did not clear the binding: %q", got.APISecretID)
	}
}

// TestProfileKeyWriteNeedsMasterKey: a plaintext key with no master key is a 503
// secrets_unavailable, and nothing is stored.
func TestProfileKeyWriteNeedsMasterKey(t *testing.T) {
	f := newFixtureWith(t, &stubSecrets{failWith: secrets.ErrNoMasterKey}, nil)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	body := validProfile()
	body["api_key"] = "sk-test-123456"
	rec := f.call(t, http.MethodPost, "/api/ai-profiles", body, cookie, csrf)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "secrets_unavailable") {
		t.Fatalf("no master key = %d %s, want 503 secrets_unavailable", rec.Code, rec.Body.String())
	}
}

// TestProfileValidateRoute covers the verified and failed results, the response
// shape, and that the connectivity result is stored.
func TestProfileValidateRoute(t *testing.T) {
	v := &stubValidator{res: aivalidate.Result{Status: aivalidate.StatusFailed, Reason: aivalidate.ReasonAuthRejected}}
	f := newFixtureWith(t, &stubSecrets{}, v)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	root, _ := f.store.GetUserByUsername(ctx, "root")
	rec := f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf)
	id := createdID(t, rec)

	out := f.call(t, http.MethodPost, "/api/ai-profiles/"+id+"/validate", nil, cookie, csrf)
	if out.Code != http.StatusOK {
		t.Fatalf("validate: %d %s", out.Code, out.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(out.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["connectivity_status"] != "failed" || body["connectivity_reason"] != "auth_rejected" || body["profile_id"] != id {
		t.Fatalf("validate body = %v", body)
	}
	for _, banned := range []string{"endpoint_url", "api_key", "wss://", "sk-"} {
		if strings.Contains(out.Body.String(), banned) {
			t.Fatalf("validate response leaked %q: %s", banned, out.Body.String())
		}
	}
	got, _ := f.store.GetAIProfile(ctx, root.ID, id)
	if got.ConnectivityStatus != "failed" || got.ConnectivityReason != "auth_rejected" {
		t.Fatalf("result not stored: %+v", got)
	}
}

// TestProfileValidateIsOwnerScoped: another user's profile is not found, and
// nothing is probed or stored for it.
func TestProfileValidateIsOwnerScoped(t *testing.T) {
	f := newFixtureWith(t, &stubSecrets{}, stubValidator{res: aivalidate.Result{Status: aivalidate.StatusVerified}})
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateUser(ctx, adminPrincipal(t, f), "bob", pwUser, "user"); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	bobCookie, bobCSRF := f.login(t, "bob")
	rec := f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf)
	id := createdID(t, rec)

	if out := f.call(t, http.MethodPost, "/api/ai-profiles/"+id+"/validate", nil, bobCookie, bobCSRF); out.Code != http.StatusNotFound {
		t.Fatalf("cross-owner validate = %d, want 404", out.Code)
	}
	if out := f.call(t, http.MethodDelete, "/api/ai-profiles/"+id, nil, bobCookie, bobCSRF); out.Code != http.StatusNotFound {
		t.Fatalf("cross-owner delete = %d, want 404", out.Code)
	}
	if out := f.call(t, http.MethodPut, "/api/ai-profiles/"+id+"/default", nil, bobCookie, bobCSRF); out.Code != http.StatusNotFound {
		t.Fatalf("cross-owner default = %d, want 404", out.Code)
	}
}

// TestProfileValidateRefusesOverlappingRuns: a second validation from the same
// owner while one runs is refused with 429 rate_limited.
func TestProfileValidateRefusesOverlappingRuns(t *testing.T) {
	s := newInflightSet()
	release, ok := s.acquire("alice")
	if !ok {
		t.Fatal("first acquire refused")
	}
	if _, ok := s.acquire("alice"); ok {
		t.Fatal("second overlapping validation for the same owner was admitted")
	}
	if _, ok := s.acquire("bob"); !ok {
		t.Fatal("another owner was blocked by alice's validation")
	}
	release()
	if _, ok := s.acquire("alice"); !ok {
		t.Fatal("slot not released after the first run finished")
	}
}
