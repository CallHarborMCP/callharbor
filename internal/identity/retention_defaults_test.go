package identity

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/storage"
	_ "modernc.org/sqlite"
)

// TestNewUsersGetConfiguredRetentionAndOptInOff checks that setup and
// admin-created users are written with the configured retention defaults and
// with recording opt-in OFF, whatever the configuration says.
func TestNewUsersGetConfiguredRetentionAndOptInOff(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "defaults.db")
	store, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	clk := &clock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	svc, err := NewService(store, clk.now)
	if err != nil {
		t.Fatal(err)
	}
	svc.WithRetentionDefaults(7, 14)

	admin, err := svc.Setup(ctx, "root", "correct-horse-battery")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	p := &Principal{User: admin}
	if _, err := svc.CreateUser(ctx, p, "alice", "staple-battery-horse", RoleUser); err != nil {
		t.Fatalf("create user: %v", err)
	}

	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, `SELECT username, recording_opt_in, recording_retention_days, transcript_retention_days FROM users`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	seen := 0
	for rows.Next() {
		var name string
		var optIn, rec, tr int
		if err := rows.Scan(&name, &optIn, &rec, &tr); err != nil {
			t.Fatal(err)
		}
		seen++
		if optIn != 0 {
			t.Fatalf("%s recording_opt_in = %d, want 0", name, optIn)
		}
		if rec != 7 || tr != 14 {
			t.Fatalf("%s retention = %d/%d, want 7/14", name, rec, tr)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if seen != 2 {
		t.Fatalf("users = %d, want 2", seen)
	}
}

// TestRetentionDefaultsOutOfRangeAreIgnored checks that an invalid value
// cannot write an invalid row: the built-in default applies instead.
func TestRetentionDefaultsOutOfRangeAreIgnored(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "range.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc, err := NewService(store, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	svc.WithRetentionDefaults(0, 9999)
	if rec, tr := svc.newUserRetention(); rec != 30 || tr != 90 {
		t.Fatalf("retention = %d/%d, want 30/90", rec, tr)
	}
}
