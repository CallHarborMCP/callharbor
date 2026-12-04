package audio

import (
	"math"
	"testing"
	"time"
)

const vadRate = 8000

// tone returns d of a sine at amp (int16 peak) at vadRate.
func tone(d time.Duration, amp float64) []int16 {
	n := int(int64(d) * vadRate / int64(time.Second))
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amp * math.Sin(2*math.Pi*440*float64(i)/vadRate))
	}
	return out
}

// noiseFloor returns d of a deterministic low-level pattern below threshold.
func noiseFloor(d time.Duration) []int16 {
	n := int(int64(d) * vadRate / int64(time.Second))
	out := make([]int16, n)
	for i := range out {
		out[i] = int16((i*37)%41 - 20)
	}
	return out
}

func feed(t *testing.T, v *VAD, s []int16, chunk int) []SpeechTransition {
	t.Helper()
	var all []SpeechTransition
	for len(s) > 0 {
		n := chunk
		if n > len(s) {
			n = len(s)
		}
		all = append(all, v.Process(s[:n], 0)...)
		s = s[n:]
	}
	return all
}

func TestVADSilenceAndNoiseFloorNeverStart(t *testing.T) {
	v, err := NewVAD(vadRate)
	if err != nil {
		t.Fatal(err)
	}
	got := feed(t, v, noiseFloor(2*time.Second), 160)
	if len(got) != 0 || v.Speaking() {
		t.Fatalf("noise floor produced transitions %v", got)
	}
}

func TestVADToneStartsOnceAndEndsAfterHangover(t *testing.T) {
	v, err := NewVAD(vadRate)
	if err != nil {
		t.Fatal(err)
	}
	var got []SpeechTransition
	got = append(got, feed(t, v, noiseFloor(200*time.Millisecond), 160)...)
	got = append(got, feed(t, v, tone(500*time.Millisecond, 4000), 160)...)
	got = append(got, feed(t, v, noiseFloor(time.Second), 160)...)
	if len(got) != 2 || got[0] != SpeechStart || got[1] != SpeechEnd {
		t.Fatalf("transitions %v, want [start end]", got)
	}
	if v.Speaking() {
		t.Fatal("still speaking after hangover")
	}
}

func TestVADOnsetRequiresSustainedSpeech(t *testing.T) {
	v, err := NewVAD(vadRate)
	if err != nil {
		t.Fatal(err)
	}
	// A 40 ms click is shorter than the 60 ms onset window.
	got := feed(t, v, tone(40*time.Millisecond, 4000), 160)
	got = append(got, feed(t, v, noiseFloor(time.Second), 160)...)
	for _, tr := range got {
		if tr == SpeechStart {
			t.Fatal("a click shorter than the onset window started speech")
		}
	}
}

func TestVADHangoverBridgesShortPauses(t *testing.T) {
	v, err := NewVAD(vadRate)
	if err != nil {
		t.Fatal(err)
	}
	var seq []SpeechTransition
	seq = append(seq, feed(t, v, tone(300*time.Millisecond, 4000), 160)...)
	// 200 ms pause is shorter than the 400 ms hangover: no End.
	seq = append(seq, feed(t, v, noiseFloor(200*time.Millisecond), 160)...)
	seq = append(seq, feed(t, v, tone(300*time.Millisecond, 4000), 160)...)
	if want := []SpeechTransition{SpeechStart}; len(seq) != 1 || seq[0] != want[0] {
		t.Fatalf("transitions %v, want exactly one start across the pause", seq)
	}
	if !v.Speaking() {
		t.Fatal("pause shorter than hangover ended speech")
	}
}

func TestVADChunkSizeIndependent(t *testing.T) {
	var ref []SpeechTransition
	signal := append(append(noiseFloor(100*time.Millisecond), tone(400*time.Millisecond, 3000)...), noiseFloor(900*time.Millisecond)...)
	for _, chunk := range []int{1, 7, 20, 160, 161, 320, 1000} {
		v, err := NewVAD(vadRate)
		if err != nil {
			t.Fatal(err)
		}
		got := feed(t, v, signal, chunk)
		if ref == nil {
			ref = got
			if len(ref) != 2 || ref[0] != SpeechStart || ref[1] != SpeechEnd {
				t.Fatalf("reference transitions %v, want [start end]", ref)
			}
			continue
		}
		if len(got) != len(ref) {
			t.Fatalf("chunk %d: transitions %v, want %v", chunk, got, ref)
		}
		for i := range got {
			if got[i] != ref[i] {
				t.Fatalf("chunk %d: transitions %v, want %v", chunk, got, ref)
			}
		}
	}
}

// toneRMS returns d of a sine whose RMS is rms, at vadRate.
func toneRMS(d time.Duration, rms float64) []int16 {
	return tone(d, rms*math.Sqrt2)
}

// TestVADNoiseFloorLearnsAndRaisesGate checks that the floor is learned from
// quiet line noise, and that it then raises the gate so that a tone that was
// speech before the floor was learned is no longer speech. A tone at 700 RMS
// is above VADThreshold (520) but below 3x a 300 RMS floor (900).
func TestVADNoiseFloorLearnsAndRaisesGate(t *testing.T) {
	const noiseRMS, toneRMSLevel = 300.0, 700.0
	noise := toneRMS(time.Second, noiseRMS)
	loud := toneRMS(time.Second, toneRMSLevel)

	fresh, err := NewVAD(vadRate)
	if err != nil {
		t.Fatal(err)
	}
	if got := feed(t, fresh, loud, 160); len(got) == 0 || got[0] != SpeechStart {
		t.Fatalf("tone at %v RMS with no floor: %v, want start", toneRMSLevel, got)
	}

	v, err := NewVAD(vadRate)
	if err != nil {
		t.Fatal(err)
	}
	feed(t, v, noise, 160)
	if !v.floorSet {
		t.Fatal("floor not learned from quiet line noise")
	}
	if g := v.gate(0); g < noiseRMS*NoiseMargin*0.9 {
		t.Fatalf("gate %v after learning %v RMS noise, want about %v", g, noiseRMS, noiseRMS*NoiseMargin)
	}
	if got := feed(t, v, loud, 160); len(got) != 0 {
		t.Fatalf("tone under the raised gate produced %v", got)
	}
}

// TestVADResetKeepsNoiseFloor checks that Reset clears the utterance state but
// keeps the learned floor, so a loud tone after a forced turn end is still
// gated by the line's own level.
func TestVADResetKeepsNoiseFloor(t *testing.T) {
	v, err := NewVAD(vadRate)
	if err != nil {
		t.Fatal(err)
	}
	feed(t, v, toneRMS(time.Second, 300), 160)
	before := v.floor
	v.Reset()
	if !v.floorSet || v.floor != before {
		t.Fatalf("Reset changed the floor: set=%v floor=%v, want %v", v.floorSet, v.floor, before)
	}
	if got := feed(t, v, toneRMS(time.Second, 700), 160); len(got) != 0 {
		t.Fatalf("after Reset, tone under the learned gate produced %v", got)
	}
}

// TestVADEchoGateSuppressesEchoBelowSuppression checks the fixed echo bound.
// With an echo reference of 10000 RMS and EchoSuppression of 20 dB, the gate is
// 1000. A caller at 800 RMS is under the gate and not speech. A caller at 1500
// RMS is over it. With no reference, the same 800 RMS caller is speech, because
// it is above VADThreshold.
func TestVADEchoGateSuppressesEchoBelowSuppression(t *testing.T) {
	const ref = 10000.0
	wantGate := ref * math.Pow(10, -EchoSuppression/20)
	v, err := NewVAD(vadRate)
	if err != nil {
		t.Fatal(err)
	}
	if g := v.gate(ref); math.Abs(g-wantGate) > 1e-9 {
		t.Fatalf("gate(%v) = %v, want %v", ref, g, wantGate)
	}

	quiet, _ := NewVAD(vadRate)
	if got := quiet.Process(toneRMS(time.Second, 800), ref); len(got) != 0 {
		t.Fatalf("800 RMS caller under echo gate %.0f produced %v", wantGate, got)
	}
	over, _ := NewVAD(vadRate)
	if got := over.Process(toneRMS(time.Second, 1500), ref); len(got) == 0 || got[0] != SpeechStart {
		t.Fatalf("1500 RMS caller over echo gate %.0f produced %v, want start", wantGate, got)
	}
	none, _ := NewVAD(vadRate)
	if got := none.Process(toneRMS(time.Second, 800), 0); len(got) == 0 || got[0] != SpeechStart {
		t.Fatalf("800 RMS caller with no echo reference produced %v, want start", got)
	}
}

func TestVADRejectsUnsupportedRate(t *testing.T) {
	if _, err := NewVAD(44100); err == nil {
		t.Fatal("unsupported rate accepted")
	}
}
