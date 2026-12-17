package voicebridge

import (
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
)

// Benchmarks cover the per-frame conversion cost on the bridge, one 20 ms frame
// per operation. Production uses PCMU 8 kHz on the leg for both protocols
// (internal/app/app.go mediaFormat). The L16 pairs are supported formats that
// are not the production default; they show the cost of the conversion paths
// the protocols could negotiate.

var benchPairs = []struct {
	name     string
	provider audio.Format
	// modes records which protocols use the pair. It is documentation only.
	modes string
}{
	{"PCMU8k", audio.Format{Encoding: audio.PCMU, SampleRate: 8000}, "realtime_ws+live_ws (production)"},
	{"L16_24k", audio.Format{Encoding: audio.L16, SampleRate: 24000, LittleEndian: true}, "supported, not configured"},
	{"L16_16k", audio.Format{Encoding: audio.L16, SampleRate: 16000, LittleEndian: true}, "live_ws only, supported, not configured"},
}

// BenchmarkCallerAudio measures one inbound 20 ms telephony frame converted to
// provider wire bytes, including VAD.
func BenchmarkCallerAudio(b *testing.B) {
	leg := audio.Format{Encoding: audio.PCMU, SampleRate: 8000}
	frame := tone(440, 20*time.Millisecond)
	for _, p := range benchPairs {
		b.Run(p.name, func(b *testing.B) {
			br, err := New(leg, p.provider, 5*time.Millisecond, 2*time.Second)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(frame)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := br.CallerAudio(frame); err != nil {
					b.Fatal(err)
				}
				// The speech edge queue is bounded; drain it so the benchmark
				// measures the steady path, not the overflow drop.
				br.TakeSpeech()
			}
		})
	}
}

// BenchmarkAgentAudio measures one outbound 20 ms provider chunk converted to
// telephony wire bytes (ConvertAgent) and recorded in the playout ledger (Send).
func BenchmarkAgentAudio(b *testing.B) {
	leg := audio.Format{Encoding: audio.PCMU, SampleRate: 8000}
	src := audio.SourceRef{ItemID: "bench"}
	now := time.Unix(0, 0)
	for _, p := range benchPairs {
		b.Run(p.name, func(b *testing.B) {
			br, err := New(leg, p.provider, 5*time.Millisecond, 2*time.Second)
			if err != nil {
				b.Fatal(err)
			}
			// One 20 ms provider frame in the provider format.
			frame, err := audio.Encode(nil, p.provider, make([]int16, p.provider.Samples(20*time.Millisecond)))
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(frame)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				out, err := br.ConvertAgent(frame)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := br.Send(src, len(out), len(out), now); err != nil {
					b.Fatal(err)
				}
				// Clear the ledger's pending marks every 512 sends so memory stays
				// bounded. The clear runs with the timer stopped, so only the
				// conversion and Send cost is timed.
				if i%512 == 511 {
					b.StopTimer()
					br.Interrupt(now)
					b.StartTimer()
				}
			}
		})
	}
}
