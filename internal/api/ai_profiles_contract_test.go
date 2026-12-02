package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/aiprofile"
	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// aiContractFixture mounts the real AI profile handlers on the v1 table. The
// contract tests check real responses, not the stub used by other fixtures.
func aiContractFixture(t *testing.T) (*http.ServeMux, *http.Cookie, string) {
	t.Helper()
	ctx := t.Context()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "ai-contract.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC) }
	idSvc, err := identity.NewService(store, now)
	if err != nil {
		t.Fatal(err)
	}
	idHandler := identity.NewHandler(idSvc)
	if _, err := idSvc.Setup(ctx, "root", testPassword); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	ai := aiprofile.NewHandler(idHandler, store, nil, nil, now)
	NewHandler(idHandler, service.New(store), nil, nil).WithAIProfiles(ai.V1Handlers()).Register(mux)

	sess, err := idSvc.Login(ctx, "root", testPassword, "203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	ck := &http.Cookie{Name: identity.SessionCookieName, Value: sess.Token}
	return mux, ck, sess.CSRFToken
}

func aiBody(t *testing.T, mux http.Handler, method, path string, body any, ck *http.Cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(identity.CSRFHeader, csrf)
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestAIProfileV1BodiesMatchOpenAPI: real v1 AI profile responses validate against
// the documented schemas, and every error body is the v1 envelope with a code
// from the ErrorCode enum and a message.
func TestAIProfileV1BodiesMatchOpenAPI(t *testing.T) {
	mux, ck, csrf := aiContractFixture(t)
	profile := map[string]any{
		"name": "Front desk", "protocol": "live_ws",
		"endpoint_url": "wss://ai.example.test/live", "model": "m", "voice": "v",
		"instructions": "Be brief.",
	}

	create := aiBody(t, mux, http.MethodPost, "/api/v1/ai-profiles", profile, ck, csrf)
	if create.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	validateBody(t, compileComponent(t, "AIProfile"), create)

	var made struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(create.Body.Bytes(), &made); err != nil || made.ID == "" {
		t.Fatalf("no id in create body: %v %s", err, create.Body.String())
	}

	list := aiBody(t, mux, http.MethodGet, "/api/v1/ai-profiles", nil, ck, csrf)
	if list.Code != http.StatusOK {
		t.Fatalf("list = %d %s", list.Code, list.Body.String())
	}
	validateBody(t, compileComponent(t, "AIProfileList"), list)

	get := aiBody(t, mux, http.MethodGet, "/api/v1/ai-profiles/"+made.ID, nil, ck, csrf)
	if get.Code != http.StatusOK {
		t.Fatalf("get = %d %s", get.Code, get.Body.String())
	}
	validateBody(t, compileComponent(t, "AIProfile"), get)

	// Error envelopes: a missing profile and a bad body.
	notFound := aiBody(t, mux, http.MethodGet, "/api/v1/ai-profiles/missing", nil, ck, csrf)
	validateBody(t, compileComponent(t, "Error"), notFound)
	bad := aiBody(t, mux, http.MethodPost, "/api/v1/ai-profiles", map[string]any{"name": "x", "id": "client"}, ck, csrf)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad body = %d %s", bad.Code, bad.Body.String())
	}
	validateBody(t, compileComponent(t, "Error"), bad)
	if !strings.Contains(bad.Body.String(), `"message"`) {
		t.Fatalf("error has no message: %s", bad.Body.String())
	}
}

// TestAIConnectivityReasonHasMaxLength64: the documented connectivity_reason is
// bounded to 64 characters on the AI profile schema.
func TestAIConnectivityReasonHasMaxLength64(t *testing.T) {
	d, _ := loadOpenAPI(t)
	ai, ok := d.Components.Schemas["AIProfile"].(map[string]any)
	if !ok {
		t.Fatal("AIProfile schema missing")
	}
	props, _ := ai["properties"].(map[string]any)
	reason, _ := props["connectivity_reason"].(map[string]any)
	if got, _ := reason["maxLength"].(float64); got != 64 {
		t.Fatalf("AIProfile.connectivity_reason maxLength = %v, want 64", reason["maxLength"])
	}
}
