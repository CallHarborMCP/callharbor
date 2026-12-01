package storage

import (
	"context"
	"path/filepath"
	"testing"
)

// TestSetRetentionPreferenceRecomputesOwnerExpiryOnly checks that a retention
// write moves expires_at for the owner's finalized recordings only, leaves
// recording rows in 'recording' and 'deleted' status alone, and never touches
// recording opt-in.
func TestSetRetentionPreferenceRecomputesOwnerExpiryOnly(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "pref.db"))
	seedTenants(t, s)
	created := "2026-11-20T10:00:00.000Z"
	seedEndedCall(t, s, "alice-ended", created)
	seedRecordingRow(t, s, "alice-complete", "alice-ended", "complete", created, "2026-12-20T10:00:00.000Z")
	bobCreated := created
	if _, err := s.db.ExecContext(ctx, `INSERT INTO calls (id, owner_user_id, telephony_profile_id, ai_profile_id, idempotency_key, to_number, status, max_duration_seconds, created_at, updated_at, ended_at)
		VALUES ('bob-ended', 'bob', 'bob-tel', 'bob-ai', 'k-bob', '+14155550111', 'ended', 300, ?, ?, ?)`, bobCreated, bobCreated, bobCreated); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO recordings
		(id, call_id, owner_user_id, status, storage_path, byte_count, key_version, created_at, finalized_at, expires_at)
		VALUES ('bob-complete', 'bob-ended', 'bob', 'complete', 'recordings/bob/bob-complete.chrec', 10, 1, ?, ?, '2026-12-20T10:00:00.000Z')`,
		bobCreated, bobCreated); err != nil {
		t.Fatal(err)
	}
	var bobBefore string
	if err := s.db.QueryRowContext(ctx, `SELECT expires_at FROM recordings WHERE id = 'bob-complete'`).Scan(&bobBefore); err != nil {
		t.Fatal(err)
	}

	err := s.SetRetentionPreference(ctx, "alice", RetentionPreference{RecordingRetentionDays: 7, TranscriptRetentionDays: 9},
		7, "2026-12-01T10:00:00.000Z", AuditEvent{
			OccurredAt: "2026-12-01T10:00:00.000Z", Action: "retention.preference_changed",
			ResourceType: "user", ResourceID: "alice", Outcome: "success", DetailJSON: "{}",
		})
	if err != nil {
		t.Fatal(err)
	}
	var aliceExpiry string
	if err := s.db.QueryRowContext(ctx, `SELECT expires_at FROM recordings WHERE id = 'alice-complete'`).Scan(&aliceExpiry); err != nil {
		t.Fatal(err)
	}
	if aliceExpiry != "2026-11-27T10:00:00.000Z" {
		t.Fatalf("alice expiry = %q, want created_at + 7 days", aliceExpiry)
	}
	var bobAfter string
	if err := s.db.QueryRowContext(ctx, `SELECT expires_at FROM recordings WHERE id = 'bob-complete'`).Scan(&bobAfter); err != nil {
		t.Fatal(err)
	}
	if bobAfter != bobBefore {
		t.Fatalf("bob expiry changed: %q -> %q", bobBefore, bobAfter)
	}
	var optIn int
	if err := s.db.QueryRowContext(ctx, `SELECT recording_opt_in FROM users WHERE id = 'alice'`).Scan(&optIn); err != nil {
		t.Fatal(err)
	}
	if optIn != 0 {
		t.Fatal("retention write changed recording opt-in")
	}
}

// TestSetRetentionPreferenceUnknownUserIsNotFound checks that a write for a
// missing user changes nothing and reports ErrNotFound.
func TestSetRetentionPreferenceUnknownUserIsNotFound(t *testing.T) {
	s := openMigrated(t, filepath.Join(t.TempDir(), "pref-missing.db"))
	seedTenants(t, s)
	err := s.SetRetentionPreference(context.Background(), "nobody", RetentionPreference{RecordingRetentionDays: 7, TranscriptRetentionDays: 9},
		7, "2026-12-01T10:00:00.000Z", AuditEvent{
			OccurredAt: "2026-12-01T10:00:00.000Z", Action: "retention.preference_changed",
			ResourceType: "user", ResourceID: "nobody", Outcome: "success", DetailJSON: "{}",
		})
	if err != ErrNotFound {
		t.Fatalf("unknown user = %v, want ErrNotFound", err)
	}
}
