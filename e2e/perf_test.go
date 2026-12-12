//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// perfIdleWindow is how long the idle window holds the stack with no call.
const perfIdleWindow = 30 * time.Second

// perfConcurrent is the number of simultaneous calls in a concurrent window.
// Each call has its own user, so the per-user concurrency limit (default 3)
// is not reached.
const perfConcurrent = 3

// perfCallerFrames is the caller audio per concurrent call: 1000 frames of
// 20 ms, about 20 s. The sequence tag repeats every 1024 frames, so every frame
// is unique within a call.
const perfCallerFrames = 1000

// perfSpeechFrames is the loud caller prefix of a perf call. The rest is quiet.
const perfSpeechFrames = 25

// TestPerf is the opt-in performance measurement. It runs only in phase perf,
// never in the main gate. It asserts correctness only: every call completes,
// every agent byte reaches its own stream, and the simulator records every
// caller append. It never asserts a latency or throughput threshold. The
// numbers are logged as PERF_* and E2E_BARGEIN_LATENCY lines for
// scripts/perf-compose.sh to collect.
//
// Windows, in order, for each mode: idle; one call driven through drive (stage
// latencies); one journey call (barge-in latency, from the journey's own
// measurement); and perfConcurrent simultaneous calls driven through drive.
func TestPerf(t *testing.T) {
	requirePhase(t, phasePerf)
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ensureAdmin(t, cfg)
	admin := loginAdmin(t, cfg)
	signer, err := LoadSigner(cfg.WebhookKeyFile)
	if err != nil {
		t.Fatalf("webhook signer: %v", err)
	}

	t.Run("idle", func(t *testing.T) {
		markWindow(t, "idle", "begin")
		time.Sleep(perfIdleWindow)
		markWindow(t, "idle", "end")
	})
	for _, protocol := range journeyModes {
		t.Run(protocol, func(t *testing.T) {
			perfWindowRun(t, cfg, admin, signer, "1_"+protocol, protocol, 1)
			perfBargeCall(t, cfg, admin, signer, protocol)
			perfWindowRun(t, cfg, admin, signer, fmt.Sprintf("%d_%s", perfConcurrent, protocol), protocol, perfConcurrent)
		})
	}
}

// markWindow logs a PERF_MARK line with the UTC instant. The shell script joins
// these lines with the sampler CSV to bound each window.
func markWindow(t *testing.T, window, edge string) {
	t.Helper()
	t.Logf("PERF_MARK %s %s %s", time.Now().UTC().Format(time.RFC3339Nano), window, edge)
}

// perfBargeCall runs one journey call for one protocol. The journey measures
// barge-in and logs E2E_BARGEIN_LATENCY itself. The perf path passes bound 0,
// so the journey's 2000 ms sanity bound is off here and nothing about latency
// is asserted. The window marks bracket the whole journey call.
func perfBargeCall(t *testing.T, cfg Config, admin *Session, signer *Signer, protocol string) {
	t.Helper()
	window := "barge_" + protocol
	user, telID := telephonyUser(t, cfg, admin, "perf-"+window)
	markWindow(t, window, "begin")
	_, callID := runJourneyBounded(t, cfg, user, protocol, telID, signer, 0)
	markWindow(t, window, "end")
	logRecordingBytes(t, window, protocol, 0, user, callID)
}

// perfWindowRun runs n calls of one protocol at once through drive, each from
// its own user and objective, and logs per-call stage latencies. The marks
// bracket the drive only, so the samples cover the media path.
func perfWindowRun(t *testing.T, cfg Config, admin *Session, signer *Signer, window, protocol string, n int) {
	t.Helper()
	calls := make([]*concurrentCall, n)
	sessions := make([]*mcp.ClientSession, n)
	users := make([]*Session, n)
	for i := 0; i < n; i++ {
		user, telID := telephonyUser(t, cfg, admin, fmt.Sprintf("perf-%s-%d", window, i))
		users[i] = user
		setDefaultAIProfile(t, user, setupAIProfile(t, user, cfg, protocol, simEndpoint(protocol)))
		sessions[i] = errorsMCP(t, cfg, user)
		objective := fmt.Sprintf("perf-%s-%d", window, i)
		calls[i] = &concurrentCall{
			name:         fmt.Sprintf("%s-%d", window, i),
			protocol:     protocol,
			tag:          byte(0x50 + i),
			objective:    objective,
			transcript:   "Perf window " + objective,
			tagCaller:    true,
			callerFrames: perfCallerFrames,
		}
		calls[i].callID = makeCallTo(t, sessions[i], telID, calleeNumber, "perf-"+objective, objective, "Performance measurement for "+objective+".")
	}

	markWindow(t, window, "begin")
	errs := driveAll(context.Background(), cfg, signer, NewTelnyxControl(cfg), calls)
	markWindow(t, window, "end")
	for i, c := range calls {
		if errs[i] != nil {
			t.Errorf("%s: %v", c.name, errs[i])
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	assertNoCrossStream(t, calls)
	voice := NewVoiceControl(cfg.httpClient(), voiceBase(cfg, protocol), cfg.VoiceControlKey)
	for i, c := range calls {
		conn, err := connByIndex(context.Background(), voice, c.simIndex)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		logCallStages(t, window, protocol, i, c, conn)
		logRecordingBytes(t, window, protocol, i, users[i], c.callID)
	}
}

// logRecordingBytes logs one call's recording size from the REST metadata after
// it finalizes. The service sets byte_count to WAVHeaderSize plus the PCM byte
// count (internal/service/recording.go), so the logged wav_bytes is the whole
// WAV file: a 44-byte header and 2 channels of 16-bit PCM at 8 kHz.
func logRecordingBytes(t *testing.T, window, protocol string, idx int, user *Session, callID string) {
	t.Helper()
	body := waitRecordingFinalized(t, user, callID)
	m := assertRecordingMeta(t, body)
	t.Logf("PERF_RECORDING window=%s protocol=%s call=%d wav_bytes=%d channels=%d sample_rate=%d", window, protocol, idx, m.ByteCount, m.Channels, m.SampleRate)
}

// connByIndex returns the simulator connection with the given index, read after
// the window ends. It fails if the connection is gone.
func connByIndex(ctx context.Context, voice *VoiceControl, index int) (VoiceConn, error) {
	conns, err := voice.Connections(ctx)
	if err != nil {
		return VoiceConn{}, err
	}
	for _, c := range conns {
		if c.Index == index {
			return c, nil
		}
	}
	return VoiceConn{}, fmt.Errorf("simulator connection %d not found", index)
}

// logCallStages logs one call's stage latencies. Each value is a loopback
// emulator delay, not a network or provider timing.
//
//   - start_to_connect: media start to the simulator accepting the connection.
//   - caller_send_to_sim_receive: caller frame sent to the simulator's receive
//     of the same frame. Frames are matched by their sequence tag.
//   - agent_push_to_stream_frame: agent chunk pushed to the first Telnyx media
//     frame that carries it. Chunks are matched by their unique tagged payload.
func logCallStages(t *testing.T, window, protocol string, idx int, c *concurrentCall, conn VoiceConn) {
	t.Helper()
	assertCallerTagsInOrder(t, c.name, conn, len(c.sentAt))
	if conn.OpenedNS > 0 && !c.startAt.IsZero() {
		ms := time.Unix(0, conn.OpenedNS).Sub(c.startAt).Milliseconds()
		t.Logf("PERF_STAGE window=%s protocol=%s call=%d stage=start_to_connect n=1 ms=%d", window, protocol, idx, ms)
	}
	logLatencies(t, window, protocol, idx, "caller_send_to_sim_receive", callerStageLatencies(conn, c.sentAt))
	c.mu.Lock()
	agent := agentStageLatencies(c.received, c.recvAt, c.agentAt, c.tag)
	first, firstOK := firstAudioLatency(c.recvAt, c.agentAt)
	delivery, deliveryOK := agentDeliveryEnd(c.received, c.recvAt, c.agentAt, c.tag)
	c.mu.Unlock()
	logLatencies(t, window, protocol, idx, "agent_push_to_stream_frame", agent)
	// First audio: the first agent push to the first outbound media frame to
	// arrive after it. It runs on the sut's clock, from the push to the arrival.
	if firstOK {
		t.Logf("PERF_FIRST_AUDIO window=%s protocol=%s call=%d ms=%.2f", window, protocol, idx, float64(first)/float64(time.Millisecond))
	}
	// Delivery end: the last media frame carrying this call's agent audio, from
	// the first push. It is not an interruption measure; no barge occurs here.
	if deliveryOK {
		t.Logf("PERF_AGENT_END window=%s protocol=%s call=%d last_media_after_push_ms=%.2f", window, protocol, idx, float64(delivery)/float64(time.Millisecond))
	}
}

// firstAudioLatency returns the time from the first agent push to the first
// received frame that arrived after it. The bool is false if there is none.
func firstAudioLatency(recvAt, agentAt []time.Time) (time.Duration, bool) {
	if len(agentAt) == 0 {
		return 0, false
	}
	for _, at := range recvAt {
		if at.After(agentAt[0]) {
			return at.Sub(agentAt[0]), true
		}
	}
	return 0, false
}

// agentDeliveryEnd returns the time from the first agent push to the last
// received frame that carries this call's agent audio. It is the delivery end
// of agent audio on the Telnyx leg, not handset silence. The bool is false if
// none.
func agentDeliveryEnd(frames [][]byte, recvAt, agentAt []time.Time, tag byte) (time.Duration, bool) {
	if len(agentAt) == 0 {
		return 0, false
	}
	var last time.Time
	found := false
	for j, f := range frames {
		if j >= len(recvAt) {
			break
		}
		audio := streamAudioFor([][]byte{f})
		for i := 0; i < concurrencyChunks && i < len(agentAt); i++ {
			if bytes.Contains(audio, taggedPayload(tag, i)) {
				if recvAt[j].After(last) {
					last = recvAt[j]
				}
				found = true
				break
			}
		}
	}
	if !found {
		return 0, false
	}
	return last.Sub(agentAt[0]), true
}

// callerStageLatencies returns, for each caller frame the simulator captured,
// the time from its send to its receive. Captured appends are in arrival order
// and AppendNS is parallel to them. The sequence tag is read back from the
// frame's audio, so the pairing does not depend on arrival order.
func callerStageLatencies(conn VoiceConn, sentAt []time.Time) []time.Duration {
	var out []time.Duration
	for _, a := range callerAppends(conn) {
		if a.seq < 1 || a.seq > len(sentAt) {
			continue
		}
		out = append(out, time.Unix(0, a.at).Sub(sentAt[a.seq-1]))
	}
	return out
}

// callerAppend is one captured caller audio append that decoded cleanly: its
// sequence tag and the simulator's receive time for it.
type callerAppend struct {
	seq int
	at  int64
}

// callerAppends pairs every captured audio append with its receive time. The
// simulator records one AppendNS entry per captured append, in the same order,
// so the lists line up by index. Appends are found by type alone, so an append
// whose audio does not decode still takes its slot; its tag is 0, which matches
// no sent frame and is counted as not delivered.
func callerAppends(conn VoiceConn) []callerAppend {
	var out []callerAppend
	ai := 0
	for _, raw := range conn.Messages {
		if !isCallerAppend(raw) {
			continue
		}
		if ai >= len(conn.AppendNS) {
			break
		}
		at := conn.AppendNS[ai]
		ai++
		_, audio := appendOf(raw)
		out = append(out, callerAppend{seq: callerSeqOf(audio), at: at})
	}
	return out
}

// isCallerAppend reports whether a captured message is an audio append, by
// event type only, for either protocol.
func isCallerAppend(raw json.RawMessage) bool {
	var m struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	return m.Type == "input_audio_buffer.append" || m.Type == "session.input_audio.append"
}

// assertCallerTagsInOrder checks the captured caller appends against the send
// count, through the same rule as assertCallerDuplex: at least 90% of the
// frames must arrive, and the tags of the ones that do must be strictly
// increasing. The latency pairing trusts these tags, so a wrong decode would
// give plausible but meaningless numbers.
func assertCallerTagsInOrder(t *testing.T, name string, conn VoiceConn, sent int) {
	t.Helper()
	// Each frame is reduced to its 2-byte sequence tag, so assertCallerDuplex
	// compares tags for equality. Sequence numbers are below callerTagPeriod.
	tagOf := func(seq int) []byte { return []byte{byte(seq >> 8), byte(seq)} }
	var sentTags, appended [][]byte
	for i := 1; i <= sent; i++ {
		sentTags = append(sentTags, tagOf(i))
	}
	for _, a := range callerAppends(conn) {
		appended = append(appended, tagOf(a.seq))
	}
	assertCallerDuplex(t, sentTags, appended)
}

// appendOf returns the event type and decoded audio of a captured audio append,
// or an empty type for any other message.
func appendOf(raw json.RawMessage) (string, []byte) {
	var m struct {
		Type  string `json:"type"`
		Audio string `json:"audio"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return "", nil
	}
	if m.Type != "input_audio_buffer.append" && m.Type != "session.input_audio.append" {
		return "", nil
	}
	b, err := base64.StdEncoding.DecodeString(m.Audio)
	if err != nil {
		return "", nil
	}
	return m.Type, b
}

// callerSeqOf reads the sequence number that callerFrame wrote into the low
// bits of the first callerTagBytes bytes. It returns 0 for a short frame.
func callerSeqOf(audio []byte) int {
	if len(audio) < callerTagBytes {
		return 0
	}
	seq := 0
	for k := 0; k < callerTagBytes; k++ {
		seq |= int(audio[k]&0x03) << (2 * k)
	}
	return seq
}

// agentStageLatencies returns, for each agent chunk, the time from its push to
// the arrival of the first outbound media frame carrying that chunk. A chunk
// with no matching frame contributes no sample.
func agentStageLatencies(frames [][]byte, recvAt, agentAt []time.Time, tag byte) []time.Duration {
	var out []time.Duration
	for i := 0; i < concurrencyChunks && i < len(agentAt); i++ {
		want := taggedPayload(tag, i)
		for j, f := range frames {
			if j >= len(recvAt) {
				break
			}
			if bytes.Contains(streamAudioFor([][]byte{f}), want) {
				out = append(out, recvAt[j].Sub(agentAt[i]))
				break
			}
		}
	}
	return out
}

// logLatencies logs one stage's sample with p50, p95, p99 and max. A stage with
// no samples logs n=0 and no percentiles.
func logLatencies(t *testing.T, window, protocol string, idx int, stage string, d []time.Duration) {
	t.Helper()
	if len(d) == 0 {
		t.Logf("PERF_STAGE window=%s protocol=%s call=%d stage=%s n=0", window, protocol, idx, stage)
		return
	}
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	t.Logf("PERF_STAGE window=%s protocol=%s call=%d stage=%s n=%d p50_ms=%.2f p95_ms=%.2f p99_ms=%.2f max_ms=%.2f",
		window, protocol, idx, stage, len(s),
		pct(s, 50), pct(s, 95), pct(s, 99), float64(s[len(s)-1])/float64(time.Millisecond))
}

// pct returns the nearest-rank percentile of a sorted slice, in milliseconds.
func pct(sorted []time.Duration, p int) float64 {
	rank := (p*len(sorted) + 99) / 100
	if rank < 1 {
		rank = 1
	}
	return float64(sorted[rank-1]) / float64(time.Millisecond)
}
