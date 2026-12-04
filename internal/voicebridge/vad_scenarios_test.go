package voicebridge

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
)

// Scenario table for the VAD evidence. Each case logs one VAD_EVIDENCE line
// and asserts the bound that the case documents. Constants are chosen from
// these numbers (docs/protocol/FEASIBILITY.md §7).

// speechCase builds a clean caller signal at dBFS with lead and tail silence
// and returns it with its labelled region.
func speechCase(t *testing.T, name string, dBFS float64) ([]int16, region) {
	t.Helper()
	clip := atLevel(loadEval(t, name), dBFS)
	r, _ := labelSpeech(clip)
	sig := placeClip(make([]int16, (evalLead+len(clip)/evalFrame+evalTail)*evalFrame), clip, evalLead)
	return sig, region{r.start + evalLead, r.end + evalLead}
}

// noiseAt returns n samples of the named noise fixture at dBFS (whole-signal
// RMS).
func noiseAt(t *testing.T, name string, n int, dBFS float64) []int16 {
	t.Helper()
	return atRMS(loadEval(t, name)[:n], dBFS)
}

// TestVADEvidenceCleanSpeech measures caller speech at three realistic
// levels with no background. Every clip must be detected once.
func TestVADEvidenceCleanSpeech(t *testing.T) {
	for _, dbfs := range []float64{-24, -30, -36} {
		var all evalResult
		for _, name := range evalCallers {
			sig, r := speechCase(t, name, dbfs)
			starts, ends := runLeg(t, sig, nil)
			res := score(starts, ends, []region{r})
			all = merge(all, res)
		}
		all.log(t, fmt.Sprintf("clean_speech_%gdBFS", dbfs))
		if all.detected != all.utts {
			t.Errorf("clean speech at %g dBFS: %d of %d utterances detected", dbfs, all.detected, all.utts)
		}
	}
}

// TestVADEvidenceSpeechOverNoise measures caller speech over stationary white
// and pink noise at several SNRs. Speech is -30 dBFS; the noise is set by SNR.
func TestVADEvidenceSpeechOverNoise(t *testing.T) {
	for _, nz := range []string{"noise-white-seed110.ulaw", "noise-pink-seed111.ulaw"} {
		for _, snr := range []float64{20, 10, 0} {
			var all evalResult
			for _, name := range evalCallers {
				sig, r := speechCase(t, name, -30)
				bg := noiseAt(t, nz, len(sig), -30-snr)
				sig = placeClip(bg, sig, 0)
				starts, ends := runLeg(t, sig, nil)
				all = merge(all, score(starts, ends, []region{r}))
			}
			all.log(t, fmt.Sprintf("speech_over_%s_snr_%gdB", nz[:len(nz)-5], snr))
			// At SNR 10 dB and above every utterance is found with no false
			// onset. The bounds are only what the fixtures show. At 10 dB the
			// energy gate fragments some utterances into several starts, and
			// it can start late, so onset latency is not asserted here.
			// Fragmentation is recorded as a residual in FEASIBILITY.md §7.
			// At 0 dB the noise is as loud as speech and no energy gate can
			// separate them, so no bound is asserted there.
			if snr >= 10 {
				if all.detected != all.utts {
					t.Errorf("%s at SNR %g dB: %d of %d detected", nz, snr, all.detected, all.utts)
				}
				if all.falseOn > 0 {
					t.Errorf("%s at SNR %g dB: %d false onsets", nz, snr, all.falseOn)
				}
			}
		}
	}
}

// TestVADEvidenceNoiseOnly measures noise and hum alone. Nothing is speech, so
// every Start is a false onset.
func TestVADEvidenceNoiseOnly(t *testing.T) {
	for _, nz := range []string{"noise-white-seed110.ulaw", "noise-pink-seed111.ulaw", "hum-60hz.ulaw"} {
		for _, db := range []float64{-30, -40, -50} {
			sig := noiseAt(t, nz, evalNoise, db)
			starts, ends := runLeg(t, sig, nil)
			score(starts, ends, nil).log(t, fmt.Sprintf("noise_only_%s_%gdBFS", nz[:len(nz)-5], db))
			// A stationary line at -30 dBFS is speech-level (about 1036 RMS,
			// 32768 x 10^(-30/20), above the 520 absolute threshold) from its first frame, before
			// the floor has learned it. That false onset is a recorded limit
			// (FEASIBILITY.md §7), so it is not asserted away. Quieter noise
			// must produce none.
			if db <= -40 && len(starts) > 0 {
				t.Errorf("%s at %g dBFS: %d false onsets", nz, db, len(starts))
			}
		}
	}
}

// TestVADEvidenceClicks measures impulsive clicks, 5 ms and 10 ms at 20000
// full-scale, every 300 ms. Clicks are shorter than the onset window.
func TestVADEvidenceClicks(t *testing.T) {
	for _, burst := range []int{40, 80} {
		sig := clickTrain(evalNoise, burst)
		starts, ends := runLeg(t, sig, nil)
		score(starts, ends, nil).log(t, fmt.Sprintf("clicks_%dms_every_300ms", burst*1000/evalRate))
		if len(starts) > 0 {
			t.Errorf("%d ms clicks: %d false onsets", burst*1000/evalRate, len(starts))
		}
	}
}

// clickTrain is bursts of alternating ±20000 samples, one every 300 ms, over
// silence.
func clickTrain(n, burst int) []int16 {
	out := make([]int16, n)
	for start := 2400; start+burst < n; start += 2400 {
		for i := 0; i < burst; i++ {
			if i%2 == 0 {
				out[start+i] = 20000
			} else {
				out[start+i] = -20000
			}
		}
	}
	return out
}

// bargeCase is a caller barge-in at -30 dBFS, placed after a 1 s agent-only
// lead-in. The agent (-24 dBFS) plays from evalAgentAt and runs past the
// caller. erl is the echo return loss in dB, or a negative value for no echo.
// It returns the leg signal, the agent playout, and the caller's region.
func bargeCase(t *testing.T, name string, erl float64) (leg, agent []int16, r region) {
	t.Helper()
	agentClip := atLevel(loadEval(t, evalAgent), -24)
	sig, rg := speechCase(t, name, -30)
	lead := int(evalLeadIn / evalStep)
	caller := make([]int16, lead*evalFrame+len(sig))
	copy(caller[lead*evalFrame:], sig)
	rg = region{rg.start + lead, rg.end + lead}
	playout := make([]int16, len(caller))
	copy(playout[int(evalAgentAt*evalRate/time.Second):], agentClip)
	if erl < 0 {
		return caller, playout, rg
	}
	echo := echoOf(agentClip, erl, evalAgentAt, 100*time.Millisecond)
	mixed := placeClip(make([]int16, len(caller)), echo, 0)
	return mixSamples(mixed, caller), playout, rg
}

// cleanCase is the same caller at -30 dBFS with no agent audio, so its onset
// is the caller's own onset on this line. It is the reference for the
// no-echo delta.
func cleanCase(t *testing.T, name string) (leg []int16, r region) {
	t.Helper()
	sig, rg := speechCase(t, name, -30)
	lead := int(evalLeadIn / evalStep)
	caller := make([]int16, lead*evalFrame+len(sig))
	copy(caller[lead*evalFrame:], sig)
	return caller, region{rg.start + lead, rg.end + lead}
}

// firstAudible is the first frame of the placed caller leg whose RMS reaches
// the absolute threshold, the earliest frame the detector can call speech. The
// onset of a barge-in is measured from here, not from the envelope label: the
// label starts at the clip's quiet lead-in for some callers, which the
// detector cannot hear as speech.
func firstAudible(t *testing.T, name string) int {
	t.Helper()
	clean := atLevel(loadEval(t, name), -30)
	for k, x := range frameRMSEval(clean) {
		if x >= audio.VADThreshold {
			// speechCase places the clip after evalLead frames of silence, and
			// the lead-in places the caller after evalLeadIn.
			return k + evalLead + int(evalLeadIn/evalStep)
		}
	}
	return -1
}

// evalLeadIn is the agent-only playout before the caller starts, in time.
const evalLeadIn = time.Second

// firstStartFrom returns the first Start frame at or after frame from, or -1.
func firstStartFrom(starts []int, from int) int {
	for _, s := range starts {
		if s >= from {
			return s
		}
	}
	return -1
}

// evalNoEchoDelta is the largest allowed no-echo onset delta, in ms, between a
// caller's onset over agent playout and its onset with no agent audio.
const evalNoEchoDelta = 100

// evalToleratedERL is the lowest echo return loss, in dB, at which echo-only
// must give zero false onsets at the chosen suppression. Below it, residual
// echo is logged, not asserted.
const evalToleratedERL = 15.0

// onsetMs returns the onset of the caller's first Start, in ms after the first
// audible frame, or -1 when it is missed.
func onsetMs(starts []int, fa int) int {
	on := firstStartFrom(starts, fa)
	if on < 0 {
		return -1
	}
	return (on - fa) * 20
}

// TestVADEvidenceBargeInNoEcho is a caller barge-in over agent playout that
// returns no echo, for every caller. Its onset must be within
// evalNoEchoDelta ms of the same caller's onset with no agent audio. The
// absolute onsets are logged, not asserted, because some clips are slow to
// start on their own.
func TestVADEvidenceBargeInNoEcho(t *testing.T) {
	var all evalResult
	for _, name := range evalCallers {
		clean, _ := cleanCase(t, name)
		cleanStarts, _ := runLeg(t, clean, nil)
		fa := firstAudible(t, name)
		cleanMs := onsetMs(cleanStarts, fa)
		if cleanMs < 0 {
			t.Errorf("clean, %s: caller not detected", name)
			continue
		}

		leg, agent, r := bargeCase(t, name, -1)
		starts, ends := runLeg(t, leg, agent)
		all = merge(all, score(starts, ends, []region{r}))
		bargeMs := onsetMs(starts, fa)
		if bargeMs < 0 {
			t.Errorf("no echo, %s: caller not detected", name)
			continue
		}
		if d := bargeMs - cleanMs; d > evalNoEchoDelta {
			t.Errorf("no echo, %s: onset %d ms, clean %d ms, delta %d ms exceeds %d ms",
				name, bargeMs, cleanMs, d, evalNoEchoDelta)
		}
		t.Logf("VAD_EVIDENCE barge_no_echo caller=%s clean_onset_ms=%d barge_onset_ms=%d", name, cleanMs, bargeMs)
	}
	all.log(t, "barge_no_echo")
}

// TestVADEvidenceBargeInOverEcho is a caller barge-in over echo at ERL values
// at or above the tolerated ERL. Every caller must be detected within 500 ms
// of its first audible frame. Lower ERL values are logged, not asserted.
func TestVADEvidenceBargeInOverEcho(t *testing.T) {
	for _, erl := range []float64{6, 9, 12, 15, 20, 30} {
		var all evalResult
		for _, name := range evalCallers {
			leg, agent, r := bargeCase(t, name, erl)
			starts, ends := runLeg(t, leg, agent)
			all = merge(all, score(starts, ends, []region{r}))
			fa := firstAudible(t, name)
			ms := onsetMs(starts, fa)
			t.Logf("VAD_EVIDENCE barge_over_echo erl=%gdB caller=%s onset_ms_from_first_audible=%d", erl, name, ms)
			if erl < evalToleratedERL {
				continue
			}
			if ms < 0 {
				t.Errorf("ERL %g dB, %s: caller not detected", erl, name)
			} else if ms > 500 {
				t.Errorf("ERL %g dB, %s: onset %d ms after first audible frame, want <= 500 ms", erl, name, ms)
			}
		}
		all.log(t, fmt.Sprintf("barge_over_echo_erl_%gdB", erl))
	}
}

// TestVADEvidenceEchoOnlyNoFalseOnset asserts two things with no caller speech.
// At -24 dBFS, agent audio returning at ERL 15 dB or more starts no speech. The
// sweep gives the same result with the echo bound disabled (200 dB), so that
// part covers VADThreshold and onset, not the bound (FEASIBILITY.md §7). At
// -12 dBFS (a louder agent), ERL 20 dB or more starts no speech with the bound
// enabled. The gate-off run gives false onsets there, so that part covers the
// bound. ERL 6, 9 and 12 dB at -24 dBFS are logged, not asserted.
func TestVADEvidenceEchoOnlyNoFalseOnset(t *testing.T) {
	agent := atLevel(loadEval(t, evalAgent), -24)
	for _, erl := range []float64{6, 9, 12, 15, 20, 30} {
		echo := echoOf(agent, erl, evalAgentAt, 100*time.Millisecond)
		starts, ends := runLeg(t, echo, agent)
		score(starts, ends, nil).log(t, fmt.Sprintf("echo_only_erl_%gdB", erl))
		if erl >= evalToleratedERL && len(starts) > 0 {
			t.Errorf("echo at ERL %g dB started speech %d times", erl, len(starts))
		}
	}
	// Residual, logged not asserted: the tolerance depends on agent level. A
	// louder agent (-18 dBFS) leaks echo below ERL 20 dB (FEASIBILITY.md §7).
	for _, lvl := range []float64{-18, -30} {
		a := atLevel(loadEval(t, evalAgent), lvl)
		for _, erl := range []float64{9, 12, 15, 20} {
			echo := echoOf(a, erl, evalAgentAt, 100*time.Millisecond)
			starts, ends := runLeg(t, echo, a)
			score(starts, ends, nil).log(t, fmt.Sprintf("echo_only_agent_%gdBFS_erl_%gdB", lvl, erl))
		}
	}
	// Louder agent (-12 dBFS): the echo reference is large enough that the echo
	// bound exceeds VADThreshold, so the bound decides frames here. With the
	// bound at EchoSuppression 20 dB, ERL 20 dB and above gives no false onset.
	// The gate-off run (EchoSuppression 200) gives 1 and 2 false onsets at ERL
	// 20 and 25 dB (FEASIBILITY.md §7), so this assertion is the bound's benefit.
	loud := atLevel(loadEval(t, evalAgent), -12)
	for _, erl := range []float64{20, 25, 30} {
		echo := echoOf(loud, erl, evalAgentAt, 100*time.Millisecond)
		starts, ends := runLeg(t, echo, loud)
		score(starts, ends, nil).log(t, fmt.Sprintf("echo_only_loud_agent_-12dBFS_erl_%gdB", erl))
		if len(starts) > 0 {
			t.Errorf("loud echo at ERL %g dB started speech %d times with the echo bound", erl, len(starts))
		}
	}
}

// TestVADEvidenceSteadyLine is a steady 1000-RMS 60 Hz line for 1500 frames
// (30 s). The line is above VADThreshold and never quiet by the gate, so the
// noise floor never learns it. The detector starts once on it and does not
// end, which is the cost of not letting speech train its own floor
// (FEASIBILITY.md §7). The test asserts at most one Start. The End count is
// logged.
func TestVADEvidenceSteadyLine(t *testing.T) {
	const frames = 1500
	line := make([]int16, frames*evalFrame)
	for i := range line {
		line[i] = clip16(1000 * math.Sqrt2 * math.Sin(2*math.Pi*60*float64(i)/evalRate))
	}
	starts, ends := runLeg(t, line, nil)
	t.Logf("VAD_EVIDENCE steady_line_60Hz_1000rms frames=%d starts=%d ends=%d", frames, len(starts), len(ends))
	if len(starts) > 1 {
		t.Errorf("steady line: %d starts, want at most 1", len(starts))
	}
	// Forced turn end: mediaserver.go calls ResetCallerSpeech when
	// telnyx.MaxCallerTurn expires. Resetting every 750 frames (15 s) on the
	// same line re-arms the detector on each reset. Logged, and asserted as
	// one re-arm per reset.
	const resetEvery = 750
	b, err := New(audio.Format{Encoding: audio.PCMU, SampleRate: evalRate}, audio.Format{Encoding: audio.PCMU, SampleRate: evalRate}, time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Unix(0, 0)
	resets := 0
	reStarts := 0
	for k, p := range legFrames(line) {
		if k > 0 && k%resetEvery == 0 {
			b.ResetCallerSpeech()
			resets++
		}
		if _, err := b.CallerAudio(p, t0.Add(time.Duration(k)*evalStep)); err != nil {
			t.Fatal(err)
		}
		for _, e := range b.TakeSpeech() {
			if e == audio.SpeechStart {
				reStarts++
			}
		}
	}
	t.Logf("VAD_EVIDENCE steady_line_60Hz_1000rms_reset_every_750_frames resets=%d starts=%d", resets, reStarts)
	if reStarts != resets+1 {
		t.Errorf("steady line with %d resets: %d starts, want %d (one re-arm per reset)", resets, reStarts, resets+1)
	}
}

func mixSamples(a, b []int16) []int16 {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	out := make([]int16, n)
	for i := range out {
		var x, y float64
		if i < len(a) {
			x = float64(a[i])
		}
		if i < len(b) {
			y = float64(b[i])
		}
		out[i] = clip16(x + y)
	}
	return out
}

// TestVADEvidencePauses measures the intra-utterance pauses of the clean caller
// clips in 20 ms frames. A hangover shorter than a pause splits an utterance,
// so this sets the lower bound on the hangover.
func TestVADEvidencePauses(t *testing.T) {
	var pauses []float64
	for _, name := range evalCallers {
		_, ps := labelSpeech(atLevel(loadEval(t, name), -30))
		for _, p := range ps {
			pauses = append(pauses, float64(p))
		}
	}
	t.Logf("VAD_EVIDENCE pauses_frames n=%d p50=%.0f p90=%.0f p99=%.0f max=%.0f",
		len(pauses), pctEval(pauses, 0.5), pctEval(pauses, 0.9), pctEval(pauses, 0.99), pctEval(pauses, 1))
}

// merge adds two scenario results.
func merge(a, b evalResult) evalResult {
	return evalResult{
		utts:     a.utts + b.utts,
		detected: a.detected + b.detected,
		falseOn:  a.falseOn + b.falseOn,
		splits:   a.splits + b.splits,
		onset:    append(append([]float64(nil), a.onset...), b.onset...),
		end:      append(append([]float64(nil), a.end...), b.end...),
	}
}
