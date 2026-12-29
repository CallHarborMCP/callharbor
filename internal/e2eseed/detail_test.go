package e2eseed

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
	"github.com/CallHarborMCP/callharbor/internal/service"
	"github.com/CallHarborMCP/callharbor/internal/storage"
	"github.com/CallHarborMCP/callharbor/internal/storage/storagetest"
)

// testRing is a master-key keyring of the same shape the command builds.
func testRing(t *testing.T) *secrets.Keyring {
	t.Helper()
	key := bytes.Repeat([]byte{7}, secrets.KeySize)
	ring, err := secrets.NewKeyring(1, map[int][]byte{1: key})
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return ring
}

// seedDetailDir runs the detail scenario against a real migrated database in a
// temporary data directory and returns the manifest, the store and the dir.
func seedDetailDir(t *testing.T) (Manifest, *storage.Store, string) {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	s := storagetest.OpenMigrated(t, dir+"/"+datadir.DatabaseFile)
	ts := testNow.Format(storage.TimeLayout)
	audit := storage.AuditEvent{OccurredAt: ts, Action: "user.create", ResourceType: "user", Outcome: "success", DetailJSON: "{}"}
	if err := s.CreateUser(ctx, storage.User{ID: "usr_alice", Username: "alice", Role: "user", PasswordHash: "hash", Active: true, CreatedAt: ts, UpdatedAt: ts}, audit); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	man, err := Seed(ctx, s, Options{Usernames: []string{"alice"}, Token: "detA", Now: testNow,
		Scenario: ScenarioDetail, Ring: testRing(t), DataDir: dir})
	if err != nil {
		t.Fatalf("Seed detail: %v", err)
	}
	return man, s, dir
}

func TestDetailScenarioNeedsMasterKeyAndWritesNothing(t *testing.T) {
	s := openSeedStore(t, "alice")
	ctx := context.Background()
	_, err := Seed(ctx, s, Options{Usernames: []string{"alice"}, Token: "detB", Now: testNow, Scenario: ScenarioDetail})
	if err == nil || !strings.Contains(err.Error(), "master key") {
		t.Fatalf("err = %v, want a master key refusal", err)
	}
	calls, err := s.ListCalls(ctx, "usr_alice", storage.CallFilter{}, nil, 10)
	if err != nil {
		t.Fatalf("ListCalls: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("calls written without the key: %d", len(calls))
	}
}

func TestDetailScenarioWithoutKeyFailsTheCommand(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	s, err := storage.Open(ctx, dir+"/"+datadir.DatabaseFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--data-dir", dir, "--token", "detC", "--owner", "alice", "--scenario", ScenarioDetail},
		func(string) string { return "" }, &stdout, &stderr, func() time.Time { return testNow })
	if code != ExitFail {
		t.Fatalf("exit = %d, want %d (stderr %q)", code, ExitFail, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("manifest written on failure")
	}
}

func TestDetailManifestNamesEveryCallAndTheRecordedAudio(t *testing.T) {
	man, _, _ := seedDetailDir(t)
	om := man.Owners[0]
	d := om.Detail
	if d == nil {
		t.Fatal("detail manifest missing")
	}
	for name, id := range map[string]string{"recorded": d.Recorded, "partial_recording": d.PartialRecording,
		"no_recording": d.NoRecording, "failed": d.Failed} {
		if id == "" {
			t.Fatalf("%s call id empty", name)
		}
	}
	if d.BriefEndMarker != detailBriefMarker || d.TranscriptTurns != 4 {
		t.Fatalf("marker %q turns %d", d.BriefEndMarker, d.TranscriptTurns)
	}
	if d.RecordingDurationMS != detailTalkRecorded.Milliseconds() {
		t.Fatalf("duration = %d", d.RecordingDurationMS)
	}
	wantBytes := int64(detailSampleRate) * int64(detailTalkRecorded.Seconds()) * 4
	if d.RecordingByteCount != wantBytes {
		t.Fatalf("byte count = %d, want %d", d.RecordingByteCount, wantBytes)
	}
	if len(om.CallIDs) != 4 {
		t.Fatalf("call ids = %d, want 4", len(om.CallIDs))
	}
}

func TestDetailRecordedCallReadsBackThroughProductionPaths(t *testing.T) {
	man, s, _ := seedDetailDir(t)
	d := man.Owners[0].Detail
	ctx := context.Background()

	c, err := s.GetCall(ctx, "usr_alice", d.Recorded)
	if err != nil {
		t.Fatalf("GetCall: %v", err)
	}
	if !c.RecordEffective || c.Status != "ended" || c.Outcome != "partial" {
		t.Fatalf("recorded call effective=%v status=%q outcome=%q", c.RecordEffective, c.Status, c.Outcome)
	}

	b, err := s.GetCallBrief(ctx, "usr_alice", d.Recorded)
	if err != nil {
		t.Fatalf("GetCallBrief: %v", err)
	}
	var brief service.Brief
	if err := json.Unmarshal([]byte(b.ContentJSON), &brief); err != nil {
		t.Fatalf("brief decode: %v", err)
	}
	if !strings.HasSuffix(brief.Context, d.BriefEndMarker) || len(brief.Context) <= 2000 {
		t.Fatalf("brief context len %d, marker tail %q", len(brief.Context), tail(brief.Context))
	}
	if brief.Language != "cs-CZ" || len(brief.Constraints) == 0 || len(brief.Fallbacks) == 0 || len(brief.SuccessCriteria) == 0 || brief.Instructions == "" {
		t.Fatalf("brief fields incomplete: %+v", brief)
	}

	turns, err := s.ListTranscriptTurns(ctx, "usr_alice", d.Recorded, 0, 100)
	if err != nil {
		t.Fatalf("ListTranscriptTurns: %v", err)
	}
	if len(turns) != d.TranscriptTurns {
		t.Fatalf("turns = %d, want %d", len(turns), d.TranscriptTurns)
	}
	var sawEstimate, sawApprox, sawPartial bool
	for _, tr := range turns {
		sawEstimate = sawEstimate || (tr.Fidelity == "interrupted_text_includes_unplayed" && tr.PlayedIsEstimate)
		sawApprox = sawApprox || tr.Fidelity == "provider_asr_approximate"
		sawPartial = sawPartial || tr.Finality == storage.FinalityPartial
	}
	if !sawEstimate || !sawApprox || !sawPartial {
		t.Fatalf("turn mix estimate=%v approx=%v partial=%v", sawEstimate, sawApprox, sawPartial)
	}
}

func TestDetailRecordedAudioIsServedAsWAV(t *testing.T) {
	man, s, dir := seedDetailDir(t)
	d := man.Owners[0].Detail
	ctx := context.Background()
	rec, err := s.GetRecordingForCall(ctx, "usr_alice", d.Recorded)
	if err != nil {
		t.Fatalf("GetRecordingForCall: %v", err)
	}
	if rec.Status != storage.RecordingStatusComplete || rec.ByteCount != d.RecordingByteCount || rec.DurationMS != d.RecordingDurationMS {
		t.Fatalf("row status=%q bytes=%d duration=%d", rec.Status, rec.ByteCount, rec.DurationMS)
	}

	// The service decrypts the file with the same master key the seeder used.
	// Its clock is the seed clock: the recording expires 30 days after the seed
	// time, so on the wall clock the read is refused as expired from then on.
	svc := service.New(s).WithClock(func() time.Time { return testNow }).WithRecordings(s, testRing(t), dir)
	audio, err := svc.OpenRecordingAudio(ctx, service.Actor{UserID: "usr_alice", Scopes: []string{service.ScopeRead}}, d.Recorded, "")
	if err != nil {
		t.Fatalf("OpenRecordingAudio: %v", err)
	}
	defer func() { _ = audio.Close() }()
	raw, err := io.ReadAll(audio.Audio)
	if err != nil {
		t.Fatalf("read audio: %v", err)
	}
	if len(raw) != 44+int(d.RecordingByteCount) {
		t.Fatalf("wav length = %d, want %d", len(raw), 44+d.RecordingByteCount)
	}
	if string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		t.Fatalf("missing WAV header: %q", raw[:12])
	}
	if got := binary.LittleEndian.Uint32(raw[40:44]); int64(got) != d.RecordingByteCount {
		t.Fatalf("data chunk size = %d, want %d", got, d.RecordingByteCount)
	}
	// The decrypted payload is the deterministic PCM byte for byte. This proves
	// the audio round-trips through encryption, not only that a header exists.
	if !bytes.Equal(raw[44:], detailPCM(int(detailTalkRecorded.Seconds()))) {
		t.Fatal("decrypted PCM differs from the seeded tones")
	}
}

func TestDetailPartialAndNoRecordingCallsHaveTheirRecordingState(t *testing.T) {
	man, s, _ := seedDetailDir(t)
	d := man.Owners[0].Detail
	ctx := context.Background()

	partial, err := s.GetRecordingForCall(ctx, "usr_alice", d.PartialRecording)
	if err != nil {
		t.Fatalf("partial recording: %v", err)
	}
	if partial.Status != storage.RecordingStatusPartial || !strings.Contains(strings.Join(partial.QualityFlags, ","), "write_failed") {
		t.Fatalf("partial status=%q flags=%v", partial.Status, partial.QualityFlags)
	}

	noRec, err := s.GetCall(ctx, "usr_alice", d.NoRecording)
	if err != nil {
		t.Fatalf("no-recording call: %v", err)
	}
	if noRec.RecordEffective || noRec.Outcome != "failed" {
		t.Fatalf("no-recording effective=%v outcome=%q", noRec.RecordEffective, noRec.Outcome)
	}
	if _, err := s.GetRecordingForCall(ctx, "usr_alice", d.NoRecording); err == nil {
		t.Fatal("no-recording call has a recording row")
	}

	failed, err := s.GetCall(ctx, "usr_alice", d.Failed)
	if err != nil {
		t.Fatalf("failed call: %v", err)
	}
	if failed.Status != "failed" || failed.OutcomeReasonCode != "busy" {
		t.Fatalf("failed status=%q outcome reason=%q", failed.Status, failed.OutcomeReasonCode)
	}
	page, err := service.New(s).WithCallDetails(s).GetCallEvents(ctx,
		service.Actor{UserID: "usr_alice", Scopes: []string{service.ScopeRead}}, service.GetCallEventsInput{CallID: d.Failed})
	if err != nil {
		t.Fatalf("GetCallEvents failed call: %v", err)
	}
	var sawProviderError bool
	for _, e := range page.Events {
		if e.Kind == "provider.error" && e.Detail.Code != nil && *e.Detail.Code == "busy" {
			sawProviderError = true
		}
	}
	if !sawProviderError {
		t.Fatalf("failed call lacks its busy provider error event: %+v", page.Events)
	}
}

// TestDetailCallsReadBackThroughServiceReads checks the seeded calls through the
// production read paths the API uses, not the raw rows: the transcript, the
// brief and the event timeline.
func TestDetailCallsReadBackThroughServiceReads(t *testing.T) {
	man, s, _ := seedDetailDir(t)
	d := man.Owners[0].Detail
	svc := service.New(s).WithTranscripts(s).WithCallDetails(s)
	actor := service.Actor{UserID: "usr_alice", Scopes: []string{service.ScopeRead}}
	ctx := context.Background()

	tp, err := svc.GetTranscript(ctx, actor, service.GetTranscriptInput{CallID: d.Recorded})
	if err != nil {
		t.Fatalf("GetTranscript: %v", err)
	}
	if len(tp.Turns) != d.TranscriptTurns || !tp.Finalized {
		t.Fatalf("transcript turns=%d finalized=%v, want %d finalized", len(tp.Turns), tp.Finalized, d.TranscriptTurns)
	}

	br, err := svc.GetCallBrief(ctx, actor, d.Recorded)
	if err != nil {
		t.Fatalf("GetCallBrief: %v", err)
	}
	if !br.Available || br.Brief == nil || !strings.HasSuffix(br.Brief.Context, d.BriefEndMarker) {
		t.Fatalf("brief available=%v end marker missing", br.Available)
	}

	page, err := svc.GetCallEvents(ctx, actor, service.GetCallEventsInput{CallID: d.Recorded})
	if err != nil {
		t.Fatalf("GetCallEvents: %v", err)
	}
	kinds := map[string]bool{}
	for _, e := range page.Events {
		kinds[e.Kind] = true
	}
	for _, want := range []string{"answered", "hangup", "transcript.started", "transcript.finalized"} {
		if !kinds[want] {
			t.Fatalf("event timeline lacks %s: %v", want, kinds)
		}
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatalf("marshal events: %v", err)
	}
	if strings.Contains(string(raw), "provider_event_id") || strings.Contains(string(raw), "payload_json") {
		t.Fatalf("event page exposes a raw column: %s", raw)
	}
}

func tail(s string) string {
	if len(s) > 40 {
		return s[len(s)-40:]
	}
	return s
}
