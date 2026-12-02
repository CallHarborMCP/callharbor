package aiprofile

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// TestEndpointPolicyReportsAllowedNetworksWithoutChangingAccess proves the
// operator allowlist set through WithAllowedNetworks is reported by the admin
// endpoint policy route, as a copy, and that reporting it does not change the
// access setting. The handler is built the way the app builds it, with real
// SQLite and real sessions.
func TestEndpointPolicyReportsAllowedNetworksWithoutChangingAccess(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "profiles.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC) }
	svc, err := identity.NewService(store, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	authH := identity.NewHandler(svc)
	mux := http.NewServeMux()
	authH.Register(mux)

	networks := []string{"127.0.0.1/32", "10.0.0.0/8"}
	h := NewHandler(authH, store, nil, nil, now).WithAllowedNetworks(networks)
	h.Register(mux)
	for pattern, fn := range h.V1Handlers() {
		mux.HandleFunc(pattern, fn)
	}
	// Changing the caller's slice after the handler took it must not reach it.
	networks[0] = "0.0.0.0/0"

	res, err := svc.Login(ctx, "root", pwAdmin, "203.0.113.30")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/ai-endpoint-policy", nil)
	req.RemoteAddr = "203.0.113.30:5555"
	req.AddCookie(&http.Cookie{Name: identity.SessionCookieName, Value: res.Token})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get policy = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "0.0.0.0/0") {
		t.Fatalf("body leaks the caller's later edit: %s", rec.Body.String())
	}
	var body struct {
		Access          string   `json:"access"`
		AllowedNetworks []string `json:"allowed_networks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.AllowedNetworks) != 2 || body.AllowedNetworks[0] != "127.0.0.1/32" || body.AllowedNetworks[1] != "10.0.0.0/8" {
		t.Fatalf("allowed_networks = %v, want the networks set on the handler", body.AllowedNetworks)
	}
	if body.Access != "administrators" {
		t.Fatalf("access = %q, want the fresh-install default administrators; reporting networks must not change it", body.Access)
	}
}
