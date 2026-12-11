//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// closeMedia closes the Telnyx media stream. Closing the stream ends the media
// run, which writes the transcript.finalized summary. The call is not ended by
// this alone; the signed hangup does that.
func (r *journeyRun) closeMedia() {
	r.t.Helper()
	if r.stopRead != nil {
		r.stopRead()
	}
	if err := r.stream.Close(); err != nil {
		r.t.Logf("close media stream: %v", err)
	}
}

// hangup sends a signed call.hangup for the call. The caller waits for the
// ended state through get_call.
func (r *journeyRun) hangup() {
	t := r.t
	t.Helper()
	if err := r.signer.Webhook(context.Background(), r.hc, r.cfg.BaseURL, r.callID,
		"call.hangup", "evt-hup-"+r.callID, r.controlID); err != nil {
		t.Fatalf("call.hangup: %v", err)
	}
}

// callView is the subset of the MCP get_call output the Journey asserts on.
type callView struct {
	TechnicalStatus string `json:"technical_status"`
	TaskOutcome     string `json:"task_outcome"`
	Details         struct {
		OutcomeReasonCode string `json:"outcome_reason_code"`
		TaskAssessment    *struct {
			ReasonCodes []string `json:"reason_codes"`
		} `json:"task_assessment"`
	} `json:"details"`
	TranscriptAvailable bool `json:"transcript_available"`
	RecordingAvailable  bool `json:"recording_available"`
}

// getCall reads the call through MCP get_call.
func (r *journeyRun) getCall(sess *mcp.ClientSession) callView {
	r.t.Helper()
	var v callView
	mustJSON(r.t, callTool(r.t, sess, "get_call", map[string]any{"call_id": r.callID}), &v)
	return v
}

// waitEnded polls get_call until the call reports ended and the worker has
// recorded a task outcome. Ended and outcome are written by different steps,
// so the outcome is awaited as its own bounded poll, never read once.
func (r *journeyRun) waitEnded(sess *mcp.ClientSession) callView {
	t := r.t
	t.Helper()
	var v callView
	deadline := time.Now().Add(callTimeout)
	for {
		v = r.getCall(sess)
		if v.TechnicalStatus == "ended" && v.TaskOutcome != "" {
			return v
		}
		if time.Now().After(deadline) {
			var reasons []string
			if v.Details.TaskAssessment != nil {
				reasons = v.Details.TaskAssessment.ReasonCodes
			}
			t.Fatalf("call not ended with an outcome after %s: technical_status=%q task_outcome=%q transcript_available=%v assessment_reasons=%v",
				callTimeout, v.TechnicalStatus, v.TaskOutcome, v.TranscriptAvailable, reasons)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// assertOutcome checks the task outcome for the mode. Realtime records the
// outcome the model reported through report_task_outcome. Live has no
// assessment and records unknown with the assessment_unsupported reason.
func (r *journeyRun) assertOutcome(v callView) {
	t := r.t
	t.Helper()
	if r.protocol == "realtime_ws" {
		if v.TaskOutcome != "success" {
			t.Fatalf("realtime task_outcome = %q, want success", v.TaskOutcome)
		}
		return
	}
	if v.TaskOutcome != "unknown" {
		t.Fatalf("live task_outcome = %q, want unknown", v.TaskOutcome)
	}
	if v.Details.TaskAssessment == nil || !contains(v.Details.TaskAssessment.ReasonCodes, "assessment_unsupported") {
		t.Fatalf("live task assessment lacks assessment_unsupported: %+v", v.Details.TaskAssessment)
	}
}

// contains reports whether list holds want.
func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// transcriptTurn is one turn from the MCP get_transcript output.
type transcriptTurn struct {
	Seq            int      `json:"seq"`
	Speaker        string   `json:"speaker"`
	Finality       string   `json:"finality"`
	StartedMS      int64    `json:"started_ms"`
	EndedMS        *int64   `json:"ended_ms"`
	Text           string   `json:"text"`
	Fidelity       string   `json:"fidelity"`
	GeneratedMS    *int64   `json:"generated_ms"`
	PlayedMS       *int64   `json:"played_ms"`
	PlayedEstimate bool     `json:"played_is_estimate"`
	TimingSource   string   `json:"timing_source"`
	SourceIDs      []string `json:"source_ids"`
	CorrelationID  *string  `json:"correlation_id"`
	ProviderItemID *string  `json:"provider_item_id"`
}

// transcriptPage is one MCP get_transcript page.
type transcriptPage struct {
	Turns      []transcriptTurn `json:"turns"`
	Finalized  bool             `json:"finalized"`
	NextCursor string           `json:"next_cursor"`
}

// allTurns reads every page of the transcript through MCP.
func (r *journeyRun) allTurns(sess *mcp.ClientSession) []transcriptTurn {
	t := r.t
	t.Helper()
	var out []transcriptTurn
	cursor := ""
	for i := 0; i < 50; i++ { // a bounded page walk
		args := map[string]any{"call_id": r.callID}
		if cursor != "" {
			args["cursor"] = cursor
		}
		var p transcriptPage
		mustJSON(t, callTool(t, sess, "get_transcript", args), &p)
		out = append(out, p.Turns...)
		if p.NextCursor == "" {
			return out
		}
		cursor = p.NextCursor
	}
	t.Fatal("transcript did not end within 50 pages")
	return nil
}

// assertTwoPartyTurns checks the transcript has timed assistant and callee
// turns, each carrying provenance. Unknown provenance must be null, never empty.
func assertTwoPartyTurns(t *testing.T, turns []transcriptTurn) {
	t.Helper()
	speakers := map[string]bool{}
	var prevSeq int
	prevStart := map[string]int64{} // latest started_ms per speaker
	for i, tu := range turns {
		speakers[tu.Speaker] = true
		if tu.Finality != "partial" && tu.Finality != "final" {
			t.Fatalf("turn %d finality = %q", tu.Seq, tu.Finality)
		}
		if tu.TimingSource != "provider" && tu.TimingSource != "local_receive" {
			t.Fatalf("turn %d timing_source = %q", tu.Seq, tu.TimingSource)
		}
		if tu.EndedMS != nil && *tu.EndedMS < tu.StartedMS {
			t.Fatalf("turn %d ends before it starts", tu.Seq)
		}
		if i > 0 && tu.Seq <= prevSeq {
			t.Fatalf("turn seq not strictly increasing: %d after %d", tu.Seq, prevSeq)
		}
		// Order is checked per speaker only. The cross-speaker order is not a
		// product guarantee: fragments are placed on the provider timeline, so
		// turns of different speakers may interleave (internal/transcript/
		// recorder.go:705-731). A single global started_ms order would fail on
		// a correct transcript.
		if last, ok := prevStart[tu.Speaker]; ok && tu.StartedMS < last {
			t.Fatalf("turn %d (%s) started_ms %d before that speaker's earlier turn at %d", tu.Seq, tu.Speaker, tu.StartedMS, last)
		}
		prevStart[tu.Speaker] = tu.StartedMS
		prevSeq = tu.Seq
	}
	if !speakers["assistant"] || !speakers["callee"] {
		t.Fatalf("transcript lacks two parties; speakers = %v", speakers)
	}
}

// assertTimingWithinMedia checks every turn's timing falls inside the call's
// media window. The bound is loose on purpose: it runs from the first media
// frame to the hangup, plus slack for provider and clock latency, so it fails
// only on a timeline that is clearly wrong (for example, milliseconds reset to
// zero or a turn stamped after the call ended).
func assertTimingWithinMedia(t *testing.T, turns []transcriptTurn, mediaMS int64) {
	t.Helper()
	const slackMS = 5000
	limit := mediaMS + slackMS
	for _, tu := range turns {
		// Lower bound 0 for both started and ended: no turn may start or end
		// before the media window opens.
		if tu.StartedMS < 0 || tu.StartedMS > limit {
			t.Fatalf("turn %d started_ms %d outside the media window 0..%d", tu.Seq, tu.StartedMS, limit)
		}
		if tu.EndedMS != nil && (*tu.EndedMS < 0 || *tu.EndedMS > limit) {
			t.Fatalf("turn %d ended_ms %d outside the media window 0..%d", tu.Seq, *tu.EndedMS, limit)
		}
	}
}

// recordingMeta is the REST recording metadata the Journey asserts on.
type recordingMeta struct {
	Status        string   `json:"status"`
	SampleRate    int      `json:"sample_rate"`
	Channels      int      `json:"channels"`
	ChannelLayout []string `json:"channel_layout"`
	ByteCount     int64    `json:"byte_count"`
}

// assertRecordingMeta checks the recording is complete, stereo, and laid out
// remote_party then agent.
func assertRecordingMeta(t *testing.T, body string) recordingMeta {
	t.Helper()
	var m recordingMeta
	mustJSON(t, body, &m)
	if m.Status != "complete" {
		t.Fatalf("recording status = %q, want complete", m.Status)
	}
	if m.Channels != 2 || m.SampleRate != 8000 {
		t.Fatalf("recording = %d channels at %d Hz, want 2 at 8000", m.Channels, m.SampleRate)
	}
	if strings.Join(m.ChannelLayout, ",") != "remote_party,agent" {
		t.Fatalf("channel layout = %v, want remote_party,agent", m.ChannelLayout)
	}
	return m
}

// waitRecordingFinalized polls the owner's recording metadata until it is no
// longer "recording", then returns the final body. The recording row is
// finalized asynchronously after the call ends, so a read right after the call
// is terminal can still see "recording". A non-200 response fails at once.
func waitRecordingFinalized(t *testing.T, user *Session, callID string) string {
	t.Helper()
	var body string
	pollUntil(t, "recording "+callID+" to finalize", callTimeout, func() bool {
		var status int
		status, body = user.Call(http.MethodGet, "/api/v1/calls/"+callID+"/recording", nil)
		expectStatus(t, "recording metadata "+callID, status, http.StatusOK, body)
		var m recordingMeta
		mustJSON(t, body, &m)
		return m.Status != "recording"
	})
	return body
}

// recordingAudio fetches the WAV from REST and returns the full file. Range
// support is part of the contract under test. The first 44 bytes are a 206 with
// the exact Content-Range, and a mid-file range is byte-equal to the same slice
// of the full download.
func recordingAudio(t *testing.T, cfg Config, user *Session, callID string) []byte {
	t.Helper()
	base := cfg.BaseURL + "/api/v1/calls/" + callID + "/recording/audio"

	// Ranged read of the header: 206, exactly 44 bytes, Content-Range bytes 0-43/total.
	status, head, body := rangeGetFull(t, user, base, "bytes=0-43")
	if status != http.StatusPartialContent || len(body) != 44 {
		t.Fatalf("range read = %d with %d bytes, want 206 with 44", status, len(body))
	}

	status, _, full := rangeGetFull(t, user, base, "")
	if status != http.StatusOK {
		t.Fatalf("recording audio = %d, want 200", status)
	}
	total := len(full)
	want := fmt.Sprintf("bytes 0-43/%d", total)
	if got := head.Get("Content-Range"); got != want {
		t.Fatalf("Content-Range = %q, want %q", got, want)
	}

	// A mid-file range must match the same slice of the full download exactly.
	lo, hi := total/3, total/3+1023
	if hi >= total {
		hi = total - 1
	}
	status, _, mid := rangeGetFull(t, user, base, fmt.Sprintf("bytes=%d-%d", lo, hi))
	if status != http.StatusPartialContent {
		t.Fatalf("mid-file range = %d, want 206", status)
	}
	if !bytes.Equal(mid, full[lo:hi+1]) {
		t.Fatalf("mid-file range bytes %d-%d differ from the full download", lo, hi)
	}
	return full
}

// rangeGetFull performs one GET for the audio with an optional Range header,
// and returns the status, the response headers and the body.
func rangeGetFull(t *testing.T, s *Session, url, rangeHdr string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rangeHdr != "" {
		req.Header.Set("Range", rangeHdr)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		t.Fatalf("read audio body: %v", err)
	}
	return resp.StatusCode, resp.Header, b
}

// waitTurns polls MCP get_transcript until the transcript is finalized and has
// both parties, then returns every turn. It never fails inside the poll.
func (r *journeyRun) waitTurns(sess *mcp.ClientSession) []transcriptTurn {
	t := r.t
	t.Helper()
	var turns []transcriptTurn
	pollUntil(t, "finalized two-party transcript", callTimeout, func() bool {
		turns = r.allTurns(sess)
		return hasTwoParties(turns)
	})
	return turns
}

// hasTwoParties reports whether the transcript has assistant and callee turns.
func hasTwoParties(turns []transcriptTurn) bool {
	seen := map[string]bool{}
	for _, tu := range turns {
		seen[tu.Speaker] = true
	}
	return seen["assistant"] && seen["callee"]
}
