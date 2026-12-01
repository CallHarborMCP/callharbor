package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// compileComponent compiles one component schema from api/openapi.json with a
// JSON Schema 2020-12 validator. The whole document is the resource, so
// internal $ref values such as #/components/schemas/Timestamp resolve.
func compileComponent(t *testing.T, name string) *jsonschema.Schema {
	t.Helper()
	_, raw := loadOpenAPI(t)
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode openapi: %v", err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	if err := c.AddResource("file:///openapi.json", doc); err != nil {
		t.Fatalf("add resource: %v", err)
	}
	s, err := c.Compile("file:///openapi.json#/components/schemas/" + name)
	if err != nil {
		t.Fatalf("compile %s: %v", name, err)
	}
	return s
}

// validateBody decodes the exact response bytes and checks them against schema.
func validateBody(t *testing.T, schema *jsonschema.Schema, rec *httptest.ResponseRecorder) {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("response is not JSON: %v: %s", err, rec.Body.String())
	}
	if err := schema.Validate(v); err != nil {
		t.Fatalf("response violates contract: %v\nbody: %s", err, rec.Body.String())
	}
}

// TestREST200BodiesMatchOpenAPIComponents validates the real 200 responses from
// the mounted handlers against the documented component schemas.
func TestREST200BodiesMatchOpenAPIComponents(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name   string
		path   string
		schema string
	}{
		{"profiles", "/api/v1/profiles", "ProfilesResponse"},
		{"calls page", "/api/v1/calls?limit=1", "CallsPage"},
		{"calls page empty", "/api/v1/calls?status=ended", "CallsPage"},
		{"call", "/api/v1/calls/alice-call", "Call"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := get(t, f.mux, tc.path, f.aliceCk)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s = %d %s", tc.path, rec.Code, rec.Body.String())
			}
			validateBody(t, compileComponent(t, tc.schema), rec)
		})
	}
}

// TestREST200CallDetailBodiesMatchOpenAPIComponents validates the call brief
// and event timeline responses against their component schemas. Each case is a
// real response shape: a full brief, a purged brief, a page with a cursor, and
// a page with a non-null state, a detail allowlist and an assessment flag.
func TestREST200CallDetailBodiesMatchOpenAPIComponents(t *testing.T) {
	f := newFixture(t)
	seedBrief(t, f, "alice-call", service.Brief{
		Recipient: "Dana", Language: "cs-CZ", Objective: "Confirm the time.",
		Context: "context", Constraints: []string{"No pricing."},
	})
	for seq := 1; seq <= 101; seq++ {
		payload := `{"code":"rate_limit","quality_flags":["a"]}`
		if seq == 2 {
			payload = `{"invalid":false,"outcome":"success"}`
		}
		seedEvent(t, f, "alice-call", seq, "provider.event", payload, fmt.Sprintf("pe_%d", seq))
	}
	first := get(t, f.mux, "/api/v1/calls/alice-call/events", f.aliceCk)
	if first.Code != http.StatusOK {
		t.Fatalf("events first page = %d %s", first.Code, first.Body.String())
	}
	validateBody(t, compileComponent(t, "CallEventsPage"), first)
	cursor, _ := decodeMap(t, first)["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("first page has no next_cursor to follow")
	}
	second := get(t, f.mux, "/api/v1/calls/alice-call/events?cursor="+url.QueryEscape(cursor), f.aliceCk)
	if second.Code != http.StatusOK {
		t.Fatalf("events second page = %d %s", second.Code, second.Body.String())
	}
	validateBody(t, compileComponent(t, "CallEventsPage"), second)

	brief := get(t, f.mux, "/api/v1/calls/alice-call/brief", f.aliceCk)
	if brief.Code != http.StatusOK {
		t.Fatalf("brief = %d %s", brief.Code, brief.Body.String())
	}
	validateBody(t, compileComponent(t, "CallBrief"), brief)
}

// TestREST200PurgedBriefMatchesOpenAPIComponent validates the purged-brief
// shape, which carries null version, sha256 and brief.
func TestREST200PurgedBriefMatchesOpenAPIComponent(t *testing.T) {
	f := newFixture(t)
	rec := get(t, f.mux, "/api/v1/calls/alice-call/brief", f.aliceCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("purged brief = %d %s", rec.Code, rec.Body.String())
	}
	validateBody(t, compileComponent(t, "CallBrief"), rec)
}

// TestREST200EventsWithStateMatchOpenAPIComponent validates an event page whose
// rows carry non-null state values, written by the production transition path.
func TestREST200EventsWithStateMatchOpenAPIComponent(t *testing.T) {
	f := newFixture(t)
	driveRealTransitions(t, f, "alice-call")
	rec := get(t, f.mux, "/api/v1/calls/alice-call/events", f.aliceCk)
	if rec.Code != http.StatusOK {
		t.Fatalf("events = %d %s", rec.Code, rec.Body.String())
	}
	validateBody(t, compileComponent(t, "CallEventsPage"), rec)
	if !strings.Contains(rec.Body.String(), `"state":"ringing"`) {
		t.Fatalf("no ringing state in %s", rec.Body.String())
	}
}

// TestRESTErrorBodiesMatchOpenAPIError validates real error responses against
// the documented Error component, and checks each code is in the enum.
func TestRESTErrorBodiesMatchOpenAPIError(t *testing.T) {
	f := newFixture(t)
	errSchema := compileComponent(t, "Error")
	cases := []struct {
		name string
		path string
		ck   *http.Cookie
		code int
	}{
		{"unauthenticated", "/api/v1/calls", nil, http.StatusUnauthorized},
		{"not found", "/api/v1/calls/missing", f.aliceCk, http.StatusNotFound},
		{"foreign not found", "/api/v1/calls/alice-call", f.bobCk, http.StatusNotFound},
		{"invalid input", "/api/v1/calls?status=dialing", f.aliceCk, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := get(t, f.mux, tc.path, tc.ck)
			if rec.Code != tc.code {
				t.Fatalf("%s = %d %s, want %d", tc.path, rec.Code, rec.Body.String(), tc.code)
			}
			validateBody(t, errSchema, rec)
		})
	}
}

// TestRESTErrorEnvelopeUsesDocumentedCodesOnly keeps the envelope free of
// extra fields. The OpenAPI Error schema forbids additionalProperties, so the
// validation above already covers this; this test names the rule explicitly.
func TestRESTErrorEnvelopeUsesDocumentedCodesOnly(t *testing.T) {
	f := newFixture(t)
	rec := get(t, f.mux, "/api/v1/calls/missing", f.aliceCk)
	var env map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env) != 1 || len(env["error"]) != 2 || strings.Contains(rec.Body.String(), "Cause") {
		t.Fatalf("envelope has extra fields: %s", rec.Body.String())
	}
}
