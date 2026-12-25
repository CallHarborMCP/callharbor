package callworker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/callpolicy"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/telephonyprofile"
)

type fixedProfiles struct {
	p   telephonyprofile.Resolved
	err error
}

// fixedPolicy returns one effective policy for every owner. A nil error and a
// zero Effective allow every destination.
type fixedPolicy struct {
	e   callpolicy.Effective
	err error
}

func (f fixedPolicy) CallPolicy(context.Context, string) (callpolicy.Effective, error) {
	return f.e, f.err
}

func (f fixedProfiles) Resolve(context.Context, telephonyprofile.Actor, string) (telephonyprofile.Resolved, error) {
	return f.p, f.err
}

func (f fixedProfiles) ResolveForHangup(context.Context, string, string) (telephonyprofile.Resolved, error) {
	return f.p, f.err
}

func readyResolved() telephonyprofile.Resolved {
	return telephonyprofile.Resolved{
		ID: "tp", OwnerUserID: "alice", CallerNumber: "+14155550100", ConnectionID: "conn-1",
		APIKey: "KEY-SECRET", WebhookPublicKey: "pk", ConnectivityStatus: storage.ConnectivityVerified,
	}
}

func fakeDialerFactory(t *testing.T, seen *string) DialerFactory {
	return func(apiKey string) (Dialer, error) {
		*seen = apiKey
		return &fakeDialer{}, nil
	}
}

// fixedAIKeys reports key presence for every AI profile. A true hasKey is the
// default fixture: the profile has a key. err replaces the answer.
type fixedAIKeys struct {
	hasKey bool
	err    error
}

func (f fixedAIKeys) AIProfileHasKey(context.Context, string) (bool, error) {
	return f.hasKey, f.err
}

func planner(t *testing.T, res telephonyprofile.Resolved, routes PublicRoutes) ProductionPlanner {
	t.Helper()
	var key string
	return ProductionPlanner{
		Profiles: fixedProfiles{p: res}, Dialers: fakeDialerFactory(t, &key), Routes: routes,
		Policy: fixedPolicy{}, AIKeys: fixedAIKeys{hasKey: true},
	}
}

func okRoutes(public string) PublicRoutes {
	return PublicRoutes{PublicURL: public, StreamToken: func(string) (string, error) { return "tok123", nil }}
}

func TestPlanBuildsPerCallURLsFromPublicOrigin(t *testing.T) {
	p := planner(t, readyResolved(), okRoutes("https://ch.example.com/"))
	plan, reason, err := p.Plan(context.Background(), call("call_1"))
	if err != nil || reason != "" {
		t.Fatalf("plan: reason=%q err=%v", reason, err)
	}
	if plan.WebhookURL != "https://ch.example.com/telnyx/calls/call_1/webhook" {
		t.Fatalf("webhook = %s", plan.WebhookURL)
	}
	if plan.StreamURL != "wss://ch.example.com/telnyx/calls/call_1/media/tok123" {
		t.Fatalf("stream = %s", plan.StreamURL)
	}
	if plan.From != "+14155550100" || plan.ConnectionID != "conn-1" {
		t.Fatalf("plan = %+v", plan)
	}
}

// The fake dialers in this package do not validate dial parameters. This test
// checks that a planned dial satisfies the real Telnyx request builder, which
// rejects an unset stream codec. Without the codec, every real dial fails.
func TestPlannedDialPassesTelnyxRequestValidation(t *testing.T) {
	p := planner(t, readyResolved(), okRoutes("https://ch.example.com"))
	p.Codec = audio.Format{Encoding: audio.PCMU, SampleRate: 8000}
	plan, reason, err := p.Plan(context.Background(), call("call_1"))
	if err != nil || reason != "" {
		t.Fatalf("plan = %q, %v", reason, err)
	}
	_, err = telnyx.BuildDialRequest(telnyx.DialParams{
		ConnectionID: plan.ConnectionID, From: plan.From, To: "+14155550111",
		WebhookURL: plan.WebhookURL, StreamURL: plan.StreamURL, Codec: plan.Codec,
		CommandID: telnyx.CommandID("call_1"), TimeLimit: plan.MaxSeconds,
	})
	if err != nil {
		t.Fatalf("planned dial rejected by telnyx: %v", err)
	}
}

func TestPlanUsesWSForHTTPOriginAndRejectsOtherSchemes(t *testing.T) {
	p := planner(t, readyResolved(), okRoutes("http://localhost:8080"))
	plan, _, _ := p.Plan(context.Background(), call("call_1"))
	if !strings.HasPrefix(plan.StreamURL, "ws://localhost:8080/") {
		t.Fatalf("stream = %s", plan.StreamURL)
	}
	bad := planner(t, readyResolved(), okRoutes("ftp://example.com"))
	if _, reason, _ := bad.Plan(context.Background(), call("call_1")); reason != ReasonURLsUnavailable {
		t.Fatalf("ftp origin reason = %q", reason)
	}
}

func TestPlanRefusesUnusableProfiles(t *testing.T) {
	cases := map[string]func(*telephonyprofile.Resolved){
		"unverified": func(r *telephonyprofile.Resolved) { r.ConnectivityStatus = storage.ConnectivityUnknown },
		"no conn":    func(r *telephonyprofile.Resolved) { r.ConnectionID = "" },
		"no key":     func(r *telephonyprofile.Resolved) { r.WebhookPublicKey = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := readyResolved()
			mutate(&r)
			p := planner(t, r, okRoutes("https://ch.example.com"))
			if _, reason, _ := p.Plan(context.Background(), call("c")); reason != ReasonProfileUnusable {
				t.Fatalf("reason = %q, want %s", reason, ReasonProfileUnusable)
			}
		})
	}
}

// TestPlanKeylessAIProfileRefusesBeforeDial covers a queued call whose AI
// profile lost its key after queueing. The plan reason is the new key reason,
// and no dialer is built, so nothing reaches Telnyx.
func TestPlanKeylessAIProfileRefusesBeforeDial(t *testing.T) {
	built := 0
	p := planner(t, readyResolved(), okRoutes("https://ch.example.com"))
	p.AIKeys = fixedAIKeys{hasKey: false}
	p.Dialers = func(string) (Dialer, error) { built++; return &fakeDialer{}, nil }

	if _, reason, err := p.Plan(context.Background(), call("c-keyless")); err != nil || reason != ReasonAIProfileKeyMissing {
		t.Fatalf("reason=%q err=%v, want %s", reason, err, ReasonAIProfileKeyMissing)
	}
	if built != 0 {
		t.Fatalf("dialers built = %d, want 0 for a keyless profile", built)
	}
}

// TestPlanNilAIKeySourceFailsClosed covers a planner with no key source. It
// must refuse every dial rather than dial without checking the key.
func TestPlanNilAIKeySourceFailsClosed(t *testing.T) {
	p := planner(t, readyResolved(), okRoutes("https://ch.example.com"))
	p.AIKeys = nil

	if _, reason, err := p.Plan(context.Background(), call("c")); err != nil || reason != ReasonAIKeysUnavailable {
		t.Fatalf("reason=%q err=%v, want %s", reason, err, ReasonAIKeysUnavailable)
	}
}

// TestPlanAIKeyReadErrorIsNotSwallowed covers a key read failure. The error is
// returned and no dial plan is produced.
func TestPlanAIKeyReadErrorIsNotSwallowed(t *testing.T) {
	boom := errors.New("db down")
	p := planner(t, readyResolved(), okRoutes("https://ch.example.com"))
	p.AIKeys = fixedAIKeys{err: boom}

	if _, reason, err := p.Plan(context.Background(), call("c")); !errors.Is(err, boom) || reason != "" {
		t.Fatalf("err=%v reason=%q, want the key read error and no reason", err, reason)
	}
}

func TestPlanRevokedProfileFailsClosed(t *testing.T) {
	p := ProductionPlanner{
		Profiles: fixedProfiles{err: telephonyprofile.ErrNotFound},
		Dialers:  fakeDialerFactory(t, new(string)), Routes: okRoutes("https://ch.example.com"),
		AIKeys: fixedAIKeys{hasKey: true},
	}
	if _, reason, _ := p.Plan(context.Background(), call("c")); reason != ReasonProfileUnusable {
		t.Fatalf("revoked reason = %q", reason)
	}
}

func TestPlanMissingPublicURLFailsClosed(t *testing.T) {
	p := planner(t, readyResolved(), PublicRoutes{})
	if _, reason, _ := p.Plan(context.Background(), call("c")); reason != ReasonURLsUnavailable {
		t.Fatalf("reason = %q", reason)
	}
}

func TestPlanStoreErrorIsReturnedNotSwallowed(t *testing.T) {
	boom := errors.New("db down")
	p := ProductionPlanner{Profiles: fixedProfiles{err: boom}, Dialers: fakeDialerFactory(t, new(string)),
		Routes: okRoutes("https://ch.example.com"), AIKeys: fixedAIKeys{hasKey: true}}
	if _, _, err := p.Plan(context.Background(), call("c")); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestPlanDoesNotLeakKeyInReasonOrError(t *testing.T) {
	r := readyResolved()
	r.ConnectivityStatus = storage.ConnectivityFailed
	p := planner(t, r, okRoutes("https://ch.example.com"))
	_, reason, err := p.Plan(context.Background(), call("c"))
	if strings.Contains(reason, "KEY-SECRET") || (err != nil && strings.Contains(err.Error(), "KEY-SECRET")) {
		t.Fatal("api key appeared in plan output")
	}
}

// telnyxTimeLimit keeps a call's cap inside CallHarbor's 30..14400 dial range,
// which is below the upstream maximum of 43200, and leaves an in-range cap
// unchanged.
func TestTelnyxTimeLimitClampsToAcceptedRange(t *testing.T) {
	cases := map[int]int{1: 30, 29: 30, 30: 30, 600: 600, 14400: 14400, 14401: 14400, 7200: 7200}
	for in, want := range cases {
		if got := telnyxTimeLimit(in); got != want {
			t.Errorf("telnyxTimeLimit(%d) = %d, want %d", in, got, want)
		}
		_, err := telnyx.BuildDialRequest(telnyx.DialParams{
			ConnectionID: "conn", From: "+14155550100", To: "+14155550111",
			WebhookURL: "https://pub.example/hook", StreamURL: "wss://pub.example/stream",
			Codec: audio.Format{Encoding: audio.PCMU, SampleRate: 8000}, CommandID: telnyx.CommandID("call_clamp"),
			TimeLimit: telnyxTimeLimit(in),
		})
		if err != nil {
			t.Errorf("clamped %d rejected by Telnyx: %v", in, err)
		}
	}
}
