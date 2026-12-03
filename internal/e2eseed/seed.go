// Package e2eseed fills an existing CallHarbor database with a call history for
// end-to-end tests of the dashboard. It writes only through the production
// storage, secrets, call state machine, cost and outcome code, so the rows it
// leaves have the shape real calls produce.
//
// Only terminal calls (ended or failed) are seeded. A live call needs a real
// telephony leg, which an automated run must never create, and the history
// views read terminal calls. Every other state is reached by the same
// transitions the webhook applies.
package e2eseed

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/call"
	"github.com/CallHarborMCP/callharbor/internal/callstream"
	"github.com/CallHarborMCP/callharbor/internal/outcome"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
)

// ErrOwnerNotFound reports a requested username that has no user row. Seed
// never creates users.
var ErrOwnerNotFound = errors.New("e2eseed: owner not found")

// maxTokenLen bounds the token so it fits in recipients and search queries.
const maxTokenLen = 32

// searchNumber is the one distinctive E.164 number seeded for the first owner.
const searchNumber = "+442071838750"

// placeholderValue is stored as the plaintext of every seeded provider key.
// The run's key is ephemeral, so the sealed value can never be decrypted again
// and is only there so profiles reference real encrypted rows.
const placeholderValue = "e2e-placeholder-not-a-credential"

// Options controls one seeding run.
type Options struct {
	// Usernames are existing users, in order. The first one gets the full
	// scenario; the others get a small isolation scenario.
	Usernames []string
	// Token is placed in every recipient, so a test can find exactly the seeded
	// calls. It is 1 to 32 letters or digits.
	Token string
	// Now is the clock. Calls are spread over the five days before it.
	Now time.Time
	// Scenario selects the calls written. The empty value is the history
	// scenario, unchanged. ScenarioDetail seeds only the call-detail fixtures,
	// for the first owner, and needs Ring and DataDir: the recording is
	// encrypted under the master key and written into the data directory.
	// ScenarioShowcase seeds the demo history and the detail fixtures for the
	// first owner, and needs the same Ring and DataDir.
	Scenario string
	Ring     *secrets.Keyring
	DataDir  string
}

// Manifest is the JSON report of one run. It holds ids and aggregates only; it
// never contains secret material.
type Manifest struct {
	Token  string          `json:"token"`
	Owners []OwnerManifest `json:"owners"`
}

// OwnerManifest lists one owner's seeded calls and the statistics the service
// reports for them after seeding, so a test can compare against the same rows.
type OwnerManifest struct {
	Username string   `json:"username"`
	UserID   string   `json:"user_id"`
	CallIDs  []string `json:"call_ids"`
	// SearchNumber is the distinctive E.164 number of one call. It is set for
	// the first owner only.
	SearchNumber string `json:"search_number,omitempty"`
	// Expect is the owner's all-time statistics as GET /api/v1/call-stats
	// computes them, read back after seeding.
	Expect service.CallStatsResult `json:"expect"`
	// Detail names the call-detail fixtures. It is set for the first owner of
	// the detail scenario only.
	Detail *DetailManifest `json:"detail,omitempty"`
	// Showcase names the recorded appointment call of the showcase scenario.
	Showcase *ShowcaseManifest `json:"showcase,omitempty"`
}

// ShowcaseManifest names the recorded appointment call that the showcase
// scenario writes, with the values a screenshot or a test checks against.
type ShowcaseManifest struct {
	Recorded        string `json:"recorded"`
	TranscriptTurns int    `json:"transcript_turns"`
	// RecordingDurationMS and RecordingByteCount describe the complete recording.
	RecordingDurationMS int64 `json:"recording_duration_ms"`
	RecordingByteCount  int64 `json:"recording_byte_count"`
}

// plan describes one call before it is written.
type plan struct {
	recipient string
	to        string
	answered  bool
	// refused marks a dial the provider refused before any leg existed. It is
	// marked failed directly and never rings.
	refused bool
	// reason ends an unanswered call, or is the refusal reason.
	reason call.Reason
	// result is the task outcome to record. Empty leaves it pending.
	result   outcome.Outcome
	estimate storage.CallCost
	// provider is the call.cost report. Nil records no provider cost.
	provider   *telnyx.CostReport
	daysBefore int
}

// ownerIDs are the rows an owner's calls reference.
type ownerIDs struct {
	userID      string
	telephonyID string
	aiID        string
}

// Seed writes the scenario for every owner and returns the manifest. The
// database must already be migrated. Owners are all looked up before anything
// is written, so a missing owner writes nothing. Calls are not one transaction;
// a failure part way leaves the earlier calls in place, and the run should be
// repeated with a new token.
func Seed(ctx context.Context, store *storage.Store, opts Options) (Manifest, error) {
	if err := validate(opts); err != nil {
		return Manifest{}, err
	}
	users := make([]storage.User, 0, len(opts.Usernames))
	for _, name := range opts.Usernames {
		u, err := store.GetUserByUsername(ctx, name)
		if errors.Is(err, storage.ErrNotFound) {
			return Manifest{}, fmt.Errorf("%w: %q", ErrOwnerNotFound, name)
		}
		if err != nil {
			return Manifest{}, fmt.Errorf("e2eseed: look up owner %q: %w", name, err)
		}
		users = append(users, u)
	}
	box, err := ephemeralBox()
	if err != nil {
		return Manifest{}, err
	}
	sec, err := secrets.NewService(box, store, func() time.Time { return opts.Now }, func() string { return randomID("sec") })
	if err != nil {
		return Manifest{}, fmt.Errorf("e2eseed: secrets service: %w", err)
	}

	man := Manifest{Token: opts.Token}
	for i, u := range users {
		names := randomProfileNames()
		if opts.Scenario == ScenarioShowcase {
			names = showcaseProfileNames()
		}
		ids, err := setupOwner(ctx, store, sec, u.ID, opts.Now, names)
		if err != nil {
			return Manifest{}, fmt.Errorf("e2eseed: owner %q: %w", u.Username, err)
		}
		om := OwnerManifest{Username: u.Username, UserID: u.ID, CallIDs: []string{}}
		switch opts.Scenario {
		case ScenarioShowcase:
			if i == 0 {
				if err := seedShowcase(ctx, store, opts, ids, &om); err != nil {
					return Manifest{}, fmt.Errorf("e2eseed: owner %q showcase: %w", u.Username, err)
				}
			}
		case ScenarioDetail:
			if i == 0 {
				dm, err := SeedDetail(ctx, store, opts.Ring, opts.DataDir, ids, opts.Now)
				if err != nil {
					return Manifest{}, fmt.Errorf("e2eseed: owner %q detail: %w", u.Username, err)
				}
				om.Detail = &dm
				om.CallIDs = append(om.CallIDs, dm.Recorded, dm.PartialRecording, dm.NoRecording, dm.Failed)
			}
		default:
			for j, p := range scenarioFor(i, opts.Token) {
				id, err := seedCall(ctx, store, ids, p, j, opts.Now)
				if err != nil {
					return Manifest{}, fmt.Errorf("e2eseed: owner %q call %d: %w", u.Username, j, err)
				}
				om.CallIDs = append(om.CallIDs, id)
			}
			if i == 0 {
				om.SearchNumber = searchNumber
			}
		}
		stats, err := service.New(store).CallStats(ctx, service.Actor{UserID: u.ID, Scopes: []string{service.ScopeRead}}, 0)
		if err != nil {
			return Manifest{}, fmt.Errorf("e2eseed: read stats for %q: %w", u.Username, err)
		}
		om.Expect = stats
		man.Owners = append(man.Owners, om)
	}
	return man, nil
}

func validate(o Options) error {
	if len(o.Usernames) == 0 {
		return errors.New("e2eseed: at least one owner is required")
	}
	seen := map[string]bool{}
	for _, name := range o.Usernames {
		if name == "" {
			return errors.New("e2eseed: owner username is empty")
		}
		if seen[name] {
			return fmt.Errorf("e2eseed: owner %q given twice", name)
		}
		seen[name] = true
	}
	if n := len(o.Token); n == 0 || n > maxTokenLen {
		return fmt.Errorf("e2eseed: token must be 1 to %d characters", maxTokenLen)
	}
	for _, r := range o.Token {
		if !isASCIIAlnum(r) {
			return errors.New("e2eseed: token must be letters or digits")
		}
	}
	if o.Now.IsZero() {
		return errors.New("e2eseed: clock is required")
	}
	switch o.Scenario {
	case "":
	case ScenarioDetail, ScenarioShowcase:
		if o.Ring == nil || o.DataDir == "" {
			return fmt.Errorf("e2eseed: %s scenario needs the master key (CALLHARBOR_MASTER_KEY_FILE or CALLHARBOR_MASTER_KEY) and a data directory", o.Scenario)
		}
	default:
		return fmt.Errorf("e2eseed: unknown scenario %q", o.Scenario)
	}
	return nil
}

// isASCIIAlnum reports whether r is an ASCII letter or digit.
func isASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// ephemeralBox builds a secrets box under a fresh random key that is never
// stored. Nothing a later process could decrypt is written.
func ephemeralBox() (*secrets.Box, error) {
	key := make([]byte, secrets.KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("e2eseed: random key: %w", err)
	}
	ring, err := secrets.NewKeyring(1, map[int][]byte{1: key})
	if err != nil {
		return nil, fmt.Errorf("e2eseed: keyring: %w", err)
	}
	box, err := secrets.NewBox(ring)
	if err != nil {
		return nil, fmt.Errorf("e2eseed: box: %w", err)
	}
	return box, nil
}

// randomID returns a prefixed random identifier. crypto/rand.Text does not fail.
func randomID(prefix string) string {
	return prefix + "_" + rand.Text()
}

// eventID names one provider event of a call. Each seeded event has its own,
// so the webhook receipt dedupe never swallows one.
func eventID(callID, kind string) string {
	return "e2e:" + callID + ":" + kind
}

// profileNames are the display names of an owner's telephony and AI profiles.
type profileNames struct {
	telephony string
	ai        string
}

// randomProfileNames names the profiles of the history and detail scenarios. The
// names are random per run, so no screen that shows them can be a fixed baseline.
func randomProfileNames() profileNames {
	label := randomID("e2e")
	return profileNames{telephony: label, ai: label}
}

// showcaseProfileNames are the profiles the showcase scenario shows. They are
// fixed, so the visual baselines of the profile list are the same on every run.
func showcaseProfileNames() profileNames {
	return profileNames{telephony: "Telnyx main line", ai: "Appointment assistant"}
}

// setupOwner creates the telephony and AI profiles one owner's calls use. The
// profile's secrets are sealed under the run's ephemeral key.
func setupOwner(ctx context.Context, store *storage.Store, sec *secrets.Service, userID string, now time.Time, names profileNames) (ownerIDs, error) {
	ts := now.UTC().Format(storage.TimeLayout)

	telSecret, err := sec.Put(ctx, userID, "telnyx "+names.telephony, secrets.PurposeTelnyxAPIKey, []byte(placeholderValue))
	if err != nil {
		return ownerIDs{}, fmt.Errorf("telephony secret: %w", err)
	}
	tel := storage.TelephonyProfileRecord{
		ID: randomID("tel"), OwnerUserID: userID, Name: names.telephony, Provider: "telnyx",
		CallerNumber: "+14155550100", APISecretID: telSecret,
		ConnectivityStatus: "unknown", CreatedAt: ts, UpdatedAt: ts,
	}
	if err := store.CreateTelephonyProfile(ctx, tel); err != nil {
		return ownerIDs{}, fmt.Errorf("telephony profile: %w", err)
	}

	aiSecret, err := sec.Put(ctx, userID, "ai "+names.ai, secrets.PurposeAIAPIKey, []byte(placeholderValue))
	if err != nil {
		return ownerIDs{}, fmt.Errorf("ai secret: %w", err)
	}
	ai := storage.AIProfile{
		ID: randomID("ai"), OwnerUserID: userID, Name: names.ai, Protocol: storage.AIProtocolLive,
		EndpointURL: "wss://ai.example.test/live", Model: "e2e-model", Voice: "e2e-voice",
		APISecretID: aiSecret, CreatedAt: ts, UpdatedAt: ts,
	}
	if err := store.CreateAIProfile(ctx, ai); err != nil {
		return ownerIDs{}, fmt.Errorf("ai profile: %w", err)
	}
	return ownerIDs{userID: userID, telephonyID: tel.ID, aiID: ai.ID}, nil
}

// seedCall writes one call and drives it to its terminal state through the
// production transitions, then reads it back and checks it matches the plan.
func seedCall(ctx context.Context, store *storage.Store, o ownerIDs, p plan, idx int, now time.Time) (string, error) {
	// Newest first in the list, one call every few minutes, all within five days.
	created := now.Add(-time.Duration(p.daysBefore)*24*time.Hour - time.Duration(idx+1)*9*time.Minute)
	brief, err := json.Marshal(service.Brief{Version: service.BriefVersion, Recipient: p.recipient, Objective: "Confirm the appointment time."})
	if err != nil {
		return "", fmt.Errorf("encode brief: %w", err)
	}
	sum := sha256.Sum256(brief)
	id := randomID("call")
	if err := store.InsertCall(ctx, storage.CallInsert{
		ID: id, OwnerUserID: o.userID, TelephonyProfileID: o.telephonyID, AIProfileID: o.aiID,
		IdempotencyKey: randomID("key"), ToNumber: p.to, MaxDurationSeconds: 300,
		BriefJSON: string(brief), BriefSHA256: hex.EncodeToString(sum[:]), BriefVersion: service.BriefVersion,
		CreatedAt: created, Cost: p.estimate,
	}); err != nil {
		return "", fmt.Errorf("insert call: %w", err)
	}

	var end time.Time
	if p.refused {
		end = created.Add(2 * time.Second)
		if err := store.ClaimQueuedCall(ctx, id, created.Add(time.Second)); err != nil {
			return "", fmt.Errorf("claim: %w", err)
		}
		if err := store.MarkCallFailed(ctx, id, string(p.reason), end); err != nil {
			return "", fmt.Errorf("mark failed: %w", err)
		}
	} else {
		if err := store.ClaimQueuedCall(ctx, id, created.Add(time.Second)); err != nil {
			return "", fmt.Errorf("claim: %w", err)
		}
		if _, _, err := store.RecordProviderCallControlID(ctx, id, o.userID, randomID("ctl"), created.Add(2*time.Second)); err != nil {
			return "", fmt.Errorf("record control id: %w", err)
		}
		if err := applySignal(ctx, store, id, call.Signal{EventID: eventID(id, "ringing"), Kind: call.KindRinging}, created.Add(3*time.Second)); err != nil {
			return "", fmt.Errorf("ringing: %w", err)
		}
		if p.answered {
			if err := applySignal(ctx, store, id, call.Signal{EventID: eventID(id, "answered"), Kind: call.KindAnswered}, created.Add(10*time.Second)); err != nil {
				return "", fmt.Errorf("answered: %w", err)
			}
			end = created.Add(10*time.Second + callDuration(idx))
			if err := applySignal(ctx, store, id, call.Signal{EventID: eventID(id, "hangup"), Kind: call.KindHangup, Reason: call.ReasonHangup}, end); err != nil {
				return "", fmt.Errorf("hangup: %w", err)
			}
		} else {
			end = created.Add(8 * time.Second)
			if err := applySignal(ctx, store, id, call.Signal{EventID: eventID(id, "hangup"), Kind: call.KindHangup, Reason: p.reason}, end); err != nil {
				return "", fmt.Errorf("hangup: %w", err)
			}
		}
	}

	if p.provider != nil {
		cost := callstream.ProviderCostFromReport(*p.provider, eventID(id, "cost"))
		if _, err := store.RecordWebhookOnce(ctx, "telnyx", eventID(id, "cost"), end, func(ctx context.Context, tx *sql.Tx) error {
			return storage.RecordProviderCost(ctx, tx, id, cost)
		}); err != nil {
			return "", fmt.Errorf("provider cost: %w", err)
		}
	}

	if p.result != "" {
		source := outcome.SourceVoiceSession
		if !p.answered {
			source = outcome.SourceTechnical
		}
		recorded, err := store.RecordTaskOutcome(ctx, id, outcome.Result{Outcome: p.result, Source: source}, end.Add(time.Second))
		if err != nil {
			return "", fmt.Errorf("outcome: %w", err)
		}
		if !recorded {
			return "", errors.New("outcome was not recorded for a terminal call")
		}
	}

	return id, readBack(ctx, store, o.userID, id, p)
}

// readBack checks the stored call against the plan. It is the guard that the
// manifest describes the rows as written.
func readBack(ctx context.Context, store *storage.Store, userID, id string, p plan) error {
	c, err := store.GetCall(ctx, userID, id)
	if err != nil {
		return fmt.Errorf("read back %s: %w", id, err)
	}
	wantStatus := "failed"
	if p.answered {
		wantStatus = "ended"
	}
	switch {
	case c.Status != wantStatus:
		return fmt.Errorf("call %s status %q, want %q", id, c.Status, wantStatus)
	case c.Outcome != string(p.result):
		return fmt.Errorf("call %s outcome %q, want %q", id, c.Outcome, p.result)
	case c.Recipient != p.recipient:
		return fmt.Errorf("call %s recipient %q, want %q", id, c.Recipient, p.recipient)
	case (c.AnsweredAt != "") != p.answered:
		return fmt.Errorf("call %s answered_at presence does not match answered=%v", id, p.answered)
	}
	return nil
}

// applySignal applies one provider signal to a call the way the webhook does:
// the state machine decides the next state, and the state is written only when
// it changed, inside the receipt transaction.
func applySignal(ctx context.Context, store *storage.Store, callID string, sig call.Signal, at time.Time) error {
	_, err := store.RecordWebhookOnce(ctx, "telnyx", sig.EventID, at, func(ctx context.Context, tx *sql.Tx) error {
		cur, err := storage.ReadCallForSignal(ctx, tx, callID)
		if err != nil {
			return err
		}
		ob := call.NewOutbound(cur.ID)
		ob.State = call.State(cur.Status)
		ob.Reason = call.Reason(cur.ReasonCode)
		ob.ProviderCallControlID = cur.ProviderCallControlID
		changed, err := ob.Apply(sig)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
		return storage.WriteCallSignal(ctx, tx, cur, string(ob.State), string(sig.Kind),
			string(ob.Reason), sig.EventID, ob.ProviderCallControlID, at)
	})
	return err
}

// callDuration varies the talk time so durations differ across answered calls.
// It is always between 40 and 130 seconds.
func callDuration(idx int) time.Duration {
	return time.Duration(40+(idx%10)*10) * time.Second
}

// scenarioFor returns the calls for the owner at index. The first owner gets
// the full scenario, 23 calls, one more than a default page.
func scenarioFor(index int, token string) []plan {
	if index > 0 {
		return isolationScenario(token)
	}
	return primaryScenario(token)
}

// isolationScenario gives later owners a few calls that carry the same token,
// so a search by token must return only the first owner's calls.
func isolationScenario(token string) []plan {
	return []plan{
		{recipient: token + " Isolation One", to: "+12025550191", answered: true, result: outcome.Success,
			estimate: usdEstimate(90000), daysBefore: 1},
		{recipient: token + " Isolation Two", to: "+12025550192", reason: call.ReasonBusy,
			estimate: unavailable(), daysBefore: 2},
		{recipient: token + " Isolation Three", to: "+12025550193", answered: true, result: outcome.Partial,
			estimate: unavailable(), daysBefore: 3},
	}
}

// primaryScenario is the first owner's history. It has 23 terminal calls, with
// every task outcome, answered and unanswered calls, confirmed USD and EUR
// costs, an estimate, a provider error that falls back to its estimate, and an
// unavailable cost.
func primaryScenario(token string) []plan {
	var out []plan
	// Twelve answered calls cycle through all five outcomes, including pending.
	// Even calls have a confirmed USD provider cost; odd calls keep the estimate.
	outcomes := []outcome.Outcome{outcome.Success, outcome.Partial, outcome.Failed, outcome.Unknown, ""}
	totals := []string{"0.0106", "0.0120", "0.0093", "0.0151"}
	for i := 0; i < 12; i++ {
		p := plan{
			recipient:  fmt.Sprintf("%s Caller %02d", token, i),
			to:         fmt.Sprintf("+1415555%04d", 100+i),
			answered:   true,
			result:     outcomes[i%len(outcomes)],
			estimate:   usdEstimate(int64(50000 + i*1000)),
			daysBefore: i % 5,
		}
		if i%2 == 0 {
			p.provider = successReport(totals[(i/2)%len(totals)], "USD")
		}
		out = append(out, p)
	}
	// Four answered EUR calls with a confirmed provider cost and no estimate.
	for i := 0; i < 4; i++ {
		out = append(out, plan{
			recipient:  fmt.Sprintf("%s Berlin %02d", token, i),
			to:         fmt.Sprintf("+4930555%04d", 200+i),
			answered:   true,
			result:     outcome.Success,
			estimate:   unavailable(),
			provider:   successReport("0.0071", "EUR"),
			daysBefore: i % 5,
		})
	}
	// A provider error falls back to the USD estimate.
	out = append(out, plan{
		recipient: token + " Fallback", to: "+14155550300", answered: true, result: outcome.Unknown,
		estimate: usdEstimate(40000), provider: errorReport(), daysBefore: 2,
	})
	// Five unanswered calls, all failed. The first is a refused dial, which never
	// rings. Two are left with no recorded outcome.
	reasons := []call.Reason{call.ReasonBusy, call.ReasonNoAnswer, call.ReasonRejected, call.ReasonCanceled, call.ReasonUnknown}
	results := []outcome.Outcome{outcome.Failed, outcome.Failed, outcome.Failed, "", ""}
	for i := 0; i < 5; i++ {
		out = append(out, plan{
			recipient:  fmt.Sprintf("%s Missed %02d", token, i),
			to:         fmt.Sprintf("+1310555%04d", 300+i),
			refused:    i == 0,
			reason:     reasons[i],
			result:     results[i],
			estimate:   unavailable(),
			daysBefore: i % 5,
		})
	}
	// One answered call with the distinctive number, for number search.
	out = append(out, plan{
		recipient: token + " Searchable", to: searchNumber, answered: true, result: outcome.Success,
		estimate: unavailable(), daysBefore: 0,
	})
	return out
}

func usdEstimate(micros int64) storage.CallCost {
	return storage.CallCost{Status: "estimated", AmountMicros: &micros, Currency: "USD"}
}

func unavailable() storage.CallCost {
	return storage.CallCost{Status: "unavailable"}
}

// successReport is a provider call.cost report with one total in one currency.
func successReport(total, currency string) *telnyx.CostReport {
	return &telnyx.CostReport{
		Status:    telnyx.CostStatusSuccess,
		TotalCost: total,
		Parts:     []telnyx.CostPart{{Cost: total, Currency: currency}},
	}
}

// errorReport is a provider call.cost report that carries no amount.
func errorReport() *telnyx.CostReport {
	return &telnyx.CostReport{Status: telnyx.CostStatusError}
}
