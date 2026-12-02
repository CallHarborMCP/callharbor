package aiprofile

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/identity"
	"github.com/CallHarborMCP/callharbor/internal/storage"

	_ "modernc.org/sqlite"
)

// TestValidateRaceAuditMatchesTelephony: a validation that loses the stale-edit
// race is audited as a failed ai_profile.validate with the fixed detail
// telephonyprofile uses. Nothing from the probe or the provider is recorded.
func TestValidateRaceAuditMatchesTelephony(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "audit.db")
	store, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC) }
	svc, err := identity.NewService(store, now)
	if err != nil {
		t.Fatal(err)
	}
	v := &editingValidator{}
	authH := identity.NewHandler(svc)
	mux := http.NewServeMux()
	authH.Register(mux)
	NewHandler(authH, store, &stubSecrets{}, v, now).Register(mux)
	f := fixture{mux: mux, store: store, svc: svc}

	if _, err := svc.Setup(ctx, "root", pwAdmin); err != nil {
		t.Fatal(err)
	}
	cookie, csrf := f.login(t, "root")
	id := createdID(t, f.call(t, http.MethodPost, "/api/ai-profiles", validProfile(), cookie, csrf))

	v.hook = func() {
		upd := validProfile()
		upd["model"] = "changed-during-probe"
		f.call(t, http.MethodPut, "/api/ai-profiles/"+id, upd, cookie, csrf)
	}
	if rec := f.call(t, http.MethodPost, "/api/ai-profiles/"+id+"/validate", nil, cookie, csrf); rec.Code != http.StatusConflict {
		t.Fatalf("stale validate = %d, want 409", rec.Code)
	}

	// Read the audit row through a second handle on the same database file.
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var outcome, detail string
	if err := db.QueryRowContext(ctx,
		`SELECT outcome, detail_json FROM audit_events WHERE action = 'ai_profile.validate' AND resource_id = ? ORDER BY occurred_at DESC LIMIT 1`,
		id).Scan(&outcome, &detail); err != nil {
		t.Fatal(err)
	}
	if outcome != "failed" {
		t.Fatalf("race audit outcome = %q, want failed", outcome)
	}
	if want := `{"reason":"changed_during_validation"}`; detail != want {
		t.Fatalf("race audit detail = %q, want %q", detail, want)
	}
}
