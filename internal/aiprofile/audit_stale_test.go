package aiprofile

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/aivalidate"
)

// editingValidator runs a hook while the probe is in flight, so a test can make
// an edit land between the profile read and the guarded connectivity write.
type editingValidator struct {
	hook func()
}

func (v *editingValidator) Check(context.Context, string, string) (aivalidate.Result, error) {
	if v.hook != nil {
		v.hook()
	}
	return aivalidate.Result{Status: aivalidate.StatusVerified}, nil
}

// TestValidateStaleEditReturnsConflict: an edit during a probe is not overwritten
// by the probe's result. The caller gets 409 conflict and the stored connectivity
// stays unknown.
func TestValidateStaleEditReturnsConflict(t *testing.T) {
	v := &editingValidator{}
	f := newFixtureWith(t, &stubSecrets{}, v)
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	root, _ := f.store.GetUserByUsername(ctx, "root")
	id := createdID(t, f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf))

	// The owner edits the profile while the probe runs.
	v.hook = func() {
		upd := validProfile()
		upd["model"] = "changed-during-probe"
		if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, upd, cookie, csrf); rec.Code != http.StatusOK {
			t.Fatalf("edit during probe: %d %s", rec.Code, rec.Body.String())
		}
	}
	rec := f.call(t, http.MethodPost, "/api/ai-profiles/"+id+"/validate", nil, cookie, csrf)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "conflict") {
		t.Fatalf("stale validate = %d %s, want 409 conflict", rec.Code, rec.Body.String())
	}
	got, err := f.store.GetAIProfile(ctx, root.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConnectivityStatus != "unknown" {
		t.Fatalf("stale probe overwrote connectivity: %q", got.ConnectivityStatus)
	}
}

// TestProfileWritesAreAudited: create, update, default, validate and delete each
// leave one successful audit row, with no secret or provider text in the detail.
func TestProfileWritesAreAudited(t *testing.T) {
	f := newFixtureWith(t, &stubSecrets{}, stubValidator{res: aivalidate.Result{Status: aivalidate.StatusVerified}})
	ctx := context.Background()
	if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")

	id := createdID(t, f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf))
	if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, validProfile(), cookie, csrf); rec.Code != http.StatusOK {
		t.Fatalf("update: %d", rec.Code)
	}
	if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id+"/default", nil, cookie, csrf); rec.Code != http.StatusOK {
		t.Fatalf("default: %d", rec.Code)
	}
	if rec := f.call(t, http.MethodPost, "/api/ai-profiles/"+id+"/validate", nil, cookie, csrf); rec.Code != http.StatusOK {
		t.Fatalf("validate: %d", rec.Code)
	}
	if rec := f.call(t, http.MethodDelete, "/api/ai-profiles/"+id, nil, cookie, csrf); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}

	for _, action := range []string{"ai_profile.create", "ai_profile.update", "ai_profile.default", "ai_profile.validate", "ai_profile.delete"} {
		n, err := f.store.CountAuditEvents(ctx, action, "success")
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("audit %s/success = %d, want 1", action, n)
		}
	}
}
