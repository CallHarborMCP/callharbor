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
	"github.com/CallHarborMCP/callharbor/internal/storage/storagetest"
)

// aiContractFixture mounts the real AI profile handlers on the v1 table. The
// contract tests check real responses, not the stub used by other fixtures.
func aiContractFixture(t *testing.T) (*http.ServeMux, *http.Cookie, string) {
	t.Helper()
	ctx := t.Context()
	store := storagetest.OpenMigrated(t, filepath.Join(t.TempDir(), "ai-contract.db"))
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

// TestAIProfileRejectsRemovedSourceFields: the credential_source and
// model_source fields were removed with Sign in with ChatGPT. A create or update
// that sends either gets the unknown-field 400 and stores nothing.
func TestAIProfileRejectsRemovedSourceFields(t *testing.T) {
	mux, ck, csrf := aiContractFixture(t)
	base := map[string]any{
		"name": "Front desk", "protocol": "live_ws",
		"endpoint_url": "wss://ai.example.test/live", "model": "m", "voice": "v",
	}
	for _, field := range []string{"credential_source", "model_source"} {
		body := map[string]any{}
		for k, v := range base {
			body[k] = v
		}
		body[field] = "chatgpt"
		if field == "model_source" {
			body[field] = "manual"
		}
		create := aiBody(t, mux, http.MethodPost, "/api/v1/ai-profiles", body, ck, csrf)
		if create.Code != http.StatusBadRequest || !strings.Contains(create.Body.String(), "invalid_input") {
			t.Fatalf("create with %s = %d %s, want 400 invalid_input", field, create.Code, create.Body.String())
		}
	}
	list := aiBody(t, mux, http.MethodGet, "/api/v1/ai-profiles", nil, ck, csrf)
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), `"name":"Front desk"`) {
		t.Fatalf("a refused create stored a profile: %d %s", list.Code, list.Body.String())
	}

	// An update that sends the removed field is refused, and the stored profile
	// keeps its name.
	ok := aiBody(t, mux, http.MethodPost, "/api/v1/ai-profiles", base, ck, csrf)
	if ok.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", ok.Code, ok.Body.String())
	}
	var made struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(ok.Body.Bytes(), &made); err != nil || made.ID == "" {
		t.Fatalf("no id: %v %s", err, ok.Body.String())
	}
	upd := map[string]any{}
	for k, v := range base {
		upd[k] = v
	}
	upd["name"] = "Renamed"
	upd["credential_source"] = "chatgpt"
	put := aiBody(t, mux, http.MethodPut, "/api/v1/ai-profiles/"+made.ID, upd, ck, csrf)
	if put.Code != http.StatusBadRequest || !strings.Contains(put.Body.String(), "invalid_input") {
		t.Fatalf("update with credential_source = %d %s, want 400 invalid_input", put.Code, put.Body.String())
	}
	get := aiBody(t, mux, http.MethodGet, "/api/v1/ai-profiles/"+made.ID, nil, ck, csrf)
	if !strings.Contains(get.Body.String(), `"name":"Front desk"`) {
		t.Fatalf("refused update changed the profile: %s", get.Body.String())
	}
}

// TestRemovedChatGPTConnectionRoutesAreNotServed: the /api/v1/chatgpt-connection
// routes were removed with Sign in with ChatGPT. They are not mounted, so a
// request to them gets 404 from the mux.
func TestRemovedChatGPTConnectionRoutesAreNotServed(t *testing.T) {
	mux, ck, csrf := aiContractFixture(t)
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPost} {
		rec := aiBody(t, mux, method, "/api/v1/chatgpt-connection", nil, ck, csrf)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s /api/v1/chatgpt-connection = %d, want 404", method, rec.Code)
		}
	}
}
