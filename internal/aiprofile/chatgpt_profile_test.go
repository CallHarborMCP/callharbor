package aiprofile

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/storage/storagetest"
)

const chatGPTBase = "https://api.openai.com/v1"

// newChatGPTFixture builds the same routes as newFixture, with a ChatGPT API
// base configured when apiBase is not empty.
func newChatGPTFixture(t *testing.T, apiBase string) fixture {
	t.Helper()
	store := storagetest.OpenMigrated(t, filepath.Join(t.TempDir(), "chatgpt-profiles.db"))
	now := func() time.Time { return time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC) }
	svc, err := identity.NewService(store, now)
	if err != nil {
		t.Fatal(err)
	}
	authH := identity.NewHandler(svc)
	mux := http.NewServeMux()
	authH.Register(mux)
	h := NewHandler(authH, store, nil, nil, now).WithLogger(slog.New(slog.DiscardHandler))
	if apiBase != "" {
		if _, err := h.WithChatGPTAPIBase(apiBase); err != nil {
			t.Fatal(err)
		}
	}
	h.Register(mux)
	for pattern, fn := range h.V1Handlers() {
		mux.HandleFunc(pattern, fn)
	}
	return fixture{mux: mux, store: store, svc: svc, inflight: h.inflight, logger: slog.New(slog.DiscardHandler)}
}

// chatGPTProfile is a valid chatgpt write body on the production host.
func chatGPTProfile() map[string]any {
	return map[string]any{
		"name":              "Codex Live",
		"protocol":          "live_ws",
		"endpoint_url":      "wss://api.openai.com/v1/live",
		"model":             "gpt-voice",
		"voice":             "alloy",
		"instructions":      "Be brief.",
		"credential_source": "chatgpt",
		"model_source":      "discovered",
	}
}

type userSession struct {
	ck   *http.Cookie
	csrf string
}

// setupChatGPTUsers creates the admin root and two users and returns their
// sessions: alice, bob, then root.
func setupChatGPTUsers(t *testing.T, f fixture) (alice, bob, admin userSession) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateUser(ctx, adminPrincipal(t, f), "alice", pwUser, "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateUser(ctx, adminPrincipal(t, f), "bob", pwUser, "user"); err != nil {
		t.Fatal(err)
	}
	ac, acsrf := f.login(t, "alice")
	bc, bcsrf := f.login(t, "bob")
	rc, rcsrf := f.login(t, "root")
	return userSession{ck: ac, csrf: acsrf}, userSession{ck: bc, csrf: bcsrf}, userSession{ck: rc, csrf: rcsrf}
}

// userIDOf returns a user's id by username.
func userIDOf(t *testing.T, f fixture, username string) string {
	t.Helper()
	u, err := f.store.GetUserByUsername(context.Background(), username)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func createV1(t *testing.T, f fixture, s userSession, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return f.call(t, http.MethodPost, "/api/v1/ai-profiles", body, s.ck, s.csrf)
}

// errorCode returns the code of the v1 error envelope.
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v: %s", err, rec.Body.String())
	}
	return env.Error.Code
}

// idOf returns the id field of a created profile response.
func idOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(rec.Body.Bytes()), &v); err != nil || v.ID == "" {
		t.Fatalf("no id in %s", rec.Body.String())
	}
	return v.ID
}

func TestChatGPTProfileCreatesWithNoKeySlot(t *testing.T) {
	f := newChatGPTFixture(t, chatGPTBase)
	alice, _, _ := setupChatGPTUsers(t, f)
	rec := createV1(t, f, alice, chatGPTProfile())
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		CredentialSource string `json:"credential_source"`
		ModelSource      string `json:"model_source"`
		HasAPIKey        bool   `json:"has_api_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.CredentialSource != "chatgpt" || got.ModelSource != "discovered" || got.HasAPIKey {
		t.Fatalf("view = %+v, want chatgpt/discovered with no key", got)
	}
}

// A write without a credential source keeps the api_key behavior.
func TestChatGPTOmittedSourceDefaultsToAPIKey(t *testing.T) {
	f := newChatGPTFixture(t, chatGPTBase)
	alice, _, _ := setupChatGPTUsers(t, f)
	rec := createV1(t, f, alice, validProfile())
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"credential_source":"api_key"`) {
		t.Fatalf("default source not api_key: %s", rec.Body.String())
	}
}

func TestChatGPTRulesRefuseInvalidWrites(t *testing.T) {
	cases := map[string]func(map[string]any){
		"api key given":     func(b map[string]any) { b["api_key"] = "sk-not-allowed" },
		"secret id given":   func(b map[string]any) { b["api_secret_id"] = "sec_not_allowed" },
		"realtime protocol": func(b map[string]any) { b["protocol"] = "realtime_ws" },
		"foreign host":      func(b map[string]any) { b["endpoint_url"] = "wss://gateway.example.test/live" },
		"plain ws host":     func(b map[string]any) { b["endpoint_url"] = "ws://api.openai.com/v1/live" },
		"userinfo host":     func(b map[string]any) { b["endpoint_url"] = "wss://api.openai.com@gateway.example.test/live" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newChatGPTFixture(t, chatGPTBase)
			alice, _, _ := setupChatGPTUsers(t, f)
			body := chatGPTProfile()
			mutate(body)
			rec := createV1(t, f, alice, body)
			if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
				t.Fatalf("%s = %d %s, want 400 invalid_input", name, rec.Code, rec.Body.String())
			}
		})
	}
}

// With no ChatGPT base configured, every chatgpt write is refused: the endpoint
// cannot be checked, so the token is never allowed to go anywhere.
func TestChatGPTRefusedWhenNoAPIBaseConfigured(t *testing.T) {
	f := newChatGPTFixture(t, "")
	alice, _, _ := setupChatGPTUsers(t, f)
	rec := createV1(t, f, alice, chatGPTProfile())
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Fatalf("unconfigured = %d %s, want 400 invalid_input", rec.Code, rec.Body.String())
	}
}

func TestChatGPTLoopbackBaseAcceptsWS(t *testing.T) {
	f := newChatGPTFixture(t, "http://127.0.0.1:9999/v1")
	alice, _, _ := setupChatGPTUsers(t, f)
	body := chatGPTProfile()
	body["endpoint_url"] = "ws://127.0.0.1:9999/v1/live"
	rec := createV1(t, f, alice, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("loopback = %d %s", rec.Code, rec.Body.String())
	}
}

func TestChatGPTBaseMustBeHTTPSOrLoopback(t *testing.T) {
	store := storagetest.OpenMigrated(t, filepath.Join(t.TempDir(), "base.db"))
	now := func() time.Time { return time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC) }
	svc, err := identity.NewService(store, now)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(identity.NewHandler(svc), store, nil, nil, now)
	for _, base := range []string{"http://api.openai.com/v1", "ftp://api.openai.com/v1", "not a url", "https://user@api.openai.com/v1"} {
		if _, err := h.WithChatGPTAPIBase(base); err == nil {
			t.Fatalf("base %q accepted, want refusal", base)
		}
	}
}

func TestChatGPTGrantIsRefused(t *testing.T) {
	f := newChatGPTFixture(t, chatGPTBase)
	_, _, admin := setupChatGPTUsers(t, f)
	created := createV1(t, f, admin, chatGPTProfile())
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
	id := idOf(t, created)
	bobID := userIDOf(t, f, "bob")
	// Grants are administrator-only, so the owner-admin issues the grant.
	rec := f.call(t, http.MethodPut, "/api/v1/ai-profiles/"+id+"/grants/"+bobID, nil, admin.ck, admin.csrf)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Fatalf("grant = %d %s, want 400 invalid_input", rec.Code, rec.Body.String())
	}
	grants, err := f.store.ListAIProfileGrants(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 0 {
		t.Fatalf("grants stored = %d, want none", len(grants))
	}
}

func TestChatGPTCannotBeInstallationDefault(t *testing.T) {
	f := newChatGPTFixture(t, chatGPTBase)
	_, _, admin := setupChatGPTUsers(t, f)
	created := createV1(t, f, admin, chatGPTProfile())
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
	id := idOf(t, created)
	rec := f.call(t, http.MethodPut, "/api/v1/admin/ai-profile-default", map[string]any{"profile_id": id}, admin.ck, admin.csrf)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_input" {
		t.Fatalf("default = %d %s, want 400 invalid_input", rec.Code, rec.Body.String())
	}
}

// Switching an already-shared api_key profile to chatgpt conflicts with the
// existing grant, so the update is refused with 409.
func TestChatGPTUpdateWithGrantsIsConflict(t *testing.T) {
	f := newChatGPTFixture(t, chatGPTBase)
	alice, _, _ := setupChatGPTUsers(t, f)
	created := createV1(t, f, alice, validProfile())
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
	id := idOf(t, created)
	ctx := context.Background()
	if err := f.store.UpsertAIProfileGrant(ctx, storage.AIProfileGrant{
		ProfileID: id, GranteeUserID: userIDOf(t, f, "bob"), GrantedByUserID: userIDOf(t, f, "alice"),
		CreatedAt: "2026-12-18T10:00:00.000Z",
	}); err != nil {
		t.Fatal(err)
	}
	rec := f.call(t, http.MethodPut, "/api/v1/ai-profiles/"+id, chatGPTProfile(), alice.ck, alice.csrf)
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "conflict" {
		t.Fatalf("update with grant = %d %s, want 409 conflict", rec.Code, rec.Body.String())
	}
}
