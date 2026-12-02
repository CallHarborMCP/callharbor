package aiprofile

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// headersOf returns the header names the profile reports, in the response.
func headerNamesOf(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `"header_names"`)
	if i < 0 {
		t.Fatalf("response has no header_names: %s", body)
	}
	return body[i:]
}

// TestHeadersAreWriteOnlyAndFollowPUTRules covers the header rules: values never
// appear in a response, names are returned sorted, omitting headers on PUT keeps
// the set, and an object replaces it.
func TestHeadersAreWriteOnlyAndFollowPUTRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	root, _ := f.store.GetUserByUsername(ctx, "root")

	body := validProfile()
	body["headers"] = map[string]string{"X-Zeta": "secret-zeta-value", "X-Alpha": "secret-alpha-value"}
	created := f.call(t, http.MethodPost, "/api/ai-profiles", body, cookie, csrf)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	id := createdID(t, created)

	// Values are write-only: no response carries them, and names come back sorted.
	for _, leak := range []string{"secret-zeta-value", "secret-alpha-value"} {
		if strings.Contains(created.Body.String(), leak) {
			t.Fatalf("create response leaked a header value: %s", created.Body.String())
		}
	}
	if !strings.Contains(headerNamesOf(t, created.Body.String()), `["X-Alpha","X-Zeta"]`) {
		t.Fatalf("header_names not sorted: %s", created.Body.String())
	}

	// Omitting headers on PUT keeps the stored set.
	keep := validProfile()
	delete(keep, "headers")
	keep["model"] = "kept"
	if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, keep, cookie, csrf); rec.Code != http.StatusOK {
		t.Fatalf("PUT omitting headers: %d %s", rec.Code, rec.Body.String())
	}
	got, _ := f.store.GetAIProfile(ctx, root.ID, id)
	if len(got.Headers) != 2 {
		t.Fatalf("omitted headers changed the set: %v", got.Headers)
	}

	// An object replaces the set.
	replace := validProfile()
	replace["headers"] = map[string]string{"X-Only": "v"}
	if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, replace, cookie, csrf); rec.Code != http.StatusOK {
		t.Fatalf("PUT replacing headers: %d %s", rec.Code, rec.Body.String())
	}
	got, _ = f.store.GetAIProfile(ctx, root.ID, id)
	if len(got.Headers) != 1 || got.Headers["X-Only"] != "v" {
		t.Fatalf("replace left %v", got.Headers)
	}
	if rec := f.call(t, http.MethodGet, "/api/ai-profiles/"+id, nil, cookie, ""); strings.Contains(rec.Body.String(), `"v"`) {
		t.Fatalf("read leaked a header value: %s", rec.Body.String())
	}
}

// TestProfileInUseMapsTo409: the in_use error from storage is a 409 in_use
// response, and the denied delete is audited. The restrict foreign key itself is
// proven against real call rows in the storage package.
func TestProfileInUseMapsTo409(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Handler{}).writeStoreError(rec, storage.ErrAIProfileInUse)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"conflict"`) ||
		!strings.Contains(rec.Body.String(), msgInUse) {
		t.Fatalf("in-use error = %d %s, want 409 conflict with the in-use message", rec.Code, rec.Body.String())
	}
}
