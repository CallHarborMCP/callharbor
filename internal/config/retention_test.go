package config

import (
	"strings"
	"testing"
	"time"
)

func TestRetentionDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := DefaultRetentionPolicy()
	if cfg.Retention != want {
		t.Fatalf("Retention = %+v, want %+v", cfg.Retention, want)
	}
	if want.RecordingDefaultDays != 30 || want.RecordingMaxDays != 365 || want.TranscriptDefaultDays != 90 ||
		want.TranscriptMaxDays != 365 || want.AuditDays != 365 || want.BackupDays != 30 || want.Interval != time.Hour {
		t.Fatalf("defaults = %+v", want)
	}
}

func TestRetentionValidOverrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		EnvRecordingRetentionDefaultDays:  "7",
		EnvRecordingRetentionMaxDays:      "60",
		EnvTranscriptRetentionDefaultDays: "14",
		EnvTranscriptRetentionMaxDays:     "3650",
		EnvAuditRetentionDays:             "400",
		EnvBackupRetentionDays:            "3",
		EnvRetentionInterval:              "5m",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := RetentionPolicy{
		RecordingDefaultDays: 7, RecordingMaxDays: 60, TranscriptDefaultDays: 14,
		TranscriptMaxDays: 3650, AuditDays: 400, BackupDays: 3, Interval: 5 * time.Minute,
	}
	if cfg.Retention != want {
		t.Fatalf("Retention = %+v, want %+v", cfg.Retention, want)
	}
}

func TestRetentionRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
	}{
		{"zero days", map[string]string{EnvAuditRetentionDays: "0"}},
		{"too many days", map[string]string{EnvBackupRetentionDays: "3651"}},
		{"not a number", map[string]string{EnvRecordingRetentionMaxDays: "many"}},
		{"recording default above max", map[string]string{EnvRecordingRetentionDefaultDays: "400"}},
		{"transcript default above max", map[string]string{EnvTranscriptRetentionMaxDays: "10", EnvTranscriptRetentionDefaultDays: "11"}},
		{"interval too short", map[string]string{EnvRetentionInterval: "30s"}},
		{"interval too long", map[string]string{EnvRetentionInterval: "25h"}},
		{"interval not a duration", map[string]string{EnvRetentionInterval: "hourly"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Load(env(tt.values)); err == nil {
				t.Fatalf("Load accepted %v", tt.values)
			}
		})
	}
}

func TestRetentionReportsEveryProblem(t *testing.T) {
	_, err := Load(env(map[string]string{
		EnvAuditRetentionDays:  "0",
		EnvBackupRetentionDays: "x",
		EnvRetentionInterval:   "1s",
	}))
	if err == nil {
		t.Fatal("Load accepted three invalid retention settings")
	}
	for _, key := range []string{EnvAuditRetentionDays, EnvBackupRetentionDays, EnvRetentionInterval} {
		if !strings.Contains(err.Error(), key) {
			t.Fatalf("error %q omits %s", err.Error(), key)
		}
	}
}
