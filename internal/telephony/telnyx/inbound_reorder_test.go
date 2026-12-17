package telnyx

import (
	"testing"

	"github.com/CallHarborMCP/callharbor/internal/audio"
)

// TestInboundReorderGapIsHeldExactlyToTheBoundThenLoss checks the gap bound on
// both sides. With frame 1 missing, frames after it are held while the buffer
// holds at most MaxInboundReorder frames. The next frame exceeds the bound, so
// the gap is released as loss and the buffered frames leave in order. A late copy
// of the lost frame, arriving after its gap was released, is dropped.
func TestInboundReorderGapIsHeldExactlyToTheBoundThenLoss(t *testing.T) {
	format := audio.Format{Encoding: audio.PCMU, SampleRate: 8000}
	frame := func(i int) Frame {
		return Frame{Track: "inbound", Timestamp: uint32(160 * i), Payload: make([]byte, 160)}
	}
	r := newInboundReorder(format)
	if got := r.push(frame(0)); len(got) != 1 {
		t.Fatalf("first frame not emitted: %d", len(got))
	}
	// Frame 1 is lost. Frames 2..MaxInboundReorder+1 fill the bound and are held.
	for i := 2; i <= MaxInboundReorder+1; i++ {
		if got := r.push(frame(i)); len(got) != 0 {
			t.Fatalf("frame %d was released within the gap bound: %d frames", i, len(got))
		}
	}
	// One more frame exceeds the bound: the gap is treated as loss and every
	// buffered frame is released in order, starting at the first held frame.
	got := r.push(frame(MaxInboundReorder + 2))
	if len(got) != MaxInboundReorder+1 {
		t.Fatalf("gap release emitted %d frames, want %d", len(got), MaxInboundReorder+1)
	}
	for k, f := range got {
		if want := uint32(160 * (k + 2)); f.Timestamp != want {
			t.Fatalf("released frame %d has ts %d, want %d (in order)", k, f.Timestamp, want)
		}
	}
	// A late copy of the lost frame 1 arrives after its gap was released. It is
	// behind the timeline, so it is dropped and does not re-flow the stream.
	if late := r.push(frame(1)); len(late) != 0 {
		t.Fatalf("late copy of a released gap was forwarded: %d frames", len(late))
	}
}

// TestInboundReorderFarBehindDuplicateIsDroppedAndResetResumes checks the far-
// behind rule directly. An isolated frame far behind the timeline is a stale
// duplicate: it is dropped and never moves the timeline, so the audio that
// follows is unchanged. A genuine RTP timestamp reset is a run of
// MaxInboundReorder contiguous far-behind frames: it resyncs, and audio resumes
// from the reset timeline.
func TestInboundReorderFarBehindDuplicateIsDroppedAndResetResumes(t *testing.T) {
	format := audio.Format{Encoding: audio.PCMU, SampleRate: 8000}
	frame := func(ts uint32) Frame {
		return Frame{Track: "inbound", Timestamp: ts, Payload: make([]byte, 160)}
	}

	// A stream of 100 contiguous frames. Frame 10 (ts 1600) is re-sent late as
	// a duplicate, far behind the timeline by then (about 20000 samples).
	r := newInboundReorder(format)
	var emitted []uint32
	push := func(ts uint32) []Frame {
		out := r.push(frame(ts))
		for _, f := range out {
			emitted = append(emitted, f.Timestamp)
		}
		return out
	}
	for i := 0; i < 100; i++ {
		push(uint32(160 * i))
	}
	if got := push(1600); len(got) != 0 {
		t.Fatalf("isolated far-behind duplicate was forwarded: %d frames", len(got))
	}
	// The stream continues from where it was: the next frame is contiguous.
	if got := push(160 * 100); len(got) != 1 || got[0].Timestamp != 160*100 {
		t.Fatalf("audio after an isolated stale duplicate did not continue in order: %+v", got)
	}
	if len(emitted) != 101 {
		t.Fatalf("emitted %d frames, want 101 (100 originals and one continuation)", len(emitted))
	}

	// A genuine reset: the RTP timestamp restarts at 0. The first frames of the
	// run are far behind and are dropped. The run of MaxInboundReorder
	// contiguous frames resyncs the timeline, and audio resumes from there.
	var resumed []Frame
	for i := 0; i < MaxInboundReorder; i++ {
		resumed = append(resumed, push(uint32(160*i))...)
	}
	if len(resumed) == 0 || resumed[len(resumed)-1].Timestamp != uint32(160*(MaxInboundReorder-1)) {
		t.Fatalf("genuine timestamp reset did not resume audio: %+v", resumed)
	}
	if got := push(uint32(160 * MaxInboundReorder)); len(got) != 1 {
		t.Fatalf("audio after the reset did not continue in order: %+v", got)
	}
}
