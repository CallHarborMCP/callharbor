package aiprofile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

// reviewTestKey is a fake API key built at run time, so no literal key appears
// in source.
var reviewTestKey = "sk-" + strings.Repeat("0", 6) + "-review"

// TestNonJSONBodyIsBadRequest: a non-JSON content type is 400 invalid_input, the
// same status telephony uses, and no OpenAPI operation lists 415.
func TestNonJSONBodyIsBadRequest(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/ai-profiles", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-JSON content type = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if code, _ := decodeEnvelope(t, rec.Body.String()); code != "invalid_input" {
		t.Fatalf("code = %q, want invalid_input", code)
	}
}

// TestHandshakeTimeoutZeroIsRefused: an explicit 0 is out of range and is 400.
// Only an omitted value takes the default of 10.
func TestHandshakeTimeoutZeroIsRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")

	body := validProfile()
	body["handshake_timeout_seconds"] = 0
	rec := f.call(t, http.MethodPost, "/api/v1/ai-profiles", body, cookie, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("timeout 0 = %d %s, want 400", rec.Code, rec.Body.String())
	}

	omitted := validProfile()
	delete(omitted, "handshake_timeout_seconds")
	rec = f.call(t, http.MethodPost, "/api/v1/ai-profiles", omitted, cookie, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("omitted timeout = %d %s, want 201", rec.Code, rec.Body.String())
	}
	var made struct {
		HandshakeTimeoutSeconds int `json:"handshake_timeout_seconds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil || made.HandshakeTimeoutSeconds != 10 {
		t.Fatalf("default timeout = %d (%v), want 10", made.HandshakeTimeoutSeconds, err)
	}
}

// TestSecretPutFailureIsClassified: an invalid secret is 400, but any other
// secret write failure is an opaque 500 internal that is logged with its cause.
func TestSecretPutFailureIsClassified(t *testing.T) {
	ctx := context.Background()

	invalid := newFixtureWith(t, &stubSecrets{failWith: secrets.ErrInvalidSecret}, nil)
	if _, err := invalid.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := invalid.login(t, "root")
	body := validProfile()
	body["api_key"] = reviewTestKey
	if rec := invalid.call(t, http.MethodPost, "/api/v1/ai-profiles", body, cookie, csrf); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid secret = %d %s, want 400", rec.Code, rec.Body.String())
	}

	broken := newFixtureWith(t, &stubSecrets{failWith: errors.New("disk path /data/secret.db exploded")}, nil)
	if _, err := broken.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf = broken.login(t, "root")
	rec := broken.call(t, http.MethodPost, "/api/v1/ai-profiles", body, cookie, csrf)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("store failure = %d %s, want 500", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret.db") {
		t.Fatalf("store failure text leaked: %s", rec.Body.String())
	}
}

// TestInstallationValidationCapIsRateLimitedWithBusyMessage: the installation
// cap returns 429 rate_limited with its own message, distinct from the
// per-owner message.
func TestInstallationValidationCapIsRateLimitedWithBusyMessage(t *testing.T) {
	s := newInflightSet()
	for i := 0; i < maxInstallationValidations; i++ {
		if _, ok := s.acquire(string(rune('a' + i))); !ok {
			t.Fatalf("slot %d refused before the cap", i)
		}
	}
	if _, ok := s.acquire("owner-ninth"); ok {
		t.Fatal("ninth validation admitted")
	}
	rec := httptest.NewRecorder()
	writeError(rec, http.StatusTooManyRequests, "rate_limited", msgInstallationBusy)
	code, msg := decodeEnvelope(t, rec.Body.String())
	if code != "rate_limited" || msg != "The server is busy checking connections. Try again shortly." {
		t.Fatalf("cap response = %q %q", code, msg)
	}
	if msg == msgValidationRunning {
		t.Fatal("installation cap reuses the per-owner message")
	}
}

// TestInstallationCapHandlerUsesBusyMessage drives the real validate route with
// the installation cap full and checks the response.
func TestInstallationCapHandlerUsesBusyMessage(t *testing.T) {
	f := newFixtureWith(t, nil, &stubValidator{})
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	id := createdID(t, f.call(t, http.MethodPost, "/api/v1/ai-profiles", validProfile(), cookie, csrf))

	// Fill every installation slot with other owners.
	for i := 0; i < maxInstallationValidations; i++ {
		if _, ok := f.inflight.acquire("other-" + string(rune('a'+i))); !ok {
			t.Fatalf("slot %d refused", i)
		}
	}
	rec := f.call(t, http.MethodPost, "/api/v1/ai-profiles/"+id+"/validate", nil, cookie, csrf)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("full installation = %d %s, want 429", rec.Code, rec.Body.String())
	}
	if _, msg := decodeEnvelope(t, rec.Body.String()); msg != msgInstallationBusy {
		t.Fatalf("message = %q, want the installation-busy message", msg)
	}
}

// TestServerErrorsAreLogged: an internal failure on an AI route writes its cause
// to the logger, and the response body holds only the fixed message.
func TestServerErrorsAreLogged(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))

	f := newFixtureLogged(t, &stubSecrets{failWith: errors.New("disk path /data/secret.db exploded")}, nil, logger)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	body := validProfile()
	body["api_key"] = reviewTestKey
	rec := f.call(t, http.MethodPost, "/api/v1/ai-profiles", body, cookie, csrf)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if !strings.Contains(logs.String(), "secret.db exploded") {
		t.Fatalf("cause not logged: %s", logs.String())
	}
	if strings.Contains(logs.String(), reviewTestKey) {
		t.Fatal("log holds the submitted key")
	}
	if strings.Contains(rec.Body.String(), "secret.db") {
		t.Fatalf("cause leaked to the response: %s", rec.Body.String())
	}
}
