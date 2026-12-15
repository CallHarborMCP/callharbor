package aiprofile

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/aivalidate"
	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// newOwnershipFixture builds the routes with a sealer that writes real secret
// rows, as the production secrets service does.
func newOwnershipFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixtureWith(t, nil, stubValidator{res: aivalidate.Result{Status: aivalidate.StatusVerified}})
	mux := http.NewServeMux()
	identity.NewHandler(f.svc).Register(mux)
	NewHandler(identity.NewHandler(f.svc), f.store, &rowSealer{f: f},
		stubValidator{res: aivalidate.Result{Status: aivalidate.StatusVerified}},
		func() time.Time { return time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC) }).Register(mux)
	f.mux = mux
	return f
}

// rowSealer stores each key as a real ai_api_key secret row, as the production
// secrets service does. The profile write checks that the row exists, so a stub
// that only returns an id would make every key write fail.
type rowSealer struct {
	f fixture
	n int
}

// Put receives the owner's user id, as the handler passes it.
func (s *rowSealer) Put(ctx context.Context, owner, name, purpose string, _ []byte) (string, error) {
	s.n++
	id := "sealed-" + name + "-" + string(rune('a'+s.n))
	if err := s.f.store.InsertSecret(ctx, storage.Secret{
		ID: id, OwnerUserID: owner, Name: name, Purpose: purpose,
		Ciphertext: []byte{1}, Nonce: make([]byte, 12), KeyVersion: 1, CreatedAt: "2026-11-24T10:00:00.000Z",
	}); err != nil {
		return "", err
	}
	return id, nil
}

// secretExists reports whether the owner still has the secret row.
func secretExists(t *testing.T, f fixture, owner, id string) bool {
	t.Helper()
	u, err := f.store.GetUserByUsername(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.store.GetSecret(context.Background(), u.ID, id)
	if err == nil {
		return true
	}
	if errors.Is(err, storage.ErrNotFound) {
		return false
	}
	t.Fatal(err)
	return false
}

// TestKeyOwnershipOnReplaceClearDelete: a key the profile route sealed is removed
// when the profile stops using it (replace, clear, delete). A key bound through
// api_secret_id is the caller's and is never removed by these paths.
func TestKeyOwnershipOnReplaceClearDelete(t *testing.T) {
	ctx := context.Background()

	t.Run("owned key removed on replace", func(t *testing.T) {
		f := newOwnershipFixture(t)
		if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
			t.Fatal(err)
		}
		cookie, csrf := f.login(t, "root")
		body := validProfile()
		body["api_key"] = "sk-owned-replace-1"
		rec := f.call(t, http.MethodPost, "/api/ai-profiles", body, cookie, csrf)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
		}
		id := createdID(t, rec)
		root, _ := f.store.GetUserByUsername(ctx, "root")
		before, _ := f.store.GetAIProfile(ctx, root.ID, id)
		if !before.APIKeyOwned || before.APISecretID == "" {
			t.Fatalf("sealed key not marked owned: %+v", before)
		}
		upd := validProfile()
		upd["api_key"] = "sk-owned-replace-2"
		if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, upd, cookie, csrf); rec.Code != http.StatusOK {
			t.Fatalf("replace: %d %s", rec.Code, rec.Body.String())
		}
		if secretExists(t, f, "root", before.APISecretID) {
			t.Fatal("owned key survived replace")
		}
	})

	t.Run("owned key removed on clear", func(t *testing.T) {
		f := newOwnershipFixture(t)
		if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
			t.Fatal(err)
		}
		cookie, csrf := f.login(t, "root")
		body := validProfile()
		body["api_key"] = "sk-owned-clear-1"
		rec := f.call(t, http.MethodPost, "/api/ai-profiles", body, cookie, csrf)
		id := createdID(t, rec)
		root, _ := f.store.GetUserByUsername(ctx, "root")
		before, _ := f.store.GetAIProfile(ctx, root.ID, id)
		upd := validProfile()
		upd["api_secret_id"] = nil
		if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, upd, cookie, csrf); rec.Code != http.StatusOK {
			t.Fatalf("clear: %d %s", rec.Code, rec.Body.String())
		}
		if secretExists(t, f, "root", before.APISecretID) {
			t.Fatal("owned key survived clear")
		}
	})

	t.Run("owned key removed on delete", func(t *testing.T) {
		f := newOwnershipFixture(t)
		if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
			t.Fatal(err)
		}
		cookie, csrf := f.login(t, "root")
		body := validProfile()
		body["api_key"] = "sk-owned-delete-1"
		rec := f.call(t, http.MethodPost, "/api/ai-profiles", body, cookie, csrf)
		id := createdID(t, rec)
		root, _ := f.store.GetUserByUsername(ctx, "root")
		before, _ := f.store.GetAIProfile(ctx, root.ID, id)
		if rec := f.call(t, http.MethodDelete, "/api/ai-profiles/"+id, nil, cookie, csrf); rec.Code != http.StatusNoContent {
			t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
		}
		if secretExists(t, f, "root", before.APISecretID) {
			t.Fatal("owned key survived delete")
		}
	})

	t.Run("bound key kept on replace, clear and delete", func(t *testing.T) {
		f := newOwnershipFixture(t)
		if _, err := f.svc.Setup(ctx, "root", pwAdmin); err != nil {
			t.Fatal(err)
		}
		cookie, csrf := f.login(t, "root")
		seedAIKey(t, f, "root", "user-bound-key")

		// Bind the caller's own secret explicitly.
		body := validProfile()
		body["api_secret_id"] = "user-bound-key"
		rec := f.call(t, http.MethodPost, "/api/ai-profiles", body, cookie, csrf)
		if rec.Code != http.StatusCreated {
			t.Fatalf("bind: %d %s", rec.Code, rec.Body.String())
		}
		id := createdID(t, rec)
		root, _ := f.store.GetUserByUsername(ctx, "root")
		bound, _ := f.store.GetAIProfile(ctx, root.ID, id)
		if bound.APIKeyOwned {
			t.Fatal("explicitly bound key marked owned")
		}

		// Replace with a plaintext key: the bound secret must survive.
		repl := validProfile()
		repl["api_key"] = "sk-replace-over-bound"
		if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, repl, cookie, csrf); rec.Code != http.StatusOK {
			t.Fatalf("replace bound: %d %s", rec.Code, rec.Body.String())
		}
		if !secretExists(t, f, "root", "user-bound-key") {
			t.Fatal("bound key deleted on replace")
		}

		// Rebind explicitly, then clear: the bound secret must survive clear.
		rebind := validProfile()
		rebind["api_secret_id"] = "user-bound-key"
		if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, rebind, cookie, csrf); rec.Code != http.StatusOK {
			t.Fatalf("rebind: %d %s", rec.Code, rec.Body.String())
		}
		cleared := validProfile()
		cleared["api_secret_id"] = nil
		if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, cleared, cookie, csrf); rec.Code != http.StatusOK {
			t.Fatalf("clear bound: %d %s", rec.Code, rec.Body.String())
		}
		if !secretExists(t, f, "root", "user-bound-key") {
			t.Fatal("bound key deleted on clear")
		}

		// Rebind and delete the profile: the bound secret must survive delete.
		if rec := f.call(t, http.MethodPut, "/api/ai-profiles/"+id, rebind, cookie, csrf); rec.Code != http.StatusOK {
			t.Fatalf("rebind again: %d %s", rec.Code, rec.Body.String())
		}
		if rec := f.call(t, http.MethodDelete, "/api/ai-profiles/"+id, nil, cookie, csrf); rec.Code != http.StatusNoContent {
			t.Fatalf("delete bound: %d %s", rec.Code, rec.Body.String())
		}
		if !secretExists(t, f, "root", "user-bound-key") {
			t.Fatal("bound key deleted on profile delete")
		}
	})
}
