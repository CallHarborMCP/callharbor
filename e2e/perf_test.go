//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"
)

// perfIdleWindow is how long the idle window holds the stack with no call.
const perfIdleWindow = 30 * time.Second

// perfSettleWindow is a quiet pause with no test activity. It runs before the
// idle window and again after all setup and hashing, before the first drive
// window. It was intended to let hash memory drain before the drive windows.
// In the measured run it did not: anon memory stayed at a 66–70 MiB plateau
// through the whole pause and fell only at the first drive window's begin mark
// (see performance.md, Resources per window).
const perfSettleWindow = 10 * time.Second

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
// Memory order. The server hashes passwords with Argon2id (internal/identity)
// at setup, user creation and password login. Earlier runs showed the
// anonymous-memory level stepping up after those logins, so the setup is kept
// out of the measured windows: the idle window runs first, before any admin
// setup, and every admin setup, user creation and login happens before the
// first drive window. The memory that remains after setup is reported with the
// results, not removed.
//
// Windows, in order: idle; then for each mode, one call driven through drive
// (stage latencies), one journey call (barge-in latency, from the journey's own
// measurement), and perfConcurrent simultaneous calls driven through drive.
func TestPerf(t *testing.T) {
	requirePhase(t, phasePerf)
	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}

	// The settle runs before the idle mark, so the idle window starts after the
	// process has been quiet for a while, not in the middle of startup.
	time.Sleep(perfSettleWindow)
	t.Run("idle", func(t *testing.T) {
		markWindow(t, "idle", "begin")
		time.Sleep(perfIdleWindow)
		markWindow(t, "idle", "end")
	})

	ensureAdmin(t, cfg)
	admin := loginAdmin(t, cfg)
	signer, err := LoadSigner(cfg.WebhookKeyFile)
	if err != nil {
		t.Fatalf("webhook signer: %v", err)
	}
	prepared := make(map[string]perfModeUsers, len(journeyModes))
	for _, protocol := range journeyModes {
		prepared[protocol] = perfPrepareMode(t, cfg, admin, protocol)
	}
	time.Sleep(perfSettleWindow)

	for _, protocol := range journeyModes {
		t.Run(protocol, func(t *testing.T) {
			u := prepared[protocol]
			perfWindowRun(t, cfg, signer, "1_"+protocol, protocol, u.one)
			perfBargeCall(t, cfg, signer, protocol, u.barge)
			perfWindowRun(t, cfg, signer, fmt.Sprintf("%d_%s", perfConcurrent, protocol), protocol, u.many)
		})
	}
}

// perfUser is one prepared window user: a logged-in session and the telephony
// profile id its calls use.
type perfUser struct {
	sess  *Session
	telID string
}

// perfModeUsers is the users one protocol needs: one for the single drive call,
// one for the journey call, and perfConcurrent for the concurrent window.
type perfModeUsers struct {
	one, barge, many []perfUser
}

// perfPrepareMode creates and logs in every user one protocol's windows need.
// It is the only place the perf path hashes passwords.
func perfPrepareMode(t *testing.T, cfg Config, admin *Session, protocol string) perfModeUsers {
	t.Helper()
	return perfModeUsers{
		one:   perfPrepareUsers(t, cfg, admin, "1_"+protocol, 1),
		barge: perfPrepareUsers(t, cfg, admin, "barge_"+protocol, 1),
		many:  perfPrepareUsers(t, cfg, admin, fmt.Sprintf("%d_%s", perfConcurrent, protocol), perfConcurrent),
	}
}

// perfPrepareUsers creates n users for one window, each with recording opted in
// and one telephony profile, and logs each in.
func perfPrepareUsers(t *testing.T, cfg Config, admin *Session, window string, n int) []perfUser {
	t.Helper()
	users := make([]perfUser, n)
	for i := range users {
		sess, telID := telephonyUser(t, cfg, admin, fmt.Sprintf("perf-%s-%d", window, i))
		users[i] = perfUser{sess: sess, telID: telID}
	}
	return users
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
func perfBargeCall(t *testing.T, cfg Config, signer *Signer, protocol string, u []perfUser) {
	t.Helper()
	window := "barge_" + protocol
	user, telID := u[0].sess, u[0].telID
	markWindow(t, window, "begin")
	_, callID := runJourneyBounded(t, cfg, user, protocol, telID, signer, 0)
	markWindow(t, window, "end")
	logRecordingBytes(t, window, protocol, 0, user, callID)
}

// perfWindowRun runs one call per prepared user of one protocol at once through
// drive, and logs per-call stage latencies. Each call's AI profile and call
// creation run before the begin mark, so the marks bracket the drive only, and
// the samples cover the media path. No password is hashed in the window.
func perfWindowRun(t *testing.T, cfg Config, signer *Signer, window, protocol string, u []perfUser) {
	t.Helper()
	n := len(u)
	calls := make([]*concurrentCall, n)
	users := make([]*Session, n)
	for i := 0; i < n; i++ {
		user, telID := u[i].sess, u[i].telID
		users[i] = user
		setDefaultAIProfile(t, user, setupAIProfile(t, user, cfg, protocol, simEndpoint(protocol)))
		sess := errorsMCP(t, cfg, user)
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
		calls[i].callID = makeCallTo(t, sess, telID, calleeNumber, "perf-"+objective, objective, "Performance measurement for "+objective+".")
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
	logLatencies(t, window, protocol, idx, "caller_send_to_sim_receive", callerStageLatencies(t, conn, c.sentAt))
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
// the time from its send to its receive. The sequence tag is read back from the
// frame's audio, so the pairing does not depend on arrival order.
func callerStageLatencies(t *testing.T, conn VoiceConn, sentAt []time.Time) []time.Duration {
	t.Helper()
	var out []time.Duration
	for _, a := range callerAppends(t, conn) {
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

// callerAppends pairs every captured caller append with its receive time. The
// frames come from callerAppendFrames, the same decode the caller duplex check
// uses. The simulator records one AppendNS entry per captured append, under the
// same capture bound and in the same order (internal/voicesim/scripted.go
// recordAt), so the two lists line up by index. A length mismatch fails the
// test rather than pairing frames with the wrong times. An append whose audio
// does not decode still takes its slot; its tag is 0, which matches no sent
// frame and is counted as not delivered.
func callerAppends(t *testing.T, conn VoiceConn) []callerAppend {
	t.Helper()
	frames := callerAppendFrames(t, conn)
	if len(frames) != len(conn.AppendNS) {
		t.Fatalf("voice sim connection %d: %d captured caller appends but %d receive times; cannot pair them", conn.Index, len(frames), len(conn.AppendNS))
	}
	out := make([]callerAppend, len(frames))
	for i, f := range frames {
		out[i] = callerAppend{seq: callerSeqOf(f), at: conn.AppendNS[i]}
	}
	return out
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
	for _, a := range callerAppends(t, conn) {
		appended = append(appended, tagOf(a.seq))
	}
	assertCallerDuplex(t, sentTags, appended)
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
