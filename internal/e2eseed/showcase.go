package e2eseed

import (
	"context"
	"fmt"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/call"
	"github.com/CallHarborMCP/callharbor/internal/outcome"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// ScenarioShowcase is the --scenario value that seeds a realistic demo history
// for the first owner, plus the call-detail fixtures. It drives the README and
// the design review screenshots. Every recipient is a fictional business or
// person, and every number is a reserved test range.
const ScenarioShowcase = "showcase"

// seedShowcase writes the demo history and then the recorded appointment call for
// one owner. It fills om, so the manifest names every call. It shares the owner's
// profiles, the service stats and the production writers with the other scenarios.
func seedShowcase(ctx context.Context, store *storage.Store, opts Options, ids ownerIDs, om *OwnerManifest) error {
	if err := enableDetailRecording(ctx, store, ids.userID, opts.Now); err != nil {
		return fmt.Errorf("enable recording: %w", err)
	}
	pref, err := store.GetRecordingPreference(ctx, ids.userID)
	if err != nil {
		return fmt.Errorf("read recording preference: %w", err)
	}
	for j, p := range showcasePlans() {
		id, err := seedCall(ctx, store, ids, p, j, opts.Now)
		if err != nil {
			return fmt.Errorf("demo call %d: %w", j, err)
		}
		om.CallIDs = append(om.CallIDs, id)
	}
	recorded, err := showcaseRecorded()
	if err != nil {
		return err
	}
	id, end, err := writeDetailCall(ctx, store, ids, recorded, opts.Now)
	if err != nil {
		return fmt.Errorf("recorded appointment call: %w", err)
	}
	durationMS, byteCount, err := writeDetailRecording(ctx, store, opts.Ring, opts.DataDir, ids.userID, id,
		end.Add(-showcaseTalk), end, pref.RetentionDays,
		detailAudio{seconds: int(showcaseTalk / time.Second), status: storage.RecordingStatusComplete})
	if err != nil {
		return fmt.Errorf("recorded appointment audio: %w", err)
	}
	om.CallIDs = append(om.CallIDs, id)
	// The recorded call is the one the browser specs open. Only its fields are set, so
	// the manifest names it without pretending the detail scenario ran.
	om.Showcase = &ShowcaseManifest{
		Recorded: id, TranscriptTurns: len(showcaseTurns()),
		RecordingDurationMS: durationMS, RecordingByteCount: byteCount,
	}
	return nil
}

// showcaseTalk is the talk time of the recorded appointment call, and so the
// length of its recording. It is long enough for the player to show a real
// duration.
const showcaseTalk = 2*time.Minute + 14*time.Second

// showcaseRecorded is the recorded appointment call: a multi-turn conversation
// in which the assistant books a cleaning with a dental office front desk. Its
// outcome is partial, because the assistant could not confirm the second slot,
// so the outcome panel shows evidence the reader can follow.
func showcaseRecorded() (detailCall, error) {
	brief, sha, err := showcaseBrief()
	if err != nil {
		return detailCall{}, err
	}
	return detailCall{
		to: "+12125550101", brief: brief, briefSHA: sha,
		record: true, ago: 90 * time.Minute, answered: true, talk: showcaseTalk,
		turns: showcaseTurns(), flags: []string{"agent_playout_estimated"},
		result: outcome.Result{Outcome: outcome.Partial, Source: outcome.SourceVoiceSession,
			ReasonCodes: []string{outcome.CodeCriteriaUnmet},
			Evidence: []outcome.Evidence{
				{Kind: outcome.KindTranscriptTurn, Seq: 3, Speaker: storage.SpeakerAssistant, Fidelity: "played"},
				{Kind: outcome.KindTranscriptTurn, Seq: 9, Speaker: storage.SpeakerAssistant, Fidelity: "interrupted_text_includes_unplayed"},
			}},
	}, nil
}

// showcaseBrief is the brief of the recorded appointment call. It has every
// brief field, so the brief panel shows a realistic, complete record.
func showcaseBrief() (string, string, error) {
	return encodeBrief(service.Brief{
		Version: service.BriefVersion, Recipient: "Brightside Dental, front desk", Language: "en-US",
		Objective: "Book a six-month cleaning for Sam Okafor on a weekday after 9:00.",
		Context: "Sam Okafor is a returning patient. The last cleaning was in March. " +
			"The office is open Monday to Friday. Sam can attend on Tuesday or Thursday mornings.",
		Instructions:    "Be brief and polite. Confirm the day, time and the patient's full name before you finish.",
		Constraints:     []string{"Do not share insurance details.", "Do not agree to a procedure."},
		Fallbacks:       []string{"Ask for the earliest waiting-list slot.", "Ask for a callback number."},
		SuccessCriteria: []string{"A date and time is confirmed.", "The patient name is read back."},
	})
}

// showcaseTurns is a nine-turn appointment conversation. Timings are in
// milliseconds from the start of the call, and the final assistant turn was
// interrupted, so its played time is an estimate.
func showcaseTurns() []storage.TranscriptRevision {
	ms := func(v int64) *int64 { return &v }
	turn := func(seq int, speaker string, startMS, endMS int64, text string) storage.TranscriptRevision {
		return storage.TranscriptRevision{Seq: seq, Speaker: speaker, Finality: storage.FinalityFinal,
			StartedMS: startMS, EndedMS: ms(endMS), Text: text, Fidelity: "played",
			TimingSource: storage.TimingProvider, GeneratedMS: ms(startMS), PlayedMS: ms(endMS),
			SourceIDs: []string{}, Quality: []string{}}
	}
	assistant := storage.SpeakerAssistant
	callee := storage.SpeakerCallee
	turns := []storage.TranscriptRevision{
		turn(1, assistant, 0, 6200, "Hello, this is an assistant calling for Sam Okafor to book a cleaning appointment."),
		turn(2, callee, 6900, 8600, "Hi, you've reached Brightside Dental. How can I help?"),
		turn(3, assistant, 9100, 15800, "Could we book a six-month cleaning for Sam Okafor? Tuesday or Thursday morning would be ideal."),
		turn(4, callee, 16400, 21000, "Sure. We have Thursday at nine thirty or ten fifteen. Which suits?"),
		turn(5, assistant, 21600, 25400, "Ten fifteen would be perfect. Could you book that for me?"),
		turn(6, callee, 26000, 31200, "Let me check the chair. Can I have the patient's date of birth?"),
		turn(7, assistant, 31800, 36000, "I'm sorry, I don't hold that detail. Could you please send a reminder to the patient instead?"),
		turn(8, callee, 36600, 40400, "Of course. I'll note the request and we'll call Sam back."),
	}
	turns = append(turns, storage.TranscriptRevision{Seq: 9, Speaker: assistant, Finality: storage.FinalityFinal,
		StartedMS: 41000, EndedMS: ms(44800), Text: "Thank you. Could you also confirm Thursday at ten fifteen if the chair opens?",
		Fidelity: "interrupted_text_includes_unplayed", TimingSource: storage.TimingProvider,
		GeneratedMS: ms(41500), PlayedMS: ms(42600), PlayedIsEstimate: true,
		SourceIDs: []string{}, Quality: []string{"agent_text_includes_unplayed"}})
	return turns
}

// showcasePlans is the demo history: fourteen calls to a small service business,
// newest first. The recorded appointment call is written separately, so the
// history holds fifteen calls in all. It covers answered and unanswered calls, every task outcome
// including pending, and USD and EUR costs that are confirmed, estimated or
// unavailable. The plans use the same plan type as the test scenarios, so the
// writer is the production path.
func showcasePlans() []plan {
	return []plan{
		{recipient: "Brightside Dental, billing", to: "+12125550101", answered: true, result: outcome.Success,
			estimate: usdEstimate(64000), provider: successReport("0.0112", "USD"), daysBefore: 0},
		{recipient: "Marco's Plumbing", to: "+13105550122", answered: true, result: outcome.Success,
			estimate: usdEstimate(72000), provider: successReport("0.0098", "USD"), daysBefore: 0},
		{recipient: "Hillcrest Pharmacy", to: "+14155550133", reason: call.ReasonNoAnswer,
			estimate: usdEstimate(58000), daysBefore: 1},
		{recipient: "Osteria Lume reservations", to: "+12125550144", answered: true, result: outcome.Partial,
			estimate: usdEstimate(61000), provider: successReport("0.0105", "USD"), daysBefore: 1},
		{recipient: "Northgate Veterinary", to: "+16175550155", answered: true, result: outcome.Success,
			estimate: unavailable(), provider: successReport("0.0093", "USD"), daysBefore: 2},
		{recipient: "Riverside Auto Glass", to: "+15035550166", reason: call.ReasonBusy,
			estimate: usdEstimate(55000), daysBefore: 2},
		{recipient: "Lena Fischer", to: "+493023125001", answered: true, result: outcome.Failed,
			estimate: unavailable(), provider: successReport("0.0071", "EUR"), daysBefore: 3},
		{recipient: "Bluebird Florist", to: "+12065550177", answered: true, result: outcome.Success,
			estimate: usdEstimate(66000), provider: successReport("0.0120", "USD"), daysBefore: 3},
		{recipient: "Eastline Physiotherapy", to: "+14045550188", answered: true, result: "",
			estimate: usdEstimate(59000), daysBefore: 4},
		{recipient: "Harbor Tire & Lube", to: "+12135550199", reason: call.ReasonRejected,
			estimate: unavailable(), daysBefore: 4},
		{recipient: "Quarry Hill Dental", to: "+13035550110", answered: true, result: outcome.Success,
			estimate: usdEstimate(64000), provider: successReport("0.0108", "USD"), daysBefore: 5},
		{recipient: "Sunnyvale Cleaners", to: "+14085550121", answered: true, result: outcome.Unknown,
			estimate: usdEstimate(47000), provider: errorReport(), daysBefore: 5},
		{recipient: "Anja Weber", to: "+493023125002", answered: true, result: outcome.Partial,
			estimate: unavailable(), provider: successReport("0.0068", "EUR"), daysBefore: 6},
		{recipient: "Greenfield Orthodontics", to: "+17185550132", reason: call.ReasonNoAnswer,
			estimate: usdEstimate(60000), daysBefore: 6},
	}
}
