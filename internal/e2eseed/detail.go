package e2eseed

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/call"
	"github.com/CallHarborMCP/callharbor/internal/outcome"
	"github.com/CallHarborMCP/callharbor/internal/recording"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// ScenarioDetail is the --scenario value that seeds the call-detail fixtures.
const ScenarioDetail = "detail"

// detailBriefMarker ends the long brief. A test checks that the marker reads
// back, so a truncated brief cannot pass.
const detailBriefMarker = "END-OF-BRIEF-7f3a"

// Deterministic test audio. Both channels are sine tones at the leg rate.
const (
	detailSampleRate = 8000
	detailToneRemote = 440.0
	detailToneAgent  = 660.0
	// detailTalkRecorded is the talk time of the recorded call, and so the
	// length of its complete recording.
	detailTalkRecorded = 8 * time.Second
	detailTalkPartial  = 4 * time.Second
	detailTalkNoRec    = 30 * time.Second
)

// DetailManifest lists the detail calls of one owner, by name, with the values a
// test needs to check the recorded call without re-deriving them. It is written
// under the owner's manifest as "detail" when the detail scenario runs.
type DetailManifest struct {
	Recorded         string `json:"recorded"`
	PartialRecording string `json:"partial_recording"`
	NoRecording      string `json:"no_recording"`
	Failed           string `json:"failed"`
	// BriefEndMarker is the last words of the recorded call's brief.
	BriefEndMarker string `json:"brief_end_marker"`
	// TranscriptTurns is the number of turns seeded for the recorded call.
	TranscriptTurns int `json:"transcript_turns"`
	// RecordingDurationMS and RecordingByteCount describe the recorded call's
	// complete recording. The byte count is PCM bytes, not the file size.
	RecordingDurationMS int64 `json:"recording_duration_ms"`
	RecordingByteCount  int64 `json:"recording_byte_count"`
}

// detailCall describes one call of the detail scenario before it is written.
type detailCall struct {
	to       string
	brief    string
	briefSHA string
	record   bool
	// ago is how long before now the call was created.
	ago      time.Duration
	answered bool
	// talk is the answered talk time. Unanswered calls ignore it.
	talk time.Duration
	// reason ends an unanswered call.
	reason call.Reason
	// turns is the transcript to record. Nil records none.
	turns []storage.TranscriptRevision
	// flags are the transcript summary flags of the call's media run.
	flags []string
	// events are extra call events, such as a provider error, written with the
	// transcript.
	events []storage.CallEvent
	// result is the task outcome to record. Empty leaves it pending.
	result outcome.Result
}

// detailAudio describes the recording of an answered, recorded call.
type detailAudio struct {
	seconds int
	status  string
	flags   []string
}

// detailTurns builds a short two-party transcript with an interrupted agent
// turn (played_is_estimate), an approximate callee turn and a partial turn.
func detailTurns() []storage.TranscriptRevision {
	ms := func(v int64) *int64 { return &v }
	return []storage.TranscriptRevision{
		{Seq: 1, Speaker: storage.SpeakerAssistant, Finality: storage.FinalityFinal, StartedMS: 0, EndedMS: ms(2000),
			Text: "Hello, this is a call about your appointment.", Fidelity: "played", TimingSource: storage.TimingProvider,
			GeneratedMS: ms(1500), PlayedMS: ms(2000), SourceIDs: []string{}, Quality: []string{}},
		{Seq: 2, Speaker: storage.SpeakerCallee, Finality: storage.FinalityFinal, StartedMS: 2500, EndedMS: ms(4000),
			Text: "Yes, go ahead.", Fidelity: "provider_asr_approximate", TimingSource: storage.TimingLocalReceive,
			SourceIDs: []string{}, Quality: []string{"caller_text_model_derived"}},
		{Seq: 3, Speaker: storage.SpeakerAssistant, Finality: storage.FinalityFinal, StartedMS: 4200, EndedMS: ms(6000),
			Text: "Could you confirm Thursday at ten", Fidelity: "interrupted_text_includes_unplayed",
			TimingSource: storage.TimingProvider, GeneratedMS: ms(4800), PlayedMS: ms(5200), PlayedIsEstimate: true,
			SourceIDs: []string{}, Quality: []string{"agent_text_includes_unplayed"}},
		{Seq: 4, Speaker: storage.SpeakerCallee, Finality: storage.FinalityPartial, StartedMS: 6300,
			Text: "Thursday might", Fidelity: "provider_asr_approximate", TimingSource: storage.TimingLocalReceive,
			SourceIDs: []string{}, Quality: []string{"caller_transcript_pending"}},
	}
}

// detailLongBrief is the canonical brief JSON and its digest for the recorded
// call. The context is longer than 2,000 characters and ends with the end
// marker, so a test can prove nothing was cut.
func detailLongBrief() (string, string, error) {
	paragraph := "Confirm the appointment on Thursday and ask for the earliest slot after ten. "
	var ctxText strings.Builder
	for i := 0; i < 30; i++ {
		ctxText.WriteString(paragraph)
	}
	ctxText.WriteString(detailBriefMarker)
	return encodeBrief(service.Brief{
		Version: service.BriefVersion, Recipient: "Dana Example", Language: "cs-CZ",
		Objective: "Confirm the Thursday appointment time.", Context: ctxText.String(),
		Instructions:    "Speak Czech. Keep it short.",
		Constraints:     []string{"Do not quote prices."},
		Fallbacks:       []string{"Ask for a callback."},
		SuccessCriteria: []string{"Thursday time confirmed."},
	})
}

// detailShortBrief is a small brief for the calls that do not test brief text.
func detailShortBrief(recipient string) (string, string, error) {
	return encodeBrief(service.Brief{
		Version: service.BriefVersion, Recipient: recipient, Objective: "Confirm the appointment time.",
	})
}

func encodeBrief(b service.Brief) (string, string, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return "", "", fmt.Errorf("encode detail brief: %w", err)
	}
	sum := sha256.Sum256(raw)
	return string(raw), hex.EncodeToString(sum[:]), nil
}

// SeedDetail writes the detail scenario for one owner. The fixtures are written
// through the production storage and recording writers (InsertCall, the
// recording store and the audio encryption path), not through the live Recorder
// pipeline. The browser test therefore proves playback of a writer-produced WAV,
// and does not prove the live capture path. It needs the master key:
// the recording is encrypted under a key derived from it, the same key the
// server uses to serve audio. Without a ring it writes nothing and returns an
// error, so the run fails rather than skipping the scenario.
func SeedDetail(ctx context.Context, store *storage.Store, ring *secrets.Keyring, dataDir string, ids ownerIDs, now time.Time) (DetailManifest, error) {
	if ring == nil || dataDir == "" {
		return DetailManifest{}, errors.New("e2eseed: detail scenario needs the master key and a data directory")
	}
	owner := ids.userID
	if err := enableDetailRecording(ctx, store, owner, now); err != nil {
		return DetailManifest{}, fmt.Errorf("enable recording: %w", err)
	}
	pref, err := store.GetRecordingPreference(ctx, owner)
	if err != nil {
		return DetailManifest{}, fmt.Errorf("read recording preference: %w", err)
	}
	longJSON, longSHA, err := detailLongBrief()
	if err != nil {
		return DetailManifest{}, err
	}
	m := DetailManifest{BriefEndMarker: detailBriefMarker, TranscriptTurns: len(detailTurns())}

	turns := detailTurns()
	recorded := detailCall{
		to: "+14155550166", brief: longJSON, briefSHA: longSHA,
		record: true, ago: 2 * time.Hour, answered: true, talk: detailTalkRecorded,
		turns: turns, flags: []string{"agent_playout_estimated"},
		result: outcome.Result{Outcome: outcome.Partial, Source: outcome.SourceVoiceSession,
			ReasonCodes: []string{outcome.CodeCriteriaUnmet},
			Evidence: []outcome.Evidence{
				{Kind: outcome.KindTranscriptTurn, Seq: 1, Speaker: storage.SpeakerAssistant, Fidelity: "played"},
				{Kind: outcome.KindTranscriptTurn, Seq: 3, Speaker: storage.SpeakerAssistant, Fidelity: "interrupted_text_includes_unplayed"},
			}},
	}
	recID, recEnd, err := writeDetailCall(ctx, store, ids, recorded, now)
	if err != nil {
		return DetailManifest{}, fmt.Errorf("recorded call: %w", err)
	}
	m.Recorded = recID
	m.RecordingDurationMS, m.RecordingByteCount, err = writeDetailRecording(ctx, store, ring, dataDir, owner, recID,
		recEnd.Add(-detailTalkRecorded), recEnd, pref.RetentionDays,
		detailAudio{seconds: int(detailTalkRecorded / time.Second), status: storage.RecordingStatusComplete})
	if err != nil {
		return DetailManifest{}, fmt.Errorf("recorded audio: %w", err)
	}

	partialBrief, partialSHA, err := detailShortBrief("Detail Partial")
	if err != nil {
		return DetailManifest{}, err
	}
	partial := detailCall{
		to: "+14155550167", brief: partialBrief, briefSHA: partialSHA,
		record: true, ago: 3 * time.Hour, answered: true, talk: detailTalkPartial,
		result: outcome.Result{Outcome: outcome.Unknown, Source: outcome.SourceVoiceSession,
			ReasonCodes: []string{outcome.CodeTranscriptUnavailable}},
	}
	partialID, partialEnd, err := writeDetailCall(ctx, store, ids, partial, now)
	if err != nil {
		return DetailManifest{}, fmt.Errorf("partial call: %w", err)
	}
	m.PartialRecording = partialID
	if _, _, err := writeDetailRecording(ctx, store, ring, dataDir, owner, partialID,
		partialEnd.Add(-detailTalkPartial), partialEnd, pref.RetentionDays,
		detailAudio{seconds: int(detailTalkPartial / time.Second), status: storage.RecordingStatusPartial,
			flags: []string{"agent_playout_estimated", "write_failed"}}); err != nil {
		return DetailManifest{}, fmt.Errorf("partial audio: %w", err)
	}

	noRecBrief, noRecSHA, err := detailShortBrief("Detail No Recording")
	if err != nil {
		return DetailManifest{}, err
	}
	noRec := detailCall{
		to: "+14155550168", brief: noRecBrief, briefSHA: noRecSHA,
		record: false, ago: 4 * time.Hour, answered: true, talk: detailTalkNoRec,
		turns: detailTurns()[:2], flags: []string{},
		result: outcome.Result{Outcome: outcome.Failed, Source: outcome.SourceVoiceSession,
			ReasonCodes: []string{outcome.CodeCriteriaUnmet}},
	}
	if m.NoRecording, _, err = writeDetailCall(ctx, store, ids, noRec, now); err != nil {
		return DetailManifest{}, fmt.Errorf("no-recording call: %w", err)
	}

	failedBrief, failedSHA, err := detailShortBrief("Detail Failed")
	if err != nil {
		return DetailManifest{}, err
	}
	failed := detailCall{
		to: "+14155550169", brief: failedBrief, briefSHA: failedSHA,
		ago: 5 * time.Hour, reason: call.ReasonBusy,
		// The provider reported the far end busy: an error-ish provider event.
		events: []storage.CallEvent{{Kind: "provider.error", Provider: "telnyx", ReasonCode: string(call.ReasonBusy),
			PayloadJSON: `{"code":"busy"}`, OccurredAt: now.Add(-5*time.Hour + 8*time.Second).UTC().Format(storage.TimeLayout)}},
		result: outcome.Result{Outcome: outcome.Failed, Source: outcome.SourceTechnical,
			ReasonCodes: []string{outcome.CodeBusy}},
	}
	if m.Failed, _, err = writeDetailCall(ctx, store, ids, failed, now); err != nil {
		return DetailManifest{}, fmt.Errorf("failed call: %w", err)
	}
	return m, nil
}

// enableDetailRecording turns the owner's recording opt-in on through the same
// storage setter the identity service uses, with its audit event, so the
// recorded calls get record_effective at insert.
func enableDetailRecording(ctx context.Context, store *storage.Store, owner string, now time.Time) error {
	ts := now.UTC().Format(storage.TimeLayout)
	_, err := store.SetRecordingEnabled(ctx, owner, true, ts, ts, storage.AuditEvent{
		OccurredAt: ts, ActorUserID: owner, ActorRole: "user", TargetUserID: owner,
		Action: "recording.preference_changed", ResourceType: "user", ResourceID: owner,
		Outcome: "success", DetailJSON: `{"from_enabled":false,"to_enabled":true}`,
	})
	return err
}

// writeDetailCall writes one call and drives it to its terminal state through
// the production transitions. It returns the call id and its end time.
func writeDetailCall(ctx context.Context, store *storage.Store, ids ownerIDs, c detailCall, now time.Time) (string, time.Time, error) {
	created := now.Add(-c.ago)
	id := randomID("call")
	if err := store.InsertCall(ctx, storage.CallInsert{
		ID: id, OwnerUserID: ids.userID, TelephonyProfileID: ids.telephonyID, AIProfileID: ids.aiID,
		IdempotencyKey: randomID("key"), ToNumber: c.to, MaxDurationSeconds: 300,
		RecordRequested: c.record, BriefJSON: c.brief, BriefSHA256: c.briefSHA, BriefVersion: service.BriefVersion,
		CreatedAt: created, Cost: unavailable(),
	}); err != nil {
		return "", time.Time{}, fmt.Errorf("insert call: %w", err)
	}
	if err := store.ClaimQueuedCall(ctx, id, created.Add(time.Second)); err != nil {
		return "", time.Time{}, fmt.Errorf("claim: %w", err)
	}
	if _, _, err := store.RecordProviderCallControlID(ctx, id, ids.userID, randomID("ctl"), created.Add(2*time.Second)); err != nil {
		return "", time.Time{}, fmt.Errorf("record control id: %w", err)
	}
	if err := applySignal(ctx, store, id, call.Signal{EventID: eventID(id, "ringing"), Kind: call.KindRinging}, created.Add(3*time.Second)); err != nil {
		return "", time.Time{}, fmt.Errorf("ringing: %w", err)
	}
	var end time.Time
	if c.answered {
		if err := applySignal(ctx, store, id, call.Signal{EventID: eventID(id, "answered"), Kind: call.KindAnswered}, created.Add(10*time.Second)); err != nil {
			return "", time.Time{}, fmt.Errorf("answered: %w", err)
		}
		end = created.Add(10*time.Second + c.talk)
		if err := applySignal(ctx, store, id, call.Signal{EventID: eventID(id, "hangup"), Kind: call.KindHangup, Reason: call.ReasonHangup}, end); err != nil {
			return "", time.Time{}, fmt.Errorf("hangup: %w", err)
		}
	} else {
		end = created.Add(8 * time.Second)
		if err := applySignal(ctx, store, id, call.Signal{EventID: eventID(id, "hangup"), Kind: call.KindHangup, Reason: c.reason}, end); err != nil {
			return "", time.Time{}, fmt.Errorf("hangup: %w", err)
		}
	}

	events := c.events
	if c.turns != nil {
		flags := c.flags
		if flags == nil {
			flags = []string{}
		}
		raw, err := json.Marshal(map[string][]string{"quality_flags": flags})
		if err != nil {
			return "", time.Time{}, fmt.Errorf("encode transcript flags: %w", err)
		}
		events = append([]storage.CallEvent{
			{Kind: storage.TranscriptStartedKind, OccurredAt: created.Add(10 * time.Second).UTC().Format(storage.TimeLayout), PayloadJSON: string(raw)},
			{Kind: storage.TranscriptFinalizedKind, OccurredAt: end.UTC().Format(storage.TimeLayout), PayloadJSON: string(raw)},
		}, events...)
	}
	if c.turns != nil || len(events) > 0 {
		if err := store.RecordTranscript(ctx, id, ids.userID, c.turns, events); err != nil {
			return "", time.Time{}, fmt.Errorf("record transcript: %w", err)
		}
	}
	if c.result.Outcome != "" {
		recorded, err := store.RecordTaskOutcome(ctx, id, c.result, end.Add(time.Second))
		if err != nil {
			return "", time.Time{}, fmt.Errorf("outcome: %w", err)
		}
		if !recorded {
			return "", time.Time{}, errors.New("outcome was not recorded for a terminal call")
		}
	}
	return id, end, nil
}

// writeDetailRecording writes the recording of one answered call through the
// production recording writer, then finalizes its row. The file is written
// before its row exists, as the recorder does, and removed if the row insert
// fails. It returns the duration and PCM byte count the service reports.
func writeDetailRecording(ctx context.Context, store *storage.Store, ring *secrets.Keyring, dataDir, owner, callID string,
	start, end time.Time, retentionDays int, a detailAudio) (int64, int64, error) {
	recID := randomID("rec")
	var salt [recording.SaltSize]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return 0, 0, fmt.Errorf("recording salt: %w", err)
	}
	h := recording.Header{KeyVersion: ring.Current(), Salt: salt, SampleRate: detailSampleRate}
	key, err := ring.DeriveRecordingKey(h.KeyVersion, salt[:])
	if err != nil {
		return 0, 0, fmt.Errorf("derive recording key: %w", err)
	}
	w, err := recording.CreateFile(dataDir, owner, recID, h, key)
	if err != nil {
		return 0, 0, fmt.Errorf("create recording file: %w", err)
	}
	createdAt := start.UTC().Format(storage.TimeLayout)
	if err := store.InsertRecording(ctx, storage.Recording{
		ID: recID, CallID: callID, OwnerUserID: owner,
		StoragePath: recording.RelPath(owner, recID), KeyVersion: h.KeyVersion, CreatedAt: createdAt,
	}); err != nil {
		_ = w.Close()
		if path, perr := recording.Path(dataDir, owner, recID); perr == nil {
			_ = os.Remove(path)
		}
		return 0, 0, fmt.Errorf("insert recording: %w", err)
	}
	pcm := detailPCM(a.seconds)
	if err := w.Write(pcm); err != nil {
		_ = w.Close()
		return 0, 0, fmt.Errorf("write pcm: %w", err)
	}
	if err := w.Close(); err != nil {
		return 0, 0, fmt.Errorf("close recording: %w", err)
	}
	if err := store.SetRecordingFormat(ctx, recID, detailSampleRate); err != nil {
		return 0, 0, fmt.Errorf("set recording format: %w", err)
	}
	expires, err := storage.RecordingExpiry(createdAt, retentionDays)
	if err != nil {
		return 0, 0, err
	}
	durationMS := int64(a.seconds) * 1000
	ok, err := store.FinalizeRecording(ctx, storage.RecordingFinal{
		ID: recID, Status: a.status, ByteCount: int64(len(pcm)), DurationMS: durationMS,
		QualityFlags: a.flags, FinalizedAt: end.UTC().Format(storage.TimeLayout), ExpiresAt: expires,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("finalize recording: %w", err)
	}
	if !ok {
		return 0, 0, errors.New("recording was not finalized")
	}
	return durationMS, int64(len(pcm)), nil
}

// detailPCM is the deterministic stereo 16-bit little-endian PCM for the given
// seconds: channel 0 is the remote party's tone and channel 1 the agent's tone.
func detailPCM(seconds int) []byte {
	frames := detailSampleRate * seconds
	out := make([]byte, frames*4)
	for i := 0; i < frames; i++ {
		t := float64(i) / detailSampleRate
		remote := int16(math.Round(0.4 * 32767 * math.Sin(2*math.Pi*detailToneRemote*t)))
		agent := int16(math.Round(0.4 * 32767 * math.Sin(2*math.Pi*detailToneAgent*t)))
		binary.LittleEndian.PutUint16(out[i*4:], uint16(remote))  // #nosec G115 -- two's-complement sample bytes
		binary.LittleEndian.PutUint16(out[i*4+2:], uint16(agent)) // #nosec G115 -- two's-complement sample bytes
	}
	return out
}
