package aiprofile

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

// TestHeaderCountIsBounded: more than 16 headers is refused with 400
// invalid_input, matching the documented maxProperties of 16. Exactly 16 is
// accepted.
func TestHeaderCountIsBounded(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")

	headers := func(n int) map[string]string {
		h := map[string]string{}
		for i := 0; i < n; i++ {
			h[fmt.Sprintf("X-H%02d", i)] = "v"
		}
		return h
	}

	over := validProfile()
	over["headers"] = headers(17)
	if rec := f.call(t, http.MethodPost, "/api/v1/ai-profiles", over, cookie, csrf); rec.Code != http.StatusBadRequest {
		t.Fatalf("17 headers = %d %s, want 400", rec.Code, rec.Body.String())
	}

	exact := validProfile()
	exact["name"] = "Sixteen"
	exact["headers"] = headers(16)
	if rec := f.call(t, http.MethodPost, "/api/v1/ai-profiles", exact, cookie, csrf); rec.Code != http.StatusCreated {
		t.Fatalf("16 headers = %d %s, want 201", rec.Code, rec.Body.String())
	}
}
