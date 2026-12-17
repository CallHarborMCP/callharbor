package telnyx_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/telephony/telnyx"
	"github.com/CallHarborMCP/callharbor/internal/voicebridge"
)

func TestBridgeSinkConcurrentAgentAudioMarksAndInterrupts(t *testing.T) {
	b, err := voicebridge.New(g711, g711, time.Millisecond, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var sendMu sync.Mutex
	var sent int
	s, err := telnyx.NewBridgeSink(b, func(ctx context.Context, msg []byte) error {
		sendMu.Lock()
		sent++
		sendMu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 160)
	for i := range chunk {
		chunk[i] = audio.LinearToUlaw(int16(i * 50))
	}
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(3)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				src := audio.SourceRef{ItemID: fmt.Sprintf("item-%d", i), ContentIndex: j}
				if err := s.AgentAudio(ctx, src, chunk); err != nil {
					t.Error(err)
					return
				}
			}
		}(i)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = s.Mark(fmt.Sprintf("ch-%d", j+1))
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if _, err := s.Interrupt(ctx); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	sendMu.Lock()
	defer sendMu.Unlock()
	if sent == 0 {
		t.Fatal("no frames sent")
	}
}

func TestBridgeSinkInterruptCannotOvertakeInFlightAgentAudio(t *testing.T) {
	b, err := voicebridge.New(g711, g711, time.Millisecond, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var order []string
	var calls int
	s, err := telnyx.NewBridgeSink(b, func(ctx context.Context, msg []byte) error {
		var m struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal(msg, &m); err != nil {
			return err
		}
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			close(entered)
			<-release
		}
		mu.Lock()
		order = append(order, m.Event)
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 160)
	for i := range chunk {
		chunk[i] = audio.LinearToUlaw(int16(i * 50))
	}
	ctx := context.Background()
	audioDone := make(chan error, 1)
	go func() {
		audioDone <- s.AgentAudio(ctx, audio.SourceRef{ItemID: "item-a"}, chunk)
	}()
	<-entered
	interruptDone := make(chan error, 1)
	go func() {
		_, err := s.Interrupt(ctx)
		interruptDone <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	select {
	case err := <-audioDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent audio never finished")
	}
	select {
	case err := <-interruptDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("interrupt never finished")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"media", "mark", "clear"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("wire order %v, want %v", order, want)
	}
}

func TestBridgeSinkDropsCutItemAudioAfterInterrupt(t *testing.T) {
	b, err := voicebridge.New(g711, g711, time.Millisecond, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var sent [][]byte
	s, err := telnyx.NewBridgeSink(b, func(ctx context.Context, msg []byte) error {
		sent = append(sent, msg)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 160)
	for i := range chunk {
		chunk[i] = audio.LinearToUlaw(int16(i * 50))
	}
	ctx := context.Background()
	if err := s.AgentAudio(ctx, audio.SourceRef{ItemID: "cut"}, chunk); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Interrupt(ctx); err != nil {
		t.Fatal(err)
	}
	before := len(sent)
	if err := s.AgentAudio(ctx, audio.SourceRef{ItemID: "cut", ContentIndex: 1}, chunk); err != nil {
		t.Fatal(err)
	}
	if len(sent) != before {
		t.Fatalf("cut item sent %d frames after interrupt", len(sent)-before)
	}
	if err := s.AgentAudio(ctx, audio.SourceRef{ItemID: "next"}, chunk); err != nil {
		t.Fatal(err)
	}
	if len(sent) == before {
		t.Fatal("next item was suppressed by an earlier cut")
	}
}

// TestBridgeSinkHeldReleaseRacesAgentAudioAndInterrupt runs the held-audio path
// concurrently: caller frames that fire the end edge (which releases held
// audio), anonymous agent chunks that are held or sent, and interrupts that
// discard held audio. The wire is checked for media/mark pairing and the sink
// must not deadlock or panic under -race.
func TestBridgeSinkHeldReleaseRacesAgentAudioAndInterrupt(t *testing.T) {
	b, err := voicebridge.New(g711, g711, time.Millisecond, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var sendMu sync.Mutex
	var media, marks int
	s, err := telnyx.NewBridgeSink(b, func(ctx context.Context, msg []byte) error {
		var m struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal(msg, &m); err != nil {
			return err
		}
		sendMu.Lock()
		defer sendMu.Unlock()
		switch m.Event {
		case "media":
			media++
		case "mark":
			marks++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var now int64
	var nowMu sync.Mutex
	s.SetClock(func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		now += int64(5 * time.Millisecond)
		return time.Unix(1_800_000_000, now)
	})
	s.HeldSource = func() audio.SourceRef { return audio.SourceRef{Utterance: 1} }

	chunk := make([]byte, 160)
	for i := range chunk {
		chunk[i] = audio.LinearToUlaw(int16(i * 50))
	}
	tone := make([]byte, 160)
	for i := range tone {
		tone[i] = audio.LinearToUlaw(int16(6000))
	}
	silence := bytes.Repeat([]byte{0xFF}, 160)
	frame := func(payload []byte, seq int) telnyx.Frame {
		t.Helper()
		m, _ := json.Marshal(map[string]any{
			"event": "media", "sequence_number": fmt.Sprint(seq), "stream_id": "s1",
			"media": map[string]any{"track": "inbound", "chunk": fmt.Sprint(seq), "timestamp": fmt.Sprint(seq * 160), "payload": base64.StdEncoding.EncodeToString(payload)},
		})
		f, err := telnyx.ParseFrame(m)
		if err != nil {
			t.Error(err)
		}
		return f
	}

	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { // caller: tones, then silences that fire the end edge, repeatedly
		defer wg.Done()
		seq := 0
		for round := 0; round < 40; round++ {
			for i := 0; i < 3; i++ {
				seq++
				_ = s.Media(frame(tone, seq))
			}
			for i := 0; i < 25; i++ {
				seq++
				_ = s.Media(frame(silence, seq))
			}
		}
	}()
	go func() { // provider: anonymous chunks and identified chunks
		defer wg.Done()
		for i := 0; i < 400; i++ {
			if i%3 == 0 {
				_ = s.AgentAudio(ctx, audio.SourceRef{ItemID: fmt.Sprintf("it-%d", i)}, chunk)
			} else {
				_ = s.AgentAudio(ctx, audio.SourceRef{}, chunk)
			}
		}
	}()
	go func() { // interrupts: cut and discard held audio
		defer wg.Done()
		for i := 0; i < 30; i++ {
			if _, err := s.Interrupt(ctx); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	wg.Wait()
	sendMu.Lock()
	defer sendMu.Unlock()
	if media == 0 {
		t.Fatal("no media frames sent")
	}
	if media != marks {
		t.Fatalf("media frames %d, mark frames %d: every media frame must be followed by its mark", media, marks)
	}
}
