//go:build e2e

package e2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx/telnyxfake"
)

// journeyRun holds what one mode's Journey needs between steps.
type journeyRun struct {
	t         *testing.T
	cfg       Config
	protocol  string
	callID    string
	controlID string
	baseline  int // highest voice connection index before this call; ours are above it
	seq       int // next inbound media chunk sequence number
	seen      streamSeen
	stream    *telnyxfake.Stream
	readCtx   context.Context    // lives for the run; cancelled by stopStreamReader
	stopRead  context.CancelFunc // stops the media reader goroutine
	frames    <-chan streamItem  // outbound frames from the single reader
	// backlog holds items already taken off frames. Each frame has been fed to
	// the playout emulator at its arrival stamp, and waits here until a step
	// consumes it in arrival order.
	backlog []streamItem
	// mediaStart is when the first caller frame was sent. The timing bound on
	// the transcript runs from here to the hangup.
	mediaStart time.Time
	// sentFrames is every caller PCMU frame the sut sent on the Telnyx stream, in
	// send order, each as it was sent (tagged by callerFrame). The
	// caller-direction check looks for these frames in the provider appends.
	sentFrames [][]byte
	// playout is the independent Telnyx playout emulator (telnyxfake). It is fed
	// every outbound frame, plays media at real-time rate, and its mark echoes are
	// sent back on the stream, as Telnyx does. playoutAt is the wall time it was
	// last advanced to.
	playout   *telnyxfake.Playout
	playoutAt time.Time
	echoSeq   int
	// cutChunks are the agent chunks queued but not yet played when the cut
	// lands. Any of them after clear on the Telnyx stream is a leaked cut.
	cutChunks [][]byte
	// firstAgentPushAt is when the first agent delta was pushed to the sim.
	// firstMediaAt is the arrival of the first outbound media frame after it.
	// Both are on the sut's clock, and feed the first-audio measure.
	firstAgentPushAt time.Time
	firstMediaAt     time.Time
	// bargeOnsetAt is when the first loud caller frame of the barge-in was sent.
	bargeOnsetAt time.Time
	// bargeOnset names what bargeOnsetAt is: provider_speech_started (realtime)
	// or caller_frame (live). It is logged with the latency.
	bargeOnset string
	// bargeBoundMS is the sanity bound on barge-in latency in ms. The main
	// journey keeps 2000; TestPerf sets 0, which disables the bound because
	// performance is measured, not asserted.
	bargeBoundMS int64
	// clearAt is when the reader goroutine received the clear frame. It is the
	// stamp the barge latency is measured to, not the test's read time.
	clearAt time.Time
	// cutStartBytes is the agent media length on the Telnyx stream at clear.
	cutStartBytes int
	// postClearMediaFrames counts outbound media frames read in the settle
	// window after clear. It should be 0; anything else is a leak.
	postClearMediaFrames int
	// playedAtClearMS is the independent emulator's played audio, in ms, at the
	// instant of clear. It is taken once, at clear, because the emulator keeps
	// playing the continuation afterwards.
	playedAtClearMS float64
	tel             *TelnyxControl
	voice           *VoiceControl
	signer          *Signer
	hc              *http.Client
}

// newJourneyRun builds the run state. It must be called after the AI profile
// validation, because validation opens and closes its own simulator
// connections, and those must not be mistaken for the call's connection.
func newJourneyRun(t *testing.T, cfg Config, protocol string, signer *Signer) *journeyRun {
	t.Helper()
	hc := cfg.httpClient()
	r := &journeyRun{
		t: t, cfg: cfg, protocol: protocol, seq: 1, signer: signer, hc: hc,
		tel:          NewTelnyxControl(cfg),
		voice:        NewVoiceControl(hc, voiceBase(cfg, protocol), cfg.VoiceControlKey),
		bargeBoundMS: 2000,
	}
	conns, err := r.voice.Connections(context.Background())
	if err != nil {
		t.Fatalf("list voice connections: %v", err)
	}
	for _, c := range conns {
		if c.Index > r.baseline {
			r.baseline = c.Index
		}
	}
	return r
}

// dialAndAnswer drives the signed Telnyx side of the call: the dial is read
// from the Telnyx sim, its body is checked against the telephony allowlist,
// then call.initiated, call.answered and the media stream start are sent.
func (r *journeyRun) dialAndAnswer() {
	t := r.t
	t.Helper()
	controlID, streamURL, _, body := dialFor(t, r.tel, r.callID)
	assertDialBodyTelephonyOnly(t, body)
	r.controlID = controlID
	ctx := context.Background()
	// Provider event ids are deduplicated across the whole deployment, not per
	// call, so each call's ids carry its own call id.
	if err := r.signer.Webhook(ctx, r.hc, r.cfg.BaseURL, r.callID, "call.initiated", "evt-init-"+r.callID, controlID); err != nil {
		t.Fatalf("call.initiated: %v", err)
	}
	if err := r.signer.Webhook(ctx, r.hc, r.cfg.BaseURL, r.callID, "call.answered", "evt-ans-"+r.callID, controlID); err != nil {
		t.Fatalf("call.answered: %v", err)
	}
	stream, err := r.signer.MediaStream(ctx, r.cfg, streamURL)
	if err != nil {
		t.Fatalf("media stream: %v", err)
	}
	r.stream = stream
	r.playout = telnyxfake.NewPlayout(8000, time.Now())
	r.playoutAt = time.Now()
	r.readCtx, r.stopRead = context.WithCancel(context.Background())
	t.Cleanup(r.stopRead)
	// The reader starts with the stream, not at the first read. Frames the app
	// sends before the test next reads are then stamped when they arrive.
	r.frames = startStreamReader(r.readCtx, stream)
	if err := stream.Send(ctx, streamStart(controlID)); err != nil {
		t.Fatalf("send start: %v", err)
	}
}

// sendCallerAudio sends one inbound PCMU chunk on the media stream. The chunk
// is tagged with its sequence number (callerFrame), so the provider side can
// tell each frame apart and check the frames arrived in order.
func (r *journeyRun) sendCallerAudio(payload []byte) {
	t := r.t
	t.Helper()
	frame := callerFrame(r.seq, payload)
	enc := base64.StdEncoding.EncodeToString(frame)
	if err := r.stream.Send(context.Background(), streamMedia(r.seq, enc)); err != nil {
		t.Fatalf("send caller audio %d: %v", r.seq, err)
	}
	if r.mediaStart.IsZero() {
		r.mediaStart = time.Now()
	}
	r.sentFrames = append(r.sentFrames, frame)
	r.seq++
}

// listConns returns every connection the voice simulator has seen since reset.
func (r *journeyRun) listConns() ([]VoiceConn, error) {
	return r.voice.Connections(context.Background())
}

// waitOurConn polls until a connection of this run's protocol, opened after
// the baseline, satisfies pred, and returns it.
func (r *journeyRun) waitOurConn(what string, pred func(VoiceConn) bool) VoiceConn {
	t := r.t
	t.Helper()
	var last []VoiceConn
	deadline := time.Now().Add(callTimeout)
	for {
		conns, err := r.listConns()
		if err == nil {
			last = conns
			for _, c := range conns {
				if c.Index > r.baseline && c.Protocol == simLabel(r.protocol) && pred(c) {
					return c
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; baseline=%d sim saw=%s; media frames sent=%d",
				what, r.baseline, describeConns(last), r.seq-1)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// describeConns is a compact view of the simulator's connections for failures.
func describeConns(conns []VoiceConn) string {
	var b strings.Builder
	for _, c := range conns {
		fmt.Fprintf(&b, " [index=%d protocol=%s open=%v path=%s]", c.Index, c.Protocol, c.Open, c.Path)
	}
	if b.Len() == 0 {
		return " none"
	}
	return b.String()
}

// connState returns the current view of connection index. A missing connection
// fails the test, because the sim never forgets a connection until reset.
func (r *journeyRun) connState(index int) VoiceConn {
	t := r.t
	t.Helper()
	conns, err := r.listConns()
	if err != nil {
		t.Fatalf("list voice connections: %v", err)
	}
	for _, c := range conns {
		if c.Index == index {
			return c
		}
	}
	t.Fatalf("voice connection %d is gone", index)
	return VoiceConn{}
}

// instructionsOf returns the instructions the app sent in its session setup
// (session.update for realtime, session.start for live), or "" if none yet.
func instructionsOf(c VoiceConn) string {
	for _, raw := range c.Messages {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		sess, _ := m["session"].(map[string]any)
		if s, ok := sess["instructions"].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// messagesOf returns the decoded client messages of one type, in arrival order.
// (Used by the barge-in and close checks.)
func messagesOf(c VoiceConn, typ string) []map[string]any {
	var out []map[string]any
	for _, raw := range c.Messages {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		if m["type"] == typ {
			out = append(out, m)
		}
	}
	return out
}
