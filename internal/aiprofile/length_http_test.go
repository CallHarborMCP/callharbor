package aiprofile

import (
	"net/http"
	"strings"
	"testing"
)

// TestProfileLengthLimitsAreClientErrors: an over-long or blank field is a 400
// invalid_input. Before the storage checks it reached the database CHECK and
// returned 500 internal.
func TestProfileLengthLimitsAreClientErrors(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.Setup(t.Context(), "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")

	cases := []struct {
		name  string
		field string
		value string
	}{
		{"blank name", "name", ""},
		{"name over 128", "name", strings.Repeat("n", 129)},
		{"model over 256", "model", strings.Repeat("m", 257)},
		{"voice over 128", "voice", strings.Repeat("v", 129)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := validProfile()
			body[tc.field] = tc.value
			rec := f.call(t, http.MethodPost, "/api/ai-profiles", body, cookie, csrf)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"invalid_input"`) {
				t.Fatalf("body = %s, want invalid_input", rec.Body.String())
			}
		})
	}
}
