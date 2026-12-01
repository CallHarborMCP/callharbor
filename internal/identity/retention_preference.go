package identity

import (
	"context"
	"fmt"

	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Audit action for retention changes. The detail carries only the before and
// after day values, never a secret or a path.
const auditRetentionPreference = "retention.preference_changed"

// RetentionPreference is the caller's retention as the API exposes it. The
// stored values are what the user chose; the effective values are what applies
// after the installation maximum. Both are reported so a lowered maximum is
// visible rather than silently rewriting what the user set.
type RetentionPreference struct {
	RecordingRetentionDays           int `json:"recording_retention_days"`
	TranscriptRetentionDays          int `json:"transcript_retention_days"`
	EffectiveRecordingRetentionDays  int `json:"effective_recording_retention_days"`
	EffectiveTranscriptRetentionDays int `json:"effective_transcript_retention_days"`
	MaxRecordingRetentionDays        int `json:"max_recording_retention_days"`
	MaxTranscriptRetentionDays       int `json:"max_transcript_retention_days"`
	AuditRetentionDays               int `json:"audit_retention_days"`
}

// RetentionPreferenceInput is a complete write. Both fields are required; the
// handler decodes them as pointers so a missing field is refused.
type RetentionPreferenceInput struct {
	RecordingDays  int
	TranscriptDays int
}

// effectiveDays is the stored value clamped to the installation maximum.
func effectiveDays(stored, maxDays int) int {
	return min(stored, maxDays)
}

func (s *Service) retentionView(stored storage.RetentionPreference) RetentionPreference {
	return RetentionPreference{
		RecordingRetentionDays:           stored.RecordingRetentionDays,
		TranscriptRetentionDays:          stored.TranscriptRetentionDays,
		EffectiveRecordingRetentionDays:  effectiveDays(stored.RecordingRetentionDays, s.recordingMaxDays),
		EffectiveTranscriptRetentionDays: effectiveDays(stored.TranscriptRetentionDays, s.transcriptMaxDays),
		MaxRecordingRetentionDays:        s.recordingMaxDays,
		MaxTranscriptRetentionDays:       s.transcriptMaxDays,
		AuditRetentionDays:               s.auditDays,
	}
}

// GetRetentionPreference returns the caller's own retention. It reads the
// principal's user only; there is no user parameter.
func (s *Service) GetRetentionPreference(ctx context.Context, actor *Principal) (RetentionPreference, error) {
	if actor == nil {
		return RetentionPreference{}, ErrUnauthenticated
	}
	stored, err := s.store.GetRetentionPreference(ctx, actor.User.ID)
	if err != nil {
		return RetentionPreference{}, err
	}
	return s.retentionView(stored), nil
}

// SetRetentionPreference changes the caller's own retention. Each value must be
// 1..the installation maximum for its kind. Recording opt-in is never touched.
// The write, the recomputed expiry of the owner's recordings and the audit
// event share one transaction.
func (s *Service) SetRetentionPreference(ctx context.Context, actor *Principal, in RetentionPreferenceInput) (RetentionPreference, error) {
	if actor == nil {
		return RetentionPreference{}, ErrUnauthenticated
	}
	if in.RecordingDays < 1 || in.RecordingDays > s.recordingMaxDays ||
		in.TranscriptDays < 1 || in.TranscriptDays > s.transcriptMaxDays {
		return RetentionPreference{}, ErrInvalidInput
	}
	before, err := s.store.GetRetentionPreference(ctx, actor.User.ID)
	if err != nil {
		return RetentionPreference{}, err
	}
	detail := fmt.Sprintf(`{"from_recording_days":%d,"to_recording_days":%d,"from_transcript_days":%d,"to_transcript_days":%d}`,
		before.RecordingRetentionDays, in.RecordingDays, before.TranscriptRetentionDays, in.TranscriptDays)
	stored := storage.RetentionPreference{RecordingRetentionDays: in.RecordingDays, TranscriptRetentionDays: in.TranscriptDays}
	now := ts(s.now())
	err = s.store.SetRetentionPreference(ctx, actor.User.ID, stored,
		effectiveDays(in.RecordingDays, s.recordingMaxDays), now,
		s.audit(actor, actor.User.ID, auditRetentionPreference, "user", actor.User.ID, "success", detail))
	if err != nil {
		return RetentionPreference{}, err
	}
	return s.retentionView(stored), nil
}
