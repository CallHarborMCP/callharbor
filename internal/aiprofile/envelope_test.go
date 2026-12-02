package aiprofile

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/service"
)

// enumCodes are the only error codes the v1 envelope may carry. They match the
// documented ErrorCode enum in api/openapi.json.
var enumCodes = map[string]bool{
	string(service.CodeUnauthenticated): true, string(service.CodeForbidden): true,
	string(service.CodeInsufficientScope): true, string(service.CodeNotFound): true,
	string(service.CodeInvalidInput): true, string(service.CodeConflict): true,
	string(service.CodeUnavailable): true, string(service.CodeRateLimited): true,
	string(service.CodeInternal): true,
}

// decodeEnvelope parses an error body and returns its code and message.
func decodeEnvelope(t *testing.T, body string) (string, string) {
	t.Helper()
	var out struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return out.Error.Code, out.Error.Message
}

// TestErrorEnvelopeUsesV1Vocabulary drives real error paths through the mux.
// Every error body must be {error:{code,message}} with a code from the
// ErrorCode enum and a fixed, non-empty message. The legacy codes in_use,
// csrf_invalid, secrets_unavailable, validation_unavailable and invalid_json must
// not appear.
func TestErrorEnvelopeUsesV1Vocabulary(t *testing.T) {
	f := newFixtureWith(t, nil, nil)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")

	cases := []struct {
		name     string
		rec      func() (int, string)
		wantCode string
	}{
		{"unauthenticated", func() (int, string) {
			r := f.call(t, http.MethodGet, "/api/ai-profiles", nil, nil, "")
			return r.Code, r.Body.String()
		}, "unauthenticated"},
		{"csrf", func() (int, string) {
			r := f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, "wrong")
			return r.Code, r.Body.String()
		}, "forbidden"},
		{"not found", func() (int, string) {
			r := f.call(t, http.MethodGet, "/api/ai-profiles/missing", nil, cookie, csrf)
			return r.Code, r.Body.String()
		}, "not_found"},
		{"bad body", func() (int, string) {
			body := validProfile()
			body["unknown_field"] = true
			r := f.call(t, http.MethodPost, "/api/ai-profiles", body, cookie, csrf)
			return r.Code, r.Body.String()
		}, "invalid_input"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, body := c.rec()
			code, msg := decodeEnvelope(t, body)
			if !enumCodes[code] {
				t.Fatalf("status %d code %q is not in the ErrorCode enum", status, code)
			}
			if code != c.wantCode {
				t.Fatalf("code = %q, want %q", code, c.wantCode)
			}
			if msg == "" {
				t.Fatalf("error %q has no message", code)
			}
		})
	}
}

// TestValidationUnavailableIsUnavailable: with no validator configured, the
// validate route answers the enum code unavailable, not validation_unavailable.
func TestValidationUnavailableIsUnavailable(t *testing.T) {
	f := newFixtureWith(t, &stubSecrets{}, nil)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	rec := f.call(t, http.MethodPost, "/api/ai-profiles/x/validate", nil, cookie, csrf)
	code, msg := decodeEnvelope(t, rec.Body.String())
	if rec.Code != http.StatusServiceUnavailable || code != "unavailable" || msg == "" {
		t.Fatalf("validation disabled = %d %s, want 503 unavailable with a message", rec.Code, rec.Body.String())
	}
}
