package storage

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
)

func TestLatestSchemaVersionMatchesMigrated(t *testing.T) {
	latest, err := LatestSchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	current, err := s.SchemaVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if latest != current || latest < 1 {
		t.Fatalf("LatestSchemaVersion = %d, migrated schema = %d", latest, current)
	}
}

func TestListAllSecretRowsReturnsCiphertextForEveryOwner(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedTenants(t, s)

	rows, err := s.ListAllSecretRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
		if len(r.Ciphertext) == 0 || len(r.Nonce) == 0 {
			t.Fatalf("row %s has no ciphertext or nonce", r.ID)
		}
	}
	want := []string{"alice-ai-key", "alice-key", "bob-ai-key", "bob-key"}
	if !slices.Equal(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestListRecordingFileRowsExcludesDeleted(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedTenants(t, s)

	// A row in 'recording' status with no finalize yet still points at a file.
	if err := s.InsertRecording(ctx, testRecordingRow("rec-live")); err != nil {
		t.Fatal(err)
	}
	ok, err := s.FinalizeRecording(ctx, RecordingFinal{
		ID: "rec-live", Status: RecordingStatusComplete, ByteCount: 10, DurationMS: 1,
		SHA256:      "ab00000000000000000000000000000000000000000000000000000000000000",
		FinalizedAt: testTime, ExpiresAt: testTime,
	})
	if err != nil || !ok {
		t.Fatalf("finalize: wrote=%v err=%v", ok, err)
	}
	if err := s.MarkRecordingDeleted(ctx, "rec-live"); err != nil {
		t.Fatal(err)
	}

	// The deleted row keeps its metadata, but no file remains for backup to copy.
	rows, err := s.ListRecordingFileRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Status == RecordingStatusDeleted {
			t.Fatalf("deleted row %s listed", r.ID)
		}
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %+v, want none (the only row is deleted)", rows)
	}
}

func TestListRecordingFileRowsIncludesRecordingStatus(t *testing.T) {
	ctx := context.Background()
	s := openMigrated(t, filepath.Join(t.TempDir(), "db.sqlite"))
	seedTenants(t, s)
	if err := s.InsertRecording(ctx, testRecordingRow("rec-open")); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListRecordingFileRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "rec-open" || rows[0].Status != RecordingStatusRecording {
		t.Fatalf("rows = %+v, want one 'recording' row", rows)
	}
	if rows[0].StoragePath != "recordings/alice/rec-open.chrec" || rows[0].KeyVersion != 1 {
		t.Fatalf("row = %+v", rows[0])
	}
}
