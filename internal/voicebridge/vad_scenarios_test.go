package voicebridge

import (
	"fmt"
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

// noiseLevelOver returns background noise of n samples at dBFS (whole-signal
// RMS), taken from the named fixture.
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
			// A stationary line at -30 dBFS is speech-level (about 1060 RMS,
			// above the 520 absolute threshold) from its first frame, before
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

// TestVADEvidenceEchoOnly measures the agent clip re-entering the caller leg as
// echo, with no caller speech, at several echo return losses. The agent is
// also being played on the bridge, so the echo reference is live. Echo must
// never start speech.
func TestVADEvidenceEchoOnly(t *testing.T) {
	agent := atLevel(loadEval(t, evalAgent), -24)
	for _, erl := range []float64{6, 12, 20} {
		echo := echoOf(agent, erl, evalAgentAt, 100*time.Millisecond)
		starts, ends := runLeg(t, echo, agent)
		score(starts, ends, nil).log(t, fmt.Sprintf("echo_only_erl_%gdB", erl))
		if erl >= audio.EchoReturnLoss-audio.EchoMargin && len(starts) > 0 {
			t.Errorf("echo at ERL %g dB started speech %d times", erl, len(starts))
		}
	}
}

// TestVADEvidenceBargeInOverEcho measures a caller barge-in at -30 dBFS over
// the echo of agent audio at -24 dBFS. The caller must still start speech.
func TestVADEvidenceBargeInOverEcho(t *testing.T) {
	agent := atLevel(loadEval(t, evalAgent), -24)
	for _, erl := range []float64{6, 12, 20} {
		sig, r := speechCase(t, evalCallers[0], -30)
		echo := echoOf(agent, erl, evalAgentAt, 100*time.Millisecond)
		mixed := placeClip(make([]int16, len(sig)), echo, 0)
		mixed = mixSamples(mixed, sig)
		starts, ends := runLeg(t, mixed, agent)
		res := score(starts, ends, []region{r})
		res.log(t, fmt.Sprintf("barge_over_echo_erl_%gdB", erl))
		if res.detected != res.utts {
			t.Errorf("barge-in at ERL %g dB: %d of %d detected", erl, res.detected, res.utts)
		}
		// Documented limit: at ERL 20 dB a caller at -30 dBFS is below the
		// echo reference plus margin, so onset waits for the echo to fade. The
		// bound holds for ERL up to the assumed EchoReturnLoss.
		if erl <= audio.EchoReturnLoss && len(res.onset) > 0 && res.onset[0] > 200 {
			t.Errorf("barge-in at ERL %g dB: onset %.0f ms exceeds 200 ms", erl, res.onset[0])
		}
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
