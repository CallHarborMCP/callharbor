package voicebridge

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
)

// VAD measurement harness over independent fixtures (see
// internal/audio/testdata/vad/README.md). Every scenario is driven through
// Bridge.CallerAudio on the leg-rate path, the same path BridgeSink.Media uses,
// and agent audio is recorded with Bridge.AgentAudio at its playout time.
//
// Reproduce the evidence with:
//
//	mise exec -- go test -count=1 -run TestVAD -v ./internal/voicebridge/
//
// Speech labels come from each clean caller clip's own energy envelope
// (labelSpeech), never from the detector. A frame is speech when its RMS is at
// least 20 dB below the clip's 90th-percentile frame RMS, and the label is the
// span from the first to the last speech frame. Intra-utterance pauses are the
// runs of quiet frames inside that span.

const (
	evalRate    = 8000
	evalFrame   = 160                   // 20 ms at 8 kHz
	evalStep    = 20 * time.Millisecond // one leg frame
	evalLead    = 25                    // 0.5 s of silence before each clip
	evalTail    = 50                    // 1 s of silence after each clip
	evalNoise   = 8 * evalRate          // noise fixture length, samples
	evalAgentAt = 200 * time.Millisecond
)

// evalCallers are the caller clips in testdata/vad (speaker IDs in the README).
var evalCallers = []string{
	"caller-8297-275156-0001.ulaw",
	"caller-2086-149220-0007.ulaw",
	"caller-2035-147960-0001.ulaw",
	"caller-84-121123-0018.ulaw",
	"caller-1988-147956-0002.ulaw",
}

// evalAgent is the different-speaker agent clip used as far-end audio.
const evalAgent = "agent-2277-149896-0014.ulaw"

func loadEval(t *testing.T, name string) []int16 {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "audio", "testdata", "vad", name))
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, len(b))
	for i, c := range b {
		out[i] = audio.UlawToLinear(c)
	}
	return out
}

func frameRMSEval(s []int16) []float64 {
	out := make([]float64, len(s)/evalFrame)
	for k := range out {
		var sum float64
		for _, x := range s[k*evalFrame : (k+1)*evalFrame] {
			f := float64(x)
			sum += f * f
		}
		out[k] = math.Sqrt(sum / evalFrame)
	}
	return out
}

func pctEval(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	c := append([]float64(nil), vals...)
	sort.Float64s(c)
	return c[int(math.Round(p*float64(len(c)-1)))]
}

// levelOf is the clip's speech level: the 90th percentile of frame RMS.
func levelOf(s []int16) float64 { return pctEval(frameRMSEval(s), 0.9) }

func rmsAll(s []int16) float64 {
	var sum float64
	for _, x := range s {
		f := float64(x)
		sum += f * f
	}
	return math.Sqrt(sum / float64(len(s)))
}

func clip16(v float64) int16 {
	switch {
	case v > math.MaxInt16:
		return math.MaxInt16
	case v < math.MinInt16:
		return math.MinInt16
	}
	return int16(math.Round(v))
}

func scaleEval(s []int16, k float64) []int16 {
	out := make([]int16, len(s))
	for i, x := range s {
		out[i] = clip16(float64(x) * k)
	}
	return out
}

// atLevel scales s so that its speech level is dBFS (re int16 full scale).
func atLevel(s []int16, dBFS float64) []int16 {
	return scaleEval(s, 32768*math.Pow(10, dBFS/20)/levelOf(s))
}

// atRMS scales s so that its whole-signal RMS is dBFS.
func atRMS(s []int16, dBFS float64) []int16 {
	return scaleEval(s, 32768*math.Pow(10, dBFS/20)/rmsAll(s))
}

// region is a labelled speech span in 20 ms frames, [start, end).
type region struct{ start, end int }

// labelSpeech returns the span of a clean clip and its intra-utterance pauses
// in frames. Speech frames are at least 20 dB below the clip's level.
func labelSpeech(s []int16) (region, []int) {
	fr := frameRMSEval(s)
	lvl := levelOf(s) * 0.1
	first, last := -1, -1
	for k, r := range fr {
		if r >= lvl {
			if first < 0 {
				first = k
			}
			last = k
		}
	}
	if first < 0 {
		return region{}, nil
	}
	var pauses []int
	run := 0
	for k := first; k <= last; k++ {
		if fr[k] < lvl {
			run++
			continue
		}
		if run > 0 {
			pauses = append(pauses, run)
			run = 0
		}
	}
	return region{first, last + 1}, pauses
}

// placeClip lays clip over bg starting at frame lead, saturating the sum.
func placeClip(bg, clip []int16, lead int) []int16 {
	out := append([]int16(nil), bg...)
	off := lead * evalFrame
	for i, x := range clip {
		out[off+i] = clip16(float64(out[off+i]) + float64(x))
	}
	return out
}

// echoOf is the leg signal that the echo of agent makes: the agent starts at
// start, its echo returns delay later, attenuated by erl dB and μ-law
// round-tripped as the leg delivers it.
func echoOf(agent []int16, erl float64, start, delay time.Duration) []int16 {
	gain := math.Pow(10, -erl/20)
	d := int((start + delay) * evalRate / time.Second)
	out := make([]int16, d+len(agent))
	for i, x := range agent {
		out[d+i] = audio.UlawToLinear(audio.LinearToUlaw(clip16(float64(x) * gain)))
	}
	return out
}

// legFrames splits linear samples into μ-law 20 ms payloads.
func legFrames(s []int16) [][]byte {
	var out [][]byte
	for k := 0; (k+1)*evalFrame <= len(s); k++ {
		p := make([]byte, evalFrame)
		for i, x := range s[k*evalFrame : (k+1)*evalFrame] {
			p[i] = audio.LinearToUlaw(x)
		}
		out = append(out, p)
	}
	return out
}

// newEvalBridge returns a bridge on the evaluation's PCMU leg and provider
// formats, with the tolerance and grace the harness uses everywhere.
func newEvalBridge(t *testing.T) *Bridge {
	t.Helper()
	f := audio.Format{Encoding: audio.PCMU, SampleRate: evalRate}
	b, err := New(f, f, time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// runLeg feeds caller frames through a bridge that carries agent audio. The
// agent chunks are recorded at their play time, as a provider streaming
// ahead of real time would send them, and each caller frame is judged at its
// own arrival time. It returns the frame index of every Start and End edge.
func runLeg(t *testing.T, caller, agent []int16) (starts, ends []int) {
	t.Helper()
	t0 := time.Unix(0, 0)
	b := newEvalBridge(t)
	chunks := legFrames(agent)
	next := 0
	for k, p := range legFrames(caller) {
		now := t0.Add(time.Duration(k) * evalStep)
		// Agent chunks are queued 200 ms before their play time.
		for next < len(chunks) {
			play := t0.Add(evalAgentAt + time.Duration(next)*evalStep)
			if play.Sub(now) > 200*time.Millisecond {
				break
			}
			out, err := b.ConvertAgent(chunks[next])
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.Send(audio.SourceRef{ItemID: "agent"}, len(out), len(out), now); err != nil {
				t.Fatal(err)
			}
			next++
		}
		if _, err := b.CallerAudio(p); err != nil {
			t.Fatal(err)
		}
		for _, e := range b.TakeSpeech() {
			switch e {
			case audio.SpeechStart:
				starts = append(starts, k)
			case audio.SpeechEnd:
				ends = append(ends, k)
			}
		}
	}
	return starts, ends
}

// evalResult scores one scenario over a set of labelled regions.
type evalResult struct {
	utts, detected, falseOn, splits int
	onset, end                      []float64
}

// score matches each labelled region to edges. A Start inside a region is its
// onset; a Start outside every region is a false onset. Extra Starts inside a
// detected region, and Ends before the labelled end, are splits. The end
// latency is the first End at or after the labelled end, minus that end.
func score(starts, ends []int, regions []region) evalResult {
	var r evalResult
	r.utts = len(regions)
	first := make([]int, len(regions))
	for i := range first {
		first[i] = -1
	}
	inRegion := func(k int) int {
		for i, rg := range regions {
			if k >= rg.start && k < rg.end {
				return i
			}
		}
		return -1
	}
	for _, k := range starts {
		i := inRegion(k)
		if i < 0 {
			r.falseOn++
			continue
		}
		if first[i] < 0 {
			first[i] = k
		} else {
			r.splits++
		}
	}
	for i, rg := range regions {
		if first[i] < 0 {
			continue
		}
		r.detected++
		r.onset = append(r.onset, float64(first[i]-rg.start)*20)
		for _, e := range ends {
			if e < first[i] {
				continue
			}
			if e < rg.end {
				r.splits++
				continue
			}
			r.end = append(r.end, float64(e-rg.end)*20)
			break
		}
	}
	return r
}

func (r evalResult) log(t *testing.T, name string) {
	t.Helper()
	t.Logf("VAD_EVIDENCE scenario=%s utterances=%d detected=%d missed=%d false_onsets=%d splits=%d onset_ms_p50=%s onset_ms_max=%s end_ms_p50=%s end_ms_max=%s",
		name, r.utts, r.detected, r.utts-r.detected, r.falseOn, r.splits,
		ms(r.onset, 0.5), ms(r.onset, 1), ms(r.end, 0.5), ms(r.end, 1))
}

func ms(vals []float64, p float64) string {
	if len(vals) == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f", pctEval(vals, p))
}
