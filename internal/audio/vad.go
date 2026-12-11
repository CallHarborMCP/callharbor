package audio

import (
	"fmt"
	"math"
	"time"
)

// Local caller-speech detection. It is provider-neutral: it sees linear
// samples and a sample clock, never a provider event, so it works for any
// protocol. It is an RMS energy gate with an onset window and a hangover, and
// a tracked background noise floor. A frame is speech when its RMS reaches the
// speech gate, which is the larger of two bounds:
//
//   - VADThreshold, an absolute level below which nothing is speech;
//   - the tracked noise floor times NoiseMargin, so stationary line noise and
//     hum raise the gate to their own level.
//
// There is no echo gate. Agent audio that returns to the caller leg above the
// speech gate is read as caller speech, and it can interrupt the agent. The
// design relies on handset and network echo control for that (FEASIBILITY.md
// §7). The gate is an energy heuristic, not echo cancellation. Its thresholds
// are documented constants, not measured on live lines.

const (
	// VADFrame is the analysis window. Frames are counted in media time, so
	// the detector is deterministic regardless of Telnyx chunk size.
	VADFrame = 20 * time.Millisecond
	// VADOnset is how long speech-level energy must persist before Start.
	VADOnset = 60 * time.Millisecond
	// VADHangover is how long silence must persist before End.
	VADHangover = 400 * time.Millisecond
	// VADThreshold is the absolute RMS level, in int16 units, below which a
	// frame is never speech (about -36 dBFS).
	VADThreshold = 520.0
	// NoiseMargin is the factor a frame's RMS must exceed the tracked noise
	// floor by to count as speech. At 3.0 that is about 9.5 dB. NoiseMargin 0
	// is the plain energy gate (VADThreshold only, as on main). At 3.0 the floor
	// removes the measured noise false onsets (pink noise at 10 dB SNR: 1 to 0;
	// pink noise at -40 dBFS: 2 to 0). The extra fragmentation and the late
	// onset at 10 dB SNR come from this floor gate, which sits near the speech
	// p90 at that SNR. The plain energy gate alone still splits white-noise
	// speech into 8 edges there.
	// 2.5 and 4.0 were measured and fail (FEASIBILITY.md §7).
	NoiseMargin = 3.0
)

// Noise-floor adaptation per quiet frame, as a fraction of the difference.
// Falling is fast so the floor follows a quieter line within a few frames.
// Rising is slow so a rise in noise does not raise the gate in one step.
const (
	noiseFall = 0.2
	noiseRise = 0.01
)

// SpeechTransition is a detector edge.
type SpeechTransition int

const (
	// SpeechNone means no edge at this sample.
	SpeechNone SpeechTransition = iota
	// SpeechStart is the caller beginning an utterance.
	SpeechStart
	// SpeechEnd is the caller finishing an utterance after the hangover.
	SpeechEnd
)

func (t SpeechTransition) String() string {
	switch t {
	case SpeechStart:
		return "start"
	case SpeechEnd:
		return "end"
	}
	return "none"
}

// VAD detects caller speech from linear 16-bit samples at a fixed rate. It is
// not safe for concurrent use; the owning media loop serialises calls.
type VAD struct {
	frameLen   int // samples per analysis frame
	onsetN     int // consecutive speech frames needed for Start
	hangoverN  int // consecutive silence frames needed for End
	acc        []int16
	speakingN  int     // consecutive speech frames seen
	silentN    int     // consecutive silence frames seen
	floor      float64 // tracked background RMS, valid once floorSet
	floorSet   bool
	speaking   bool
	framesSeen uint64
	// frameSpeech is the speech-level result of the last judged frame, before
	// onset and hangover. It lets the owner see speech that has not yet
	// produced an edge.
	frameSpeech bool
}

// FrameSpeech reports whether the last judged frame was at speech level. It is
// independent of the onset window and the hangover, so it is true for a frame
// that has not yet produced a Start edge and for a frame inside the hangover.
func (v *VAD) FrameSpeech() bool { return v.frameSpeech }

// NewVAD creates a detector for sample rate rate.
func NewVAD(rate int) (*VAD, error) {
	f := Format{Encoding: L16, SampleRate: rate, LittleEndian: true}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	frameLen := f.Samples(VADFrame)
	if frameLen <= 0 {
		return nil, fmt.Errorf("audio: VAD frame too short at %d Hz", rate)
	}
	return &VAD{
		frameLen:  frameLen,
		onsetN:    ceilFrames(VADOnset),
		hangoverN: ceilFrames(VADHangover),
		acc:       make([]int16, 0, frameLen),
	}, nil
}

func ceilFrames(d time.Duration) int {
	return int((d + VADFrame - 1) / VADFrame)
}

// Speaking reports whether the detector is inside an utterance.
func (v *VAD) Speaking() bool { return v.speaking }

// Reset returns the detector to its silent start state, as if no utterance were
// open. It is used when the owner ends an utterance by policy (the forced turn
// bound) rather than by the detector's own hangover. A partial frame and the
// onset and hangover counters are cleared, so the next Start edge is judged
// from fresh audio. The noise floor is kept: it describes the line, not the
// utterance.
func (v *VAD) Reset() {
	v.acc = v.acc[:0]
	v.speakingN = 0
	v.silentN = 0
	v.speaking = false
}

// Process consumes samples and returns the transitions they produce, in
// order. Partial frames carry over to the next call. A frame is judged only
// once complete, so the result does not depend on how samples are chunked.
func (v *VAD) Process(samples []int16) []SpeechTransition {
	var out []SpeechTransition
	for len(samples) > 0 {
		need := v.frameLen - len(v.acc)
		n := need
		if n > len(samples) {
			n = len(samples)
		}
		v.acc = append(v.acc, samples[:n]...)
		samples = samples[n:]
		if len(v.acc) < v.frameLen {
			break
		}
		if t := v.judge(rmsOf(v.acc)); t != SpeechNone {
			out = append(out, t)
		}
		v.acc = v.acc[:0]
	}
	return out
}

// gate returns the smallest RMS that counts as speech for the next frame.
func (v *VAD) gate() float64 {
	g := VADThreshold
	if v.floorSet && v.floor*NoiseMargin > g {
		g = v.floor * NoiseMargin
	}
	return g
}

func (v *VAD) judge(rms float64) SpeechTransition {
	v.framesSeen++
	gate := v.gate()
	// The floor learns only from frames that are quiet by the gate and outside
	// an open utterance. Loud frames are not tracked, so speech that starts with
	// no silent lead-in cannot train the floor up to its own level and gate
	// itself out. A permanent rise in line noise that stays under the gate is
	// absorbed; one that is loud enough to be gated is not, and such a line
	// reads as speech (see the stuck-turn bound, telnyx.MaxCallerTurn).
	if !v.speaking && rms < gate {
		v.trackFloor(rms)
	}
	v.frameSpeech = rms >= gate
	if rms >= gate {
		v.speakingN++
		v.silentN = 0
		if !v.speaking && v.speakingN >= v.onsetN {
			v.speaking = true
			return SpeechStart
		}
		return SpeechNone
	}
	v.silentN++
	v.speakingN = 0
	if v.speaking && v.silentN >= v.hangoverN {
		v.speaking = false
		return SpeechEnd
	}
	return SpeechNone
}

// trackFloor moves the noise floor toward one quiet frame's RMS. Only frames
// below the gate reach it, so speech cannot seed or raise the floor. The first
// quiet frame sets it. Falling is fast and rising is slow.
func (v *VAD) trackFloor(rms float64) {
	if !v.floorSet {
		v.floor, v.floorSet = rms, true
		return
	}
	if rms < v.floor {
		v.floor += (rms - v.floor) * noiseFall
	} else {
		v.floor += (rms - v.floor) * noiseRise
	}
}

func rmsOf(s []int16) float64 {
	if len(s) == 0 {
		return 0
	}
	var sum float64
	for _, x := range s {
		f := float64(x)
		sum += f * f
	}
	return math.Sqrt(sum / float64(len(s)))
}
