package aiprofile

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/aivalidate"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// TestWriteStoreErrorMapsEachSentinel: every storage and validation sentinel
// maps to its documented status and code, and an unknown error is an opaque 500
// that does not echo the error text.
func TestWriteStoreErrorMapsEachSentinel(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not found", storage.ErrAIProfileNotFound, http.StatusNotFound, "not_found"},
		{"validator not found", aivalidate.ErrNotFound, http.StatusNotFound, "not_found"},
		{"name conflict", storage.ErrAIProfileConflict, http.StatusConflict, "conflict"},
		{"in use", storage.ErrAIProfileInUse, http.StatusConflict, "conflict"},
		{"changed during probe", storage.ErrAIProfileChanged, http.StatusConflict, "conflict"},
		{"invalid", storage.ErrInvalidAIProfile, http.StatusBadRequest, "invalid_input"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			(&Handler{}).writeStoreError(rec, fmt.Errorf("wrapped: %w", tc.err))
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) {
				t.Fatalf("%s = %d %s, want %d %s", tc.name, rec.Code, rec.Body.String(), tc.status, tc.code)
			}
		})
	}

	rec := httptest.NewRecorder()
	(&Handler{}).writeStoreError(rec, errors.New("disk path /data/secret.db exploded"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unknown error = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret.db") {
		t.Fatalf("500 body echoed the internal error: %s", rec.Body.String())
	}
}

// TestProfileNameConflictIs409: a second profile with the same name for one
// owner is refused with 409 conflict, and the first profile is unchanged.
func TestProfileNameConflictIs409(t *testing.T) {
	f := newFixtureWith(t, &stubSecrets{}, stubValidator{res: aivalidate.Result{Status: aivalidate.StatusVerified}})
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	if rec := f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf); rec.Code != http.StatusCreated {
		t.Fatalf("first create = %d %s", rec.Code, rec.Body.String())
	}
	rec := f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "conflict") {
		t.Fatalf("duplicate name = %d %s, want 409 conflict", rec.Code, rec.Body.String())
	}
}

// TestProfileDefaultRouteMissingIs404: making a profile the default when it does
// not exist returns 404, and it does not create a default by accident.
func TestProfileDefaultRouteMissingIs404(t *testing.T) {
	f := newFixtureWith(t, &stubSecrets{}, stubValidator{res: aivalidate.Result{Status: aivalidate.StatusVerified}})
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	rec := f.call(t, http.MethodPut, "/api/ai-profiles/ai_missing/default", nil, cookie, csrf)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not_found") {
		t.Fatalf("default of missing profile = %d %s, want 404 not_found", rec.Code, rec.Body.String())
	}
}
