package audio

import (
	"fmt"
	"math"
	"time"
)

// Local caller-speech detection. It is provider-neutral: it sees linear
// samples and a sample clock, never a provider event, so it works for any
// protocol. A frame is speech when its RMS reaches the speech gate, which is
// the largest of three bounds:
//
//   - VADThreshold, an absolute level below which nothing is speech;
//   - a tracked background noise floor times NoiseMargin, so stationary line
//     noise and hum raise the gate to their own level;
//   - the echo reference minus EchoReturnLoss plus EchoMargin, when the caller
//     reference reports agent audio that is still audible on the leg (see
//     Process). Agent audio that re-enters the caller leg is an echo of that
//     audio and must not read as caller speech.
//
// Onset and hangover are counted in media time. The gate is an energy
// heuristic, not echo cancellation: an echo louder than the assumed return loss
// still reads as speech. The fixture evidence and the chosen constants are in
// docs/protocol/FEASIBILITY.md §7 ("VAD measurements").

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
	// floor by to count as speech (6 dB).
	NoiseMargin = 3.0
	// EchoReturnLoss is the assumed return loss, in dB, of agent audio on the
	// caller leg. It is an assumption, not a measured line value. The gate is
	// the reference scaled by -(EchoReturnLoss-EchoMargin) dB, so echo whose
	// true return loss is above EchoReturnLoss-EchoMargin (6 dB) is suppressed,
	// and louder echo reads as speech.
	EchoReturnLoss = 12.0
	// EchoMargin is how many dB above the expected echo (at EchoReturnLoss) a
	// caller frame must be to count as speech (6 dB).
	EchoMargin = 6.0
)

// Noise-floor adaptation per silent frame, as a fraction of the difference.
// Falling is fast so the floor follows a quieter line within a few frames.
// Rising is slow so a rise in noise does not raise the gate in one step.
const (
	noiseFall = 0.2
	noiseRise = 0.01
)

// echoGateRatio scales the echo reference to the smallest caller RMS that can
// be speech: the expected echo level plus EchoMargin.
var echoGateRatio = math.Pow(10, -(EchoReturnLoss-EchoMargin)/20)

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
	frameLen  int // samples per analysis frame
	onsetN    int // consecutive speech frames needed for Start
	hangoverN int // consecutive silence frames needed for End
	acc       []int16
	speakingN int     // consecutive speech frames seen
	silentN   int     // consecutive silence frames seen
	floor     float64 // tracked background RMS, valid once floorSet
	floorSet  bool
	speaking  bool
}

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
//
// echoRef is the RMS, in int16 units, of agent audio that is audible on the
// leg at the time of these samples, or 0 when none is. It gates the frames
// judged in this call. A frame is judged against the reference of the call
// that completes it, so a caller that wants chunk-size independence passes the
// same reference for a whole frame. Frames judged while echoRef is positive
// do not train the noise floor, so long agent speech cannot raise the floor to
// the echo level.
func (v *VAD) Process(samples []int16, echoRef float64) []SpeechTransition {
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
		if t := v.judge(RMS(v.acc), echoRef); t != SpeechNone {
			out = append(out, t)
		}
		v.acc = v.acc[:0]
	}
	return out
}

// gate returns the smallest RMS that counts as speech for this frame.
func (v *VAD) gate(echoRef float64) float64 {
	g := VADThreshold
	if v.floorSet && v.floor*NoiseMargin > g {
		g = v.floor * NoiseMargin
	}
	if echoRef > 0 && echoRef*echoGateRatio > g {
		g = echoRef * echoGateRatio
	}
	return g
}

func (v *VAD) judge(rms, echoRef float64) SpeechTransition {
	gate := v.gate(echoRef)
	// The floor learns only from frames that are quiet by the gate, outside an
	// open utterance and without an echo reference. Loud frames are not
	// tracked, so speech that starts with no silent lead-in cannot train the
	// floor up to its own level and gate itself out. A permanent rise in line
	// noise that stays under the gate is absorbed; one that is loud enough to
	// be gated is not, and such a line reads as speech (see the stuck-turn
	// bound, telnyx.MaxCallerTurn).
	if !v.speaking && echoRef == 0 && rms < gate {
		v.trackFloor(rms)
	}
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

// RMS returns the root-mean-square level of s, in int16 units. The detector
// uses it per frame, and the bridge uses it to record agent audio for the echo
// reference.
func RMS(s []int16) float64 {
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
