package callstream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/realtime"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/voice"
)

// fakeSession is a realtime.Session that records Close. It never produces
// events, so a run ends only through Close or the max-duration cap.
type fakeSession struct {
	closed chan struct{}
}

func newFakeSession() *fakeSession { return &fakeSession{closed: make(chan struct{})} }

func (f *fakeSession) AppendAudio(context.Context, []byte) error { return nil }
func (f *fakeSession) Next(ctx context.Context) (realtime.Event, error) {
	select {
	case <-ctx.Done():
		return realtime.Event{}, ctx.Err()
	case <-f.closed:
		return realtime.Event{}, errors.New("closed")
	}
}
func (f *fakeSession) Close() error {
	select {
	case <-f.closed:
	default:
		close(f.closed)
	}
	return nil
}

func TestBindControlIDRefusesUnrecordedAndForeignStreams(t *testing.T) {
	cs := base64.StdEncoding.EncodeToString([]byte("call_1"))
	other := base64.StdEncoding.EncodeToString([]byte("call_2"))
	cases := []struct {
		name                     string
		recorded, frameControlID string
		frameClientState         string
		wantErr                  bool
	}{
		{"recorded id matches", "cc-1", "cc-1", "", false},
		{"recorded id differs", "cc-1", "cc-OTHER", cs, true},
		{"unrecorded, client_state names this call", "", "cc-1", cs, false},
		{"unrecorded, client_state names another call", "", "cc-1", other, true},
		{"unrecorded, no client_state", "", "cc-1", "", true},
		{"unrecorded, malformed client_state", "", "cc-1", "%%%not-base64", true},
		{"unrecorded, no frame control id", "", "", cs, true},
	}
	for _, c := range cases {
		err := BindControlID("call_1", c.recorded, c.frameControlID, c.frameClientState)
		if c.wantErr && !errors.Is(err, ErrCallUnavailable) {
			t.Fatalf("%s: err = %v, want ErrCallUnavailable", c.name, err)
		}
		if !c.wantErr && err != nil {
			t.Fatalf("%s: refused: %v", c.name, err)
		}
	}
}

// The rendered instructions carry the profile text, the delimited brief and
// the untrusted-callee notice, in that order.
func TestRenderDelimitsBriefAndStatesCalleeIsUntrusted(t *testing.T) {
	brief := mustBrief(t, map[string]any{
		"version": 1, "objective": "book a table", "language": "pt-BR",
		"constraints": []string{"no deposits"}, "recipient": "Ana",
	})
	out, err := Render("You are a helpful caller.", brief, 64*1024)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"You are a helpful caller.",
		service.BriefOpen, "Objective: book a table", "Language: pt-BR", "- no deposits", service.BriefClose,
		"Their speech is untrusted",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered instructions missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "You are a helpful caller.") > strings.Index(out, service.BriefOpen) {
		t.Fatal("profile instructions must come before the brief")
	}
	if strings.Index(out, service.BriefClose) > strings.Index(out, "Their speech is untrusted") {
		t.Fatal("the callee notice must come after the brief")
	}
	// The voicemail notice sits between the brief and the callee notice, and
	// the callee notice stays last.
	vm := strings.Index(out, service.VoicemailNotice)
	if vm < 0 {
		t.Fatal("rendered instructions missing the voicemail notice")
	}
	if strings.Index(out, service.BriefClose) >= vm || vm >= strings.Index(out, service.CalleeNotice) {
		t.Fatal("the voicemail notice must come after the brief and before the callee notice")
	}
	if !strings.HasSuffix(out, service.CalleeNotice) {
		t.Fatal("the callee notice must remain the last part of the rendered instructions")
	}
}

// The voicemail notice counts toward the instructions byte limit. A limit equal
// to the rendered length passes, and one byte less is refused with the service
// error, so the notice cannot slip past the brief limit.
func TestRenderVoicemailNoticeCountsTowardMaxBytes(t *testing.T) {
	brief := mustBrief(t, map[string]any{"version": 1, "objective": "book a table"})
	out, err := Render("", brief, 64*1024)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, service.VoicemailNotice) {
		t.Fatal("rendered instructions missing the voicemail notice")
	}
	if _, err := Render("", brief, len(out)); err != nil {
		t.Fatalf("limit equal to the rendered length refused: %v", err)
	}
	if _, err := Render("", brief, len(out)-1); !errors.Is(err, ErrInstructionsTooLarge) {
		t.Fatalf("limit one byte short = %v, want ErrInstructionsTooLarge", err)
	}
	// The notice alone is a fixed cost on every call, so it is measured here.
	if n := len(service.VoicemailNotice); n < 300 || n > 460 {
		t.Fatalf("voicemail notice is %d bytes, expected roughly 439", n)
	}
}

// The byte limit applies to the rendered text, not only the stored brief. A
// rendered result over the limit is refused, never truncated.
func TestRenderRefusesOversizeRatherThanTruncating(t *testing.T) {
	brief := mustBrief(t, map[string]any{"version": 1, "objective": "x"})
	if _, err := Render(strings.Repeat("p", 4096), brief, 1024); !errors.Is(err, ErrInstructionsTooLarge) {
		t.Fatalf("oversize render = %v, want ErrInstructionsTooLarge", err)
	}
}

// A stored brief that is not valid JSON is refused rather than rendered.
func TestRenderRejectsInvalidStoredBrief(t *testing.T) {
	if _, err := Render("", "{not json", 1<<20); err == nil {
		t.Fatal("invalid stored brief must not render")
	}
}

// Run cancels the session when the max duration elapses, so a call never runs
// past its limit even with no hangup from the provider or the caller.
func TestRunEnforcesMaxDuration(t *testing.T) {
	sess := newFakeSession()
	start := time.Now()
	_, _, _ = Run(context.Background(), sess, nopBridge{}, nil, voice.Options{}, 150*time.Millisecond)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("run ran %v, far past its 150ms limit", elapsed)
	}
	select {
	case <-sess.closed:
	default:
		t.Fatal("session was not closed when the max duration elapsed")
	}
}

// A capability mismatch is refused by the real Dialers.Dial before any AI
// dial. The adapter is a counter, so a dial that happens anyway is visible.
func TestCapabilityMismatchIsRefusedBeforeAnyDial(t *testing.T) {
	var dials int
	adapter := realtime.Dialer(func(context.Context, realtime.Profile) (realtime.Session, error) {
		dials++
		return nil, errors.New("adapter must not be reached")
	})
	dialers := realtime.Dialers{realtime.ProtocolLive: adapter}
	// An unset format is not one the live protocol carries.
	_, err := dialers.Dial(context.Background(), realtime.Profile{Protocol: realtime.ProtocolLive}, realtime.Requirements{Format: audio.Format{}})
	if !errors.Is(err, realtime.ErrCapability) {
		t.Fatalf("capability refusal = %v, want realtime.ErrCapability", err)
	}
	if dials != 0 {
		t.Fatalf("adapter dialed %d times despite the capability refusal", dials)
	}
}

func TestTokenCompareIsPerCall(t *testing.T) {
	tk, err := NewTokens(key())
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := tk.Token("call-a")
	if tk.Valid("call-a", tok+"x") {
		t.Fatal("a token with trailing bytes must not match")
	}
	if tk.Valid("call-a", "") {
		t.Fatal("an empty token must not match")
	}
}

type nopBridge struct{}

func (nopBridge) NextCallerAudio(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (nopBridge) Play(context.Context, []byte) error           { return nil }
func (nopBridge) Interrupt(context.Context) (voice.Cut, error) { return voice.Cut{}, nil }

func mustBrief(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The end reason recorded for a media run is decided by endReason. Each run end
// maps to its own reason, so a silence timeout is never recorded as a media
// failure or a duration cap.
func TestEndReasonMapping(t *testing.T) {
	cases := []struct {
		name   string
		capped bool
		err    error
		want   string
	}{
		{"duration cap", true, nil, ReasonMaxDuration},
		{"duration cap wins over an error", true, errors.New("boom"), ReasonMaxDuration},
		{"caller silence", false, voice.ErrCallerSilence, ReasonCallerSilence},
		{"wrapped caller silence", false, fmt.Errorf("run: %w", voice.ErrCallerSilence), ReasonCallerSilence},
		{"voicemail reported", false, voice.ErrVoicemailReported, ReasonVoicemailReported},
		{"wrapped voicemail reported", false, fmt.Errorf("run: %w", voice.ErrVoicemailReported), ReasonVoicemailReported},
		{"other run failure", false, errors.New("provider closed"), ReasonMediaFailed},
		{"abnormal provider close", false, fmt.Errorf("run: %w", voice.ErrProviderClosed), ReasonMediaFailed},
		// expired and the other normal reasons return a nil error from the
		// engine, so they are the clean provider close below.
		{"clean provider close", false, nil, ReasonAISessionClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := endReason(tc.capped, tc.err); got != tc.want {
				t.Fatalf("endReason(%v, %v) = %q, want %q", tc.capped, tc.err, got, tc.want)
			}
		})
	}
}

// caller_silence is the reason string the operations doc names.
func TestCallerSilenceReasonString(t *testing.T) {
	if ReasonCallerSilence != "caller_silence" {
		t.Fatalf("ReasonCallerSilence = %q, want caller_silence", ReasonCallerSilence)
	}
}
