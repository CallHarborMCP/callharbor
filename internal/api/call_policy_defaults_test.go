package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/identity"
)

const defaultsRoute = "/api/v1/admin/call-policy-defaults"

// defaultsPut sends a JSON PUT with optional session and CSRF, as the admin
// write path expects.
func defaultsPut(t *testing.T, mux http.Handler, body string, ck *http.Cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, defaultsRoute, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if ck != nil {
		req.AddCookie(ck)
	}
	if csrf != "" {
		req.Header.Set(identity.CSRFHeader, csrf)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// defaultsAuditCount counts defaults audit rows for one outcome, read from the
// store.
func defaultsAuditCount(t *testing.T, f *fixture, outcome string) int {
	t.Helper()
	var n int
	if err := f.raw.QueryRow(
		"SELECT COUNT(*) FROM audit_events WHERE action = 'call_policy_defaults.update' AND outcome = ?", outcome,
	).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestCallPolicyDefaultsBodiesMatchOpenAPI validates the admin GET and PUT
// responses against the CallPolicyDefaults schema.
func TestCallPolicyDefaultsBodiesMatchOpenAPI(t *testing.T) {
	f := newFixture(t)
	ck, csrf := admSeedAdmin(t, f)

	put := defaultsPut(t, f.mux, `{"max_duration_seconds":120,"deny_prefixes":["+1900"]}`, ck, csrf)
	if put.Code != http.StatusOK {
		t.Fatalf("put = %d %s", put.Code, put.Body.String())
	}
	validateBody(t, compileComponent(t, "CallPolicyDefaults"), put)

	rec := get(t, f.mux, defaultsRoute, ck)
	if rec.Code != http.StatusOK {
		t.Fatalf("get = %d %s", rec.Code, rec.Body.String())
	}
	validateBody(t, compileComponent(t, "CallPolicyDefaults"), rec)
}

// TestCallPolicyDefaultsAdminWritePersistsAndAudits: a successful admin write is
// stored and leaves exactly one success audit row, read from the database.
func TestCallPolicyDefaultsAdminWritePersistsAndAudits(t *testing.T) {
	f := newFixture(t)
	ck, csrf := admSeedAdmin(t, f)

	if rec := defaultsPut(t, f.mux, `{"max_concurrent_calls":3}`, ck, csrf); rec.Code != http.StatusOK {
		t.Fatalf("put = %d %s", rec.Code, rec.Body.String())
	}
	stored, err := f.store.GetCallPolicyDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if stored.MaxConcurrentCalls == nil || *stored.MaxConcurrentCalls != 3 {
		t.Fatalf("stored defaults = %+v, want max_concurrent_calls 3", stored)
	}
	if stored.UpdatedBy != "root" {
		t.Fatalf("updated_by = %q, want root", stored.UpdatedBy)
	}
	if n := defaultsAuditCount(t, f, "success"); n != 1 {
		t.Fatalf("success audit rows = %d, want 1", n)
	}
}

// TestCallPolicyDefaultsRefusalsAndSafety covers a non-admin (403 and denied
// row), anonymous (401), a bad CSRF token (403, nothing stored), and invalid
// input (400 with a denied row, nothing stored).
func TestCallPolicyDefaultsRefusalsAndSafety(t *testing.T) {
	const valid = `{"max_concurrent_calls":3}`

	t.Run("non-admin is forbidden and denied", func(t *testing.T) {
		f := newFixture(t)
		admSeedAdmin(t, f)
		ck, csrf := f.loginCSRF(t, "alice")
		if rec := defaultsPut(t, f.mux, valid, ck, csrf); rec.Code != http.StatusForbidden {
			t.Fatalf("non-admin put = %d %s, want 403", rec.Code, rec.Body.String())
		}
		if n := defaultsAuditCount(t, f, "denied"); n != 1 {
			t.Fatalf("denied audit rows = %d, want 1", n)
		}
		if got, _ := f.store.GetCallPolicyDefaults(t.Context()); got.MaxConcurrentCalls != nil {
			t.Fatal("a non-admin write was stored")
		}
	})

	t.Run("anonymous is unauthenticated", func(t *testing.T) {
		f := newFixture(t)
		rec := defaultsPut(t, f.mux, valid, nil, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous put = %d %s, want 401", rec.Code, rec.Body.String())
		}
	})

	t.Run("bad csrf is forbidden and writes nothing", func(t *testing.T) {
		f := newFixture(t)
		ck, _ := admSeedAdmin(t, f)
		if rec := defaultsPut(t, f.mux, valid, ck, "not-the-token"); rec.Code != http.StatusForbidden {
			t.Fatalf("bad csrf put = %d %s, want 403", rec.Code, rec.Body.String())
		}
		if got, _ := f.store.GetCallPolicyDefaults(t.Context()); got.MaxConcurrentCalls != nil {
			t.Fatal("a write with a bad CSRF token was stored")
		}
	})

	t.Run("invalid input is refused, denied, and stores nothing", func(t *testing.T) {
		bodies := map[string]string{
			"out of range":  `{"max_duration_seconds":7201}`,
			"bad prefix":    `{"deny_prefixes":["1415"]}`,
			"unknown field": `{"surprise":true}`,
		}
		for name, body := range bodies {
			t.Run(name, func(t *testing.T) {
				f := newFixture(t)
				ck, csrf := admSeedAdmin(t, f)
				rec := defaultsPut(t, f.mux, body, ck, csrf)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("put %s = %d %s, want 400", body, rec.Code, rec.Body.String())
				}
				if errCode(t, rec) != "invalid_input" {
					t.Fatalf("code = %q, want invalid_input", errCode(t, rec))
				}
				if n := defaultsAuditCount(t, f, "denied"); n != 1 {
					t.Fatalf("denied audit rows = %d, want 1", n)
				}
				got, _ := f.store.GetCallPolicyDefaults(t.Context())
				if got.MaxDurationSeconds != nil || len(got.DenyPrefixes) != 0 {
					t.Fatalf("invalid input was stored: %+v", got)
				}
			})
		}
	})

	// The GET is admin only and does not expose another user's data.
	t.Run("non-admin read is forbidden", func(t *testing.T) {
		f := newFixture(t)
		admSeedAdmin(t, f)
		ck, _ := f.loginCSRF(t, "alice")
		if rec := get(t, f.mux, defaultsRoute, ck); rec.Code != http.StatusForbidden {
			t.Fatalf("non-admin get = %d %s, want 403", rec.Code, rec.Body.String())
		}
		if strings.Contains(get(t, f.mux, defaultsRoute, ck).Body.String(), "updated_by") {
			t.Fatal("a non-admin read leaks defaults metadata")
		}
	})
}
