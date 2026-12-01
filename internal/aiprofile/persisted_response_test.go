package aiprofile

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/aivalidate"
)

// decodeProfile parses a profile response body into a generic map so the test
// checks the wire fields the client sees.
func decodeProfile(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode profile: %v: %s", err, body)
	}
	return out
}

// TestCreateResponseReflectsPersistedRow: the create response must match the
// stored row. The first profile of an owner is the default, and a new profile
// starts with connectivity unknown and no reason. The handler's in-memory struct
// does not set is_default, so this fails until the response is re-read.
func TestCreateResponseReflectsPersistedRow(t *testing.T) {
	f := newFixtureWith(t, nil, stubValidator{res: aivalidate.Result{Status: aivalidate.StatusVerified}})
	if _, err := f.svc.Setup(t.Context(), "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")

	rec := f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	got := decodeProfile(t, rec.Body.Bytes())
	if got["is_default"] != true {
		t.Errorf("create is_default = %v, want true for the first profile", got["is_default"])
	}
	if got["connectivity_status"] != "unknown" {
		t.Errorf("create connectivity_status = %v, want unknown", got["connectivity_status"])
	}
	if got["connectivity_reason"] != "" {
		t.Errorf("create connectivity_reason = %v, want empty", got["connectivity_reason"])
	}
}

// TestUpdateResponseReflectsPersistedRow: an update resets connectivity to
// unknown in storage. The update response must say unknown, not the verified
// status that the profile had before the edit.
func TestUpdateResponseReflectsPersistedRow(t *testing.T) {
	f := newFixtureWith(t, nil, stubValidator{res: aivalidate.Result{Status: aivalidate.StatusVerified}})
	if _, err := f.svc.Setup(t.Context(), "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")

	created := f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	id, _ := decodeProfile(t, created.Body.Bytes())["id"].(string)

	val := f.call(t, http.MethodPost, "/api/ai-profiles/"+id+"/validate", nil, cookie, csrf)
	if val.Code != http.StatusOK {
		t.Fatalf("validate: %d %s", val.Code, val.Body.String())
	}

	upd := validProfile()
	upd["model"] = "changed-model"
	rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, upd, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
	}
	got := decodeProfile(t, rec.Body.Bytes())
	if got["connectivity_status"] != "unknown" {
		t.Errorf("update connectivity_status = %v, want unknown after an edit", got["connectivity_status"])
	}
	if got["model"] != "changed-model" {
		t.Errorf("update model = %v, want changed-model", got["model"])
	}
	if got["is_default"] != true {
		t.Errorf("update is_default = %v, want true (stored value)", got["is_default"])
	}
}
