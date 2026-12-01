package config

import (
	"fmt"
	"strings"
	"time"
)

// Retention settings. They bound how long recordings, transcripts, audit
// events and backups are kept. A per-user value can only shorten the admin
// maximum, which the storage layer enforces.
const (
	EnvRecordingRetentionDefaultDays  = "CALLHARBOR_RECORDING_RETENTION_DEFAULT_DAYS"
	EnvRecordingRetentionMaxDays      = "CALLHARBOR_RECORDING_RETENTION_MAX_DAYS"
	EnvTranscriptRetentionDefaultDays = "CALLHARBOR_TRANSCRIPT_RETENTION_DEFAULT_DAYS"
	EnvTranscriptRetentionMaxDays     = "CALLHARBOR_TRANSCRIPT_RETENTION_MAX_DAYS"
	EnvAuditRetentionDays             = "CALLHARBOR_AUDIT_RETENTION_DAYS"
	EnvRetentionInterval              = "CALLHARBOR_RETENTION_INTERVAL"
	EnvBackupRetentionDays            = "CALLHARBOR_BACKUP_RETENTION_DAYS"

	DefaultRecordingRetentionDays     = 30
	DefaultRecordingRetentionMaxDays  = 365
	DefaultTranscriptRetentionDays    = 90
	DefaultTranscriptRetentionMaxDays = 365
	DefaultAuditRetentionDays         = 365
	DefaultBackupRetentionDays        = 30
	MinRetentionDays                  = 1
	MaxRetentionDays                  = 3650
	DefaultRetentionInterval          = time.Hour
	MinRetentionInterval              = time.Minute
	MaxRetentionInterval              = 24 * time.Hour
)

// RetentionPolicy is the installation-wide retention policy. Day values are
// whole days in 1..3650. Each default is no greater than its maximum.
type RetentionPolicy struct {
	RecordingDefaultDays  int
	RecordingMaxDays      int
	TranscriptDefaultDays int
	TranscriptMaxDays     int
	AuditDays             int
	BackupDays            int
	// Interval is how often the in-process retention sweep runs.
	Interval time.Duration
}

// DefaultRetentionPolicy returns the retention policy with every default applied.
func DefaultRetentionPolicy() RetentionPolicy {
	return RetentionPolicy{
		RecordingDefaultDays:  DefaultRecordingRetentionDays,
		RecordingMaxDays:      DefaultRecordingRetentionMaxDays,
		TranscriptDefaultDays: DefaultTranscriptRetentionDays,
		TranscriptMaxDays:     DefaultTranscriptRetentionMaxDays,
		AuditDays:             DefaultAuditRetentionDays,
		BackupDays:            DefaultBackupRetentionDays,
		Interval:              DefaultRetentionInterval,
	}
}

// loadRetention reads the retention settings. Every problem is returned. A
// rejected value keeps its default, so one bad setting cannot mask another.
func loadRetention(getenv func(string) string) (RetentionPolicy, []error) {
	p := DefaultRetentionPolicy()
	var errs []error
	days := func(key string, dst *int) {
		v, err := intSetting(getenv, key, *dst, MinRetentionDays, MaxRetentionDays)
		if err != nil {
			errs = append(errs, err)
			return
		}
		*dst = v
	}
	days(EnvRecordingRetentionDefaultDays, &p.RecordingDefaultDays)
	days(EnvRecordingRetentionMaxDays, &p.RecordingMaxDays)
	days(EnvTranscriptRetentionDefaultDays, &p.TranscriptDefaultDays)
	days(EnvTranscriptRetentionMaxDays, &p.TranscriptMaxDays)
	days(EnvAuditRetentionDays, &p.AuditDays)
	days(EnvBackupRetentionDays, &p.BackupDays)

	if p.RecordingDefaultDays > p.RecordingMaxDays {
		errs = append(errs, fmt.Errorf("%s: must not exceed %s", EnvRecordingRetentionDefaultDays, EnvRecordingRetentionMaxDays))
	}
	if p.TranscriptDefaultDays > p.TranscriptMaxDays {
		errs = append(errs, fmt.Errorf("%s: must not exceed %s", EnvTranscriptRetentionDefaultDays, EnvTranscriptRetentionMaxDays))
	}

	if raw := strings.TrimSpace(getenv(EnvRetentionInterval)); raw != "" {
		d, err := time.ParseDuration(raw)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: must be a duration such as 1h", EnvRetentionInterval))
		case d < MinRetentionInterval || d > MaxRetentionInterval:
			errs = append(errs, fmt.Errorf("%s: must be between %s and %s", EnvRetentionInterval, MinRetentionInterval, MaxRetentionInterval))
		default:
			p.Interval = d
		}
	}
	return p, errs
}
