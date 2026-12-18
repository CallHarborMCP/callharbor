package telnyx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/CallHarborMCP/callharbor/internal/audio"
	"github.com/CallHarborMCP/callharbor/internal/voicebridge"
)

// ErrFrameOrder reports a media frame that violates the start/stop ordering.
var ErrFrameOrder = errors.New("telnyx: media frame out of order")

// Send writes one CallHarbor→Telnyx text frame on the media stream.
type Send func(ctx context.Context, msg []byte) error

// MediaSink receives validated inbound frames for one media stream. Methods
// run on the connection read loop; a returned error closes the stream.
type MediaSink interface {
	Media(f Frame) error
	Mark(name string) error
	DTMF(digit string) error
	Error(f Frame) error
	Close() error
}

// SinkFactory creates the sink for a stream after its start frame validates.
// It runs on its own goroutine, so the frame loop keeps reading while setup
// (store reads, AI dial) is pending. ctx ends when the stream ends, the
// connection is cancelled, or the frame loop otherwise returns, so setup work
// stops with the stream. A sink returned after the loop has returned is closed
// by the endpoint.
type SinkFactory func(ctx context.Context, start Frame, send Send) (MediaSink, error)

// MediaEndpoint serves the Telnyx bidirectional media WebSocket. Every upgrade
// is authenticated with VerifyMediaHandshake against the exact streamURL that
// was given to Telnyx.
type MediaEndpoint struct {
	verifier  *Verifier
	streamURL string
	newSink   SinkFactory
	// OnPreReadyDiscard, when set, is called once with the number of inbound
	// media frames and of other frames (DTMF and non-fatal error frames) that
	// were queued while the sink was still being set up and were dropped without
	// being replayed. A frame is dropped when the queue overflows, or when the
	// stream ends or setup fails before the queue is replayed. The hook is called
	// only when at least one of the two counts is nonzero. Set it before
	// ServeHTTP runs.
	OnPreReadyDiscard func(media, other int)
}

// NewMediaEndpoint constructs the endpoint.
func NewMediaEndpoint(v *Verifier, streamURL string, newSink SinkFactory) (*MediaEndpoint, error) {
	if v == nil || streamURL == "" || newSink == nil {
		return nil, errors.New("telnyx: media endpoint requires verifier, stream URL and sink factory")
	}
	return &MediaEndpoint{verifier: v, streamURL: streamURL, newSink: newSink}, nil
}

// ServeHTTP authenticates the upgrade and runs the frame loop until Telnyx
// stops the stream, the client disconnects, the connection is cancelled, or a
// frame is invalid.
//
// Frames are read on a dedicated goroutine and handed to the loop one at a
// time over an unbuffered channel, so at most one frame waits for the loop. The
// start frame's sink is built on its own goroutine, so the loop keeps reading
// while setup (store reads and the AI dial) is pending. Frames that arrive
// before the sink is ready are held in a short bounded queue of the most recent
// frames (see MaxPreReadyFrames) and replayed in arrival order once the sink is
// installed. Older frames beyond the bound are dropped and reported through
// OnPreReadyDiscard. The first inbound media frame of the replay anchors the
// timeline. A stop, a disconnect, a setup failure or a shutdown ends the stream
// at once, even while setup is pending, and the queued frames are dropped and
// reported.
func (e *MediaEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := e.verifier.VerifyMediaHandshake(r.Header, e.streamURL); err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(MaxMediaFrame)
	loopCtx, cancel := context.WithCancel(r.Context())
	s := &mediaStream{ep: e, conn: c, ctx: loopCtx, cancel: cancel, stop: make(chan struct{})}
	s.send = func(ctx context.Context, msg []byte) error {
		return c.Write(ctx, websocket.MessageText, msg)
	}
	defer s.finish()
	frames := s.readFrames(r.Context())
	for {
		// A finished setup takes priority over the next frame. The result is
		// taken without blocking first, so a sink that is ready is installed
		// before any later frame is handled, and the pre-ready window ends as
		// soon as the factory returns. setupRes is buffered, so the setup
		// goroutine never waits on this receive.
		if s.setupPending() {
			select {
			case res := <-s.setupRes:
				if s.setupFinished(res) {
					return
				}
				continue
			default:
			}
		}
		select {
		case rr, ok := <-frames:
			if !ok {
				return
			}
			if rr.status != 0 {
				s.fail(rr.status, rr.reason)
				return
			}
			if s.frame(rr.f) {
				return
			}
		case res := <-s.setupRes:
			if s.setupFinished(res) {
				return
			}
		case <-loopCtx.Done():
			return
		}
	}
}

// readResult is one item from the reader goroutine: a frame, or the close
// status for a frame that makes the stream invalid. A read error ends the
// reader without a result.
type readResult struct {
	f      Frame
	status websocket.StatusCode
	reason string
}

// readFrames starts the reader goroutine. It closes the returned channel when
// a read fails or after it sends a close result. The read uses readCtx, not the
// loop context: cancelling a read context can close the connection before a
// close frame is sent. finish closes s.stop and the connection, which unblocks
// a pending read or send.
func (s *mediaStream) readFrames(readCtx context.Context) <-chan readResult {
	out := make(chan readResult)
	s.readerDone = make(chan struct{})
	go func() {
		defer close(s.readerDone)
		defer close(out)
		for {
			typ, b, err := s.conn.Read(readCtx)
			if err != nil {
				return
			}
			var rr readResult
			switch {
			case typ != websocket.MessageText:
				rr = readResult{status: websocket.StatusUnsupportedData, reason: "binary frames are not part of the Telnyx media contract"}
			default:
				f, perr := ParseFrame(b)
				if perr != nil {
					rr = readResult{status: websocket.StatusPolicyViolation, reason: "invalid media frame"}
				} else {
					rr = readResult{f: f}
				}
			}
			select {
			case out <- rr:
			case <-s.stop:
				return
			}
			if rr.status != 0 {
				return
			}
		}
	}()
	return out
}

var errStop = errors.New("telnyx: stream stopped")

// MaxInboundReorder bounds how many frames are held while a gap waits for a
// late frame. The bound is a frame count, not a wall-clock timeout. Telnyx
// streams the inbound track continuously at about one 20 ms frame per 20 ms
// during a live call, so the frame count gives about 60 ms of latency under
// that cadence. The bound is not a timer: if inbound media stops, a buffered gap
// is not released until a later frame arrives or the stream stops, and stop
// releases everything buffered in order. A gap longer than the bound is treated
// as loss.
const MaxInboundReorder = 3

// MaxPreReadyFrames bounds how many frames are held while the AI session is
// still being set up. At Telnyx's 20 ms cadence, 10 frames is about 200 ms of
// caller audio, so the replay keeps the caller's most recent words (for example
// "Hello?") and the recording and AI timelines stay about 200 ms apart. Older
// frames beyond the bound are dropped and counted through OnPreReadyDiscard. The
// trade-off is deliberate: a longer queue would replay stale speech into the
// AI, and a shorter one would lose the start of an utterance. The bound is well
// below the voicecall caller queue (64 frames), so the replay burst cannot by
// itself trigger ErrStreamBackpressure.
const MaxPreReadyFrames = 10

// MaxPreReadyBytes bounds the summed payload bytes held in the pre-ready queue.
// It is 10 frames of the largest supported format at 20 ms: L16 at 16 kHz is
// 640 bytes per frame, so 10 frames is 6400 bytes. The byte bound matters only
// when frames are larger than the cadence suggests. Frames are dropped from the
// oldest end until both bounds hold.
const MaxPreReadyBytes = 10 * 640

// inboundResyncSamples is how far behind the expected timeline a frame may be
// and still count as a late or duplicate frame. Further behind is a candidate
// timeline discontinuity (for example an RTP timestamp reset). It resyncs only
// once MaxInboundReorder such frames arrive back to back, so one stale duplicate
// is dropped and never moves the timeline.
const inboundResyncSamples = 8000

// inboundReorder restores RTP order for one inbound track. Telnyx does not
// guarantee event order and may repeat or skip sequence numbers, so ordering
// uses the RTP timestamp alone: sequence gaps are not loss. A frame already
// emitted, or already buffered, is a duplicate and is dropped. A frame that
// arrives after a gap waits for at most MaxInboundReorder frames.
type inboundReorder struct {
	bps  int
	next uint32 // expected timestamp of the next in-order frame
	buf  []Frame
	// started is false until the first inbound frame anchors the timeline.
	started bool
	// farRun counts consecutive frames that are far behind the timeline and
	// contiguous with each other. Any other frame resets it.
	farRun  int
	farNext uint32 // timestamp the next far-behind frame must have to extend farRun
}

// newInboundReorder returns the reorder state for one stream of format.
func newInboundReorder(format audio.Format) *inboundReorder {
	return &inboundReorder{bps: format.BytesPerSample()}
}

// frameSamples is the RTP timestamp advance of a frame of n payload bytes, in
// samples. n is bounded by MaxMediaFrame (2 MiB) because the media message is
// read under that limit, so the sample count fits comfortably in uint32.
func (r *inboundReorder) frameSamples(n int) uint32 {
	return uint32(n / r.bps) // #nosec G115 -- n <= MaxMediaFrame, far below 2^32 samples
}

// push returns the frames to dispatch now, in order. f must be an inbound media
// frame, and its payload is whole samples of the stream format.
func (r *inboundReorder) push(f Frame) []Frame {
	if !r.started {
		r.started = true
		r.next = f.Timestamp
	}
	ahead := int32(f.Timestamp - r.next) // #nosec G115 -- RFC 3550 serial-number wraparound is intended
	var out []Frame
	if ahead < -inboundResyncSamples {
		// Far behind the timeline. An isolated frame like this is a stale
		// duplicate, so it is dropped. Only MaxInboundReorder consecutive
		// far-behind frames that are contiguous with each other count as a
		// timeline reset. Then the buffer is emitted in order and the timeline
		// resyncs to the last frame of the run.
		//
		// Trade-off, decided: a contiguous replay of N stale frames, each more
		// than inboundResyncSamples behind, is indistinguishable from a genuine
		// RTP timestamp reset, so it resyncs once N reaches MaxInboundReorder.
		// The first MaxInboundReorder-1 frames of the run are dropped. The
		// MaxInboundReorder-th sets the new timeline and is forwarded, and so
		// is each later frame of the replay, so N-MaxInboundReorder+1 stale
		// frames are forwarded. Real audio after the replay is ahead of the
		// resynced timeline, so it is held for at most MaxInboundReorder frames
		// before the gap is released as loss. Never resyncing would mute the
		// caller for the rest of the call, which is the worse outcome. A new
		// connection starts with fresh reorder state.
		if r.farRun > 0 && f.Timestamp == r.farNext {
			r.farRun++
		} else {
			r.farRun = 1
		}
		r.farNext = f.Timestamp + r.frameSamples(len(f.Payload))
		if r.farRun < MaxInboundReorder {
			return nil
		}
		out = append(out, r.buf...)
		r.buf = nil
		r.next = f.Timestamp
		r.farRun = 0
		ahead = 0
	} else {
		r.farRun = 0
	}
	if ahead < 0 {
		// Late or duplicate of an emitted frame.
		return nil
	}
	if ahead > 0 {
		// Keep the buffer sorted by serial timestamp. A buffered frame with the
		// same timestamp is a duplicate.
		i := 0
		for i < len(r.buf) && serialBefore(r.buf[i].Timestamp, f.Timestamp) {
			i++
		}
		if i < len(r.buf) && r.buf[i].Timestamp == f.Timestamp {
			return nil
		}
		r.buf = append(r.buf, Frame{})
		copy(r.buf[i+1:], r.buf[i:])
		r.buf[i] = f
	} else {
		r.buf = append([]Frame{f}, r.buf...)
	}
	for len(r.buf) > 0 {
		head := r.buf[0]
		if d := int32(head.Timestamp - r.next); d < 0 { // #nosec G115 -- RFC 3550 serial-number wraparound is intended
			// Buffered behind the timeline (a gap was released past it): late.
			r.buf = r.buf[1:]
			continue
		} else if d > 0 && len(r.buf) <= MaxInboundReorder {
			// Still waiting for the gap to fill, within the bound.
			break
		}
		// Contiguous, or the gap is treated as loss once the bound is exceeded.
		r.buf = r.buf[1:]
		out = append(out, head)
		r.next = head.Timestamp + r.frameSamples(len(head.Payload))
	}
	return out
}

// flushInbound releases every buffered frame in order, for stream stop.
func (r *inboundReorder) flushInbound() []Frame {
	out := r.buf
	r.buf = nil
	return out
}

// mediaStream is the state of one media connection, owned by the ServeHTTP
// loop. The reader goroutine only sends on its channel, and the setup goroutine
// only sends one result on setupRes.
type mediaStream struct {
	ep   *MediaEndpoint
	conn *websocket.Conn
	send Send
	// ctx ends setup. cancel ends it early, when the stream is closing.
	ctx    context.Context
	cancel context.CancelFunc
	// stop is closed by finish, so a reader blocked on a send returns.
	stop chan struct{}
	// readerDone is closed when the reader goroutine has returned.
	readerDone chan struct{}
	// setupRes carries the sink factory's result. It is nil until a valid start
	// frame arrives. setupExited is closed when the setup goroutine returns.
	setupRes    chan setupResult
	setupExited chan struct{}
	// sink is set once setup succeeds, and ready is true from then on.
	sink  MediaSink
	ready bool
	// reorder restores RTP order once the sink is ready.
	reorder *inboundReorder
	// queue holds the frames that arrived before the sink was ready, in arrival
	// order, bounded by MaxPreReadyFrames and MaxPreReadyBytes. queuedBytes is
	// the summed payload size of queue.
	queue       []Frame
	queuedBytes int
	// droppedMedia and droppedOther count queued frames that were dropped and
	// never replayed: on overflow, or when a stop or failure ended the stream
	// while setup was pending.
	droppedMedia, droppedOther int
	reported                   bool
}

type setupResult struct {
	sink MediaSink
	err  error
}

// frame handles one frame from the reader. It reports whether the stream ended.
func (s *mediaStream) frame(f Frame) bool {
	switch {
	case s.ready:
		return s.postReady(f)
	case s.setupRes == nil:
		return s.beforeStart(f)
	default:
		return s.preReady(f)
	}
}

// beforeStart handles frames before the start frame. Connected is ignored, and
// anything else is a frame-order violation.
func (s *mediaStream) beforeStart(f Frame) bool {
	switch f.Event {
	case FrameConnected:
		return false
	case FrameStart:
		s.startSetup(f)
		return false
	}
	return s.endErr(fmt.Errorf("%w: %s before start", ErrFrameOrder, f.Event))
}

// startSetup builds the sink on its own goroutine, with the stream's context,
// so the loop keeps reading. The result channel is buffered, so the goroutine
// never blocks on it.
func (s *mediaStream) startSetup(start Frame) {
	s.reorder = newInboundReorder(start.Format)
	res := make(chan setupResult, 1)
	exited := make(chan struct{})
	s.setupRes, s.setupExited = res, exited
	send := s.send
	go func() {
		defer close(exited)
		sink, err := s.ep.newSink(s.ctx, start, send)
		res <- setupResult{sink: sink, err: err}
	}()
}

// setupPending reports whether a start frame has begun setup and the sink is not
// installed yet. Setup is then the only thing whose result can arrive, so the
// loop checks setupRes first.
func (s *mediaStream) setupPending() bool {
	return s.setupRes != nil && !s.ready
}

// setupFinished takes the sink factory's result. A failure ends the stream at
// once, even when no more frames arrive, and the queued frames are dropped and
// reported. A success installs the sink, reports any overflow drops, and
// replays the queue in arrival order through the same paths as live frames.
func (s *mediaStream) setupFinished(res setupResult) bool {
	if res.err == nil && res.sink == nil {
		res.err = errors.New("telnyx: sink factory returned no sink")
	}
	if res.err != nil {
		s.dropQueue()
		s.reportDiscarded()
		return s.endErr(res.err)
	}
	s.sink, s.ready = res.sink, true
	ended := s.replay()
	s.reportDiscarded()
	return ended
}

// replay dispatches the pre-ready queue, in arrival order, to the ready sink.
// It reports whether the stream ended, for example on a dispatch error. Frames
// still queued after such an error are dropped and counted.
func (s *mediaStream) replay() bool {
	queued := s.queue
	s.queue, s.queuedBytes = nil, 0
	for i, f := range queued {
		if s.postReady(f) {
			for _, g := range queued[i+1:] {
				s.countDrop(g)
			}
			return true
		}
	}
	return false
}

// preReady handles frames while the sink is being set up. Media, DTMF and
// non-fatal error frames are queued in arrival order (see MaxPreReadyFrames).
// A fatal error frame ends the stream as BridgeSink.Error would. Stop ends the
// stream normally. A second start, or a mark (none exists before outbound
// audio), is a frame-order violation.
func (s *mediaStream) preReady(f Frame) bool {
	switch f.Event {
	case FrameConnected:
		return false
	case FrameMedia, FrameDTMF:
		s.enqueue(f)
		return false
	case FrameError:
		if FatalStreamError(f.ErrCode) {
			return s.endErr(fmt.Errorf("%w: telnyx error %d", ErrStreamFatal, f.ErrCode))
		}
		s.enqueue(f)
		return false
	case FrameStop:
		return s.endErr(errStop)
	case FrameStart:
		return s.endErr(fmt.Errorf("%w: duplicate start", ErrFrameOrder))
	}
	return s.endErr(fmt.Errorf("%w: %s during setup", ErrFrameOrder, f.Event))
}

// enqueue appends f to the pre-ready queue and drops the oldest frames until
// both bounds hold. A single frame larger than MaxPreReadyBytes is dropped at
// once, so the queue never exceeds either bound.
func (s *mediaStream) enqueue(f Frame) {
	s.queue = append(s.queue, f)
	s.queuedBytes += len(f.Payload)
	for len(s.queue) > MaxPreReadyFrames || s.queuedBytes > MaxPreReadyBytes {
		old := s.queue[0]
		s.queue = append(s.queue[:0], s.queue[1:]...)
		s.queuedBytes -= len(old.Payload)
		s.countDrop(old)
	}
}

// dropQueue drops everything still queued and counts it. It runs when setup
// fails, or when the stream ends before setup succeeds.
func (s *mediaStream) dropQueue() {
	for _, f := range s.queue {
		s.countDrop(f)
	}
	s.queue, s.queuedBytes = nil, 0
}

// countDrop records one dropped queued frame by kind.
func (s *mediaStream) countDrop(f Frame) {
	if f.Event == FrameMedia {
		s.droppedMedia++
		return
	}
	s.droppedOther++
}

// postReady dispatches a frame to the sink, in the order the reorder state
// releases inbound media.
func (s *mediaStream) postReady(f Frame) bool {
	if f.Event == FrameMedia && f.Track == "inbound" {
		var err error
		for _, g := range s.reorder.push(f) {
			if err = dispatch(s.sink, g); err != nil {
				break
			}
		}
		if err != nil {
			return s.endErr(err)
		}
		return false
	}
	if f.Event == FrameStop {
		// Stop releases buffered frames in order before the stream ends.
		// Their dispatch errors are not reported: the stream is ending.
		for _, g := range s.reorder.flushInbound() {
			if err := dispatch(s.sink, g); err != nil {
				break
			}
		}
	}
	if err := dispatch(s.sink, f); err != nil {
		return s.endErr(err)
	}
	return false
}

// endErr ends the stream for err: a stop closes normally, and any other error
// closes with a policy violation carrying the error.
func (s *mediaStream) endErr(err error) bool {
	if errors.Is(err, errStop) {
		return s.fail(websocket.StatusNormalClosure, "stream stopped")
	}
	return s.fail(websocket.StatusPolicyViolation, err.Error())
}

// fail ends the stream with a close status. The sink is released before the
// close handshake, which waits for the peer's reply: a stream that is ending
// must end its leg at once, not after that wait. It always reports true.
func (s *mediaStream) fail(status websocket.StatusCode, reason string) bool {
	s.cancel()
	s.releaseSink()
	s.dropQueue()
	s.reportDiscarded()
	_ = s.conn.Close(status, reason)
	return true
}

// reportDiscarded reports, once, the queued frames that were dropped and never
// replayed. It reports nothing when no frame was dropped.
func (s *mediaStream) reportDiscarded() {
	if s.reported || s.droppedMedia+s.droppedOther == 0 {
		return
	}
	s.reported = true
	if s.ep.OnPreReadyDiscard != nil {
		s.ep.OnPreReadyDiscard(s.droppedMedia, s.droppedOther)
	}
}

// finish ends the stream on every loop exit. It cancels setup and waits for the
// setup goroutine. A sink that setup produced but the loop never installed is
// closed here, exactly once. Then it closes the socket and waits for the reader.
func (s *mediaStream) finish() {
	s.cancel()
	close(s.stop)
	if s.setupExited != nil {
		<-s.setupExited
		select {
		case res := <-s.setupRes:
			if res.sink != nil {
				_ = res.sink.Close()
			}
		default:
		}
	}
	s.releaseSink()
	s.dropQueue()
	s.reportDiscarded()
	_ = s.conn.CloseNow()
	if s.readerDone != nil {
		<-s.readerDone
	}
}

// releaseSink closes the sink once and clears it, so no path can close it twice.
func (s *mediaStream) releaseSink() {
	if s.sink != nil {
		_ = s.sink.Close()
		s.sink = nil
	}
}

func dispatch(sink MediaSink, f Frame) error {
	switch f.Event {
	case FrameConnected:
		return nil
	case FrameStart:
		return fmt.Errorf("%w: duplicate start", ErrFrameOrder)
	case FrameStop:
		return errStop
	case FrameMedia:
		return sink.Media(f)
	case FrameMark:
		return sink.Mark(f.MarkName)
	case FrameDTMF:
		return sink.DTMF(f.Digit)
	case FrameError:
		return sink.Error(f)
	}
	return fmt.Errorf("%w: unhandled event %q", ErrInvalidFrame, f.Event)
}

// BridgeSink connects one Telnyx media stream to a voicebridge.Bridge. Caller
// audio is converted and handed to ToProvider. Agent audio enters through
// AgentAudio, which sends the converted media and its playout mark back to
// Telnyx. Mark echoes update the playout ledger.
type BridgeSink struct {
	wmu     sync.Mutex
	mu      sync.Mutex
	bridge  *voicebridge.Bridge
	send    Send
	last    audio.SourceRef
	hasLast bool
	cut     map[string]bool
	// anonClosed gates agent audio that carries no item ID. It is closed by
	// a cut, and reopened by the caller's speech end edge (in Media) or by the
	// turn-length bound. Caller audio alone never reopens it, and no
	// unidentified chunk can bypass a closed gate.
	anonClosed bool
	// anonDrain is set by a cut. It is cleared when a quiet gap of
	// StaleReplyGap has passed since the last unidentified chunk (checked on
	// every such chunk, closed gate included), or StaleDrainMax after the
	// reopen. While it is set, anonymous audio that keeps arriving with gaps
	// shorter than StaleReplyGap is treated as the cut reply's tail and dropped.
	// anonLast is the arrival time of the last anonymous chunk, sent or dropped;
	// a cut sets it to the cut time. anonEnd is when the gate last went from
	// closed to open; reopening an open gate does not move it.
	anonDrain bool
	anonLast  time.Time
	anonEnd   time.Time
	// held is anonymous agent audio that arrived after a quiet gap while the
	// gate was still closed. It is released in order when the gate reopens, and
	// discarded on a cut, on caller speech resuming, or on overflow. heldBytes
	// is the sum of held provider payload lengths.
	held      [][]byte
	heldBytes int
	// heldDue is set when the gate reopens with held audio. Until the held audio
	// has been released, every later anonymous chunk queues behind it rather than
	// taking the gate directly, so the held reply stays in order even across the
	// window between the reopen and the release.
	heldDue bool
	// HeldSource, when set, gives the playout source for held anonymous audio
	// at release time. Anonymous audio is numbered by caller utterance, and a
	// held reply belongs to the utterance that the caller's end edge opens, not
	// to the cut turn it arrived under. Nil means the zero source.
	HeldSource func() audio.SourceRef
	// tail is converted agent audio shorter than MinOutboundChunk, in leg bytes
	// of tailSrc. It has not been sent, so it is in no ledger, mark or tap. It
	// is coalesced with the next chunk of the same source, flushed padded with
	// silence when the source changes or the leg goes idle, and discarded by a
	// cut or Close.
	tail    []byte
	tailSrc audio.SourceRef
	// turn counts caller turns; inTurn is true from a Start edge to its End.
	// InterruptTurn cuts only while the caller is still in the turn it names.
	// turnStart is when the open turn began; a turn that stays open past
	// MaxCallerTurn is force-ended so a stuck detector cannot hold the gate.
	turn       uint64
	inTurn     bool
	turnStart  time.Time
	now        func() time.Time
	ToProvider func(provider []byte) error
	OnDTMF     func(digit string)
	OnError    func(f Frame)
	// OnCallerSpeech receives caller speech edges from the local detector.
	// It runs on the inbound read loop and must not block.
	OnCallerSpeech func(ev SpeechEvent)
	// Tap, when set, receives the call's audio as it crosses the bridge. It is
	// optional and must not block: the recorder queues and never waits on disk.
	Tap AudioTap
}

// AudioTap receives caller audio as it arrives and agent audio as it is handed
// to the leg. Payloads are in the leg's negotiated format. The sink calls the
// tap under its lock, so calls come in media order.
type AudioTap interface {
	// CallerPayload is one inbound frame with its RTP timestamp and arrival time.
	CallerPayload(ts uint32, payload []byte, at time.Time)
	// AgentPayload is one agent chunk and the time it starts playing on the leg.
	AgentPayload(playStart time.Time, payload []byte, at time.Time)
	// Cut is an interruption at the given time.
	Cut(at time.Time)
}

// MaxPendingMarks caps playout marks awaiting an echo. Telnyx echoes every
// mark, so a stalled leg grows this count; past the cap the stream refuses
// more agent audio with ErrPlayoutBackpressure rather than growing memory.
// Expired marks do not count toward the cap.
const MaxPendingMarks = 4096

// ErrPlayoutBackpressure is returned by AgentAudio when MaxPendingMarks
// unexpired marks are awaiting echoes. It is an outbound playout limit, not an
// inbound message failure, so it is distinct from ErrStreamBackpressure.
var ErrPlayoutBackpressure = errors.New("telnyx: playout marks awaiting echo exceed cap")

// MaxCallerTurn bounds one caller turn. A turn the local detector never ends
// (stuck noise, a media pause) is force-ended after this long, reopening the
// anonymous gate. It is a live-unverified constant: a genuine turn longer than
// this is also force-ended, so a long monologue reopens the gate early.
const MaxCallerTurn = 15 * time.Second

// StaleReplyGap is the quiet gap that ends the stale-audio drain. Live audio
// carries no item ID, so the tail of a cut reply that keeps streaming can
// arrive after the caller's end edge. After a cut, unidentified audio is
// dropped while its gaps stay shorter than this, whether the gate is still
// closed or has reopened. A quiet gap of at least this length ends the drain,
// so a cut reply that pauses this long and resumes plays, before or after the
// end edge. Without an item ID it cannot be told from a new reply. The value is
// below audio.VADHangover. It is about three times a 100 ms delta cadence, but
// that cadence is an assumption: GPT-Live delta timing is undocumented. It is a
// live-unverified constant.
const StaleReplyGap = 300 * time.Millisecond

// MaxHeldAgentBytes caps anonymous provider audio held while the gate is closed,
// measured in provider payload bytes: 256 KiB is about 5.5 s of 24 kHz 16-bit
// mono audio. Overflow discards the held audio and re-arms the stale drain, which is
// the behaviour without holding.
const MaxHeldAgentBytes = 256 << 10

// heldFlushTimeout bounds one release of held audio. A write that outlasts it
// fails the stream, as any other write does.
const heldFlushTimeout = 5 * time.Second

// StaleDrainMax bounds the stale-audio drain. It is measured from the first
// reopen after a cut, so unidentified audio is never held past it, however
// continuous the stream and however many short caller turns follow. Later
// reopens within the drain do not extend it. A new cut starts a new window. It
// is a live-unverified constant.
const StaleDrainMax = 2 * time.Second

// SpeechEvent is one caller speech edge with its wall-clock time.
type SpeechEvent struct {
	Started bool
	At      time.Time
	// Turn numbers the caller turn this edge belongs to. Every Start edge
	// begins a new turn; the matching End edge carries the same number.
	Turn uint64
	// Audible is set on a Start edge when agent audio was still playing at the
	// moment the edge was observed. It is decided with the edge, under the sink
	// lock, so the engine never has to judge a stale edge against later state.
	Audible bool
}

// Cut describes what an interruption cut. ItemID is empty when the cut audio
// carried no provider item ID. Played is the estimated audible duration of the
// cut item and Sent is the duration handed to Telnyx; Audible reports whether
// any agent audio was still playing when the cut happened.
type Cut struct {
	ItemID       string
	ContentIndex int
	// Source is the full source of the last chunk sent before the cut,
	// including a local utterance number. It is zero when nothing was sent.
	Source  audio.SourceRef
	Played  time.Duration
	Sent    time.Duration
	Audible bool
}

// NewBridgeSink binds a bridge to a Telnyx stream.
func NewBridgeSink(b *voicebridge.Bridge, send Send) (*BridgeSink, error) {
	if b == nil || send == nil {
		return nil, errors.New("telnyx: bridge sink requires a bridge and sender")
	}
	return &BridgeSink{bridge: b, send: send, cut: make(map[string]bool), now: time.Now}, nil
}

// SetClock replaces the wall clock. Tests use it to make timing deterministic.
// It must be called before the stream starts.
func (s *BridgeSink) SetClock(now func() time.Time) { s.now = now }

// Media converts one caller payload, forwards it to the provider, and reports
// any caller speech edges the local detector produced.
func (s *BridgeSink) Media(f Frame) error {
	if f.Track != "inbound" {
		return nil
	}
	s.mu.Lock()
	p, err := s.bridge.CallerAudio(f.Payload)
	edges := s.bridge.TakeSpeech()
	now := s.now()
	level := err == nil && s.bridge.CallerSpeechLevel()
	if err == nil && s.Tap != nil {
		s.Tap.CallerPayload(f.Timestamp, f.Payload, now)
	}
	// Each edge is stamped with its turn and, for a Start, with whether agent
	// audio is audible at this instant. Both are decided under s.mu, so a later
	// InterruptTurn sees exactly the state this edge saw.
	stamped := make([]SpeechEvent, 0, len(edges))
	// Caller speech while the gate is still closed means the caller has not
	// stopped, so a held reply is not the answer to a finished turn: discard it.
	// This runs before the forced end, so a speech-level frame that also forces
	// the turn end discards held audio rather than releasing it.
	if level && s.anonClosed && len(s.held) > 0 {
		s.dropHeldLocked(now)
	}
	if ev, ok := s.expireTurnLocked(now); ok {
		stamped = append(stamped, ev)
	}

	for _, e := range edges {
		switch e {
		case audio.SpeechStart:
			s.turn++
			s.inTurn = true
			s.turnStart = now
			stamped = append(stamped, SpeechEvent{Started: true, At: now, Turn: s.turn, Audible: s.bridge.Playing(now)})
		case audio.SpeechEnd:
			s.inTurn = false
			// An end edge reopens the anonymous turn here, synchronously, before
			// the caller frame that ended the turn returns. A reply that the
			// provider sends after the caller stops is then never gated by a
			// closed turn that the speech pump has not reached yet.
			s.reopenAnonLocked(now)
			stamped = append(stamped, SpeechEvent{Started: false, At: now, Turn: s.turn})
		}
	}
	// A reopen with held audio makes the release due. It is set under mu, in the
	// same section as the reopen, so no chunk can take the open gate ahead of the
	// held ones.
	if len(s.held) > 0 && !s.anonClosed {
		s.heldDue = true
	}
	due := s.heldDue
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if s.OnCallerSpeech != nil {
		for _, ev := range stamped {
			s.OnCallerSpeech(ev)
		}
	}
	// Held audio is released after OnCallerSpeech, so the utterance it is booked
	// to has already advanced. Every heldDue set above is released here, so no
	// pending release waits for a later edge.
	if due {
		if err := s.releaseHeld(); err != nil {
			return err
		}
	}
	if err := s.flushIdleTail(); err != nil {
		return err
	}
	if s.ToProvider != nil {
		return s.ToProvider(p)
	}
	return nil
}

// expireTurnLocked force-ends a caller turn that has stayed open past
// MaxCallerTurn. A turn the detector never ends (stuck line noise, or a media
// pause that leaves the hangover unreached) would otherwise hold the anonymous
// gate closed until max_duration, and the silence watchdog would never fire.
// The caller holds mu. It returns the synthetic End edge it produced, if any.
func (s *BridgeSink) expireTurnLocked(now time.Time) (SpeechEvent, bool) {
	if !s.inTurn || now.Sub(s.turnStart) < MaxCallerTurn {
		return SpeechEvent{}, false
	}
	s.inTurn = false
	s.reopenAnonLocked(now)
	// The detector is reset with the turn. Otherwise it stays in its speaking
	// state, which blocks new Start edges, and the silence accounting counts
	// from this forced end while the caller is still making noise.
	s.bridge.ResetCallerSpeech()
	return SpeechEvent{Started: false, At: now, Turn: s.turn}, true
}

// reopenAnonLocked reopens the anonymous gate. Only the closed→open transition
// starts the stale-drain window: a reopen of an already open gate leaves
// anonEnd alone, so short caller turns cannot extend the bound. The caller
// holds mu.
func (s *BridgeSink) reopenAnonLocked(now time.Time) {
	if s.anonClosed {
		s.anonEnd = now
	}
	s.anonClosed = false
}

// anonClass is the disposition of one anonymous chunk.
type anonClass int

const (
	anonSend anonClass = iota // play now
	anonDrop                  // the cut reply's tail: suppress
	anonHold                  // a new reply that began before the end edge: keep until the gate reopens
)

// anonClassLocked classifies an anonymous chunk arriving at now. A quiet gap of
// StaleReplyGap since the previous unidentified chunk ends a pending drain first,
// even while the gate is closed. A closed gate then holds a chunk when the drain
// has ended, and drops it while the drain is still set. An open gate drops a
// chunk until StaleDrainMax after the reopen. The caller holds mu.
func (s *BridgeSink) anonClassLocked(now time.Time) anonClass {
	if s.anonDrain && now.Sub(s.anonLast) >= StaleReplyGap {
		s.anonDrain = false
	}
	if s.anonClosed {
		if s.anonDrain {
			return anonDrop
		}
		return anonHold
	}
	if !s.anonDrain {
		return anonSend
	}
	if now.Sub(s.anonEnd) < StaleDrainMax {
		return anonDrop
	}
	s.anonDrain = false
	return anonSend
}

// holdLocked keeps one anonymous chunk until the gate reopens. A chunk that
// would overflow MaxHeldAgentBytes discards the whole held reply and re-arms the
// stale drain, which is the behaviour without holding. The caller holds mu.
func (s *BridgeSink) holdLocked(now time.Time, provider []byte) {
	if s.heldBytes+len(provider) > MaxHeldAgentBytes {
		s.dropHeldLocked(now)
		return
	}
	s.held = append(s.held, append([]byte(nil), provider...))
	s.heldBytes += len(provider)
}

// dropHeldLocked discards held audio and re-arms the stale drain, so the rest of
// the reply is treated as the cut tail again. The caller holds mu.
func (s *BridgeSink) dropHeldLocked(now time.Time) {
	s.held = nil
	s.heldBytes = 0
	s.anonDrain = true
	s.anonLast = now
}

// Mark records a playout echo from Telnyx. An echo of the last mark is the
// moment the leg queue drains, so a pending tail is then checked for an idle
// flush even if inbound media has paused. mu is released first, because
// flushIdleTail takes wmu, then mu.
func (s *BridgeSink) Mark(name string) error {
	s.mu.Lock()
	now := s.now()
	_ = s.bridge.Expire(now)
	_, err := s.bridge.Echo(name, now)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.flushIdleTail()
}

// DTMF forwards a keypress to the call layer.
func (s *BridgeSink) DTMF(digit string) error {
	if s.OnDTMF != nil {
		s.OnDTMF(digit)
	}
	return nil
}

// Error reports a Telnyx stream error frame. OnError, when set, sees every error
// frame. The frame is fatal when its code is fatal (see FatalStreamError), and
// then Error returns ErrStreamFatal, so the stream closes. The rest are logged
// and the stream continues.
func (s *BridgeSink) Error(f Frame) error {
	if s.OnError != nil {
		s.OnError(f)
	}
	if FatalStreamError(f.ErrCode) {
		return fmt.Errorf("%w: telnyx error %d", ErrStreamFatal, f.ErrCode)
	}
	return nil
}

// ErrStreamFatal reports a Telnyx error frame that ends the media stream.
var ErrStreamFatal = errors.New("telnyx: fatal stream error frame")

// Telnyx stream error codes, from the media-streaming error frame documentation.
// 100003, 100004 and 100005 reject a frame CallHarbor sent or report a rate
// limit: the stream can continue. Any other code, including the unknown error
// 100002, is treated as fatal.
const (
	streamErrMalformedFrame = 100003
	streamErrInvalidMedia   = 100004
	streamErrRateLimit      = 100005
)

// FatalStreamError reports whether an error frame with code ends the stream.
// Codes CallHarbor knows as non-fatal are the frame rejections and rate limit.
// Every other code is fatal, so an unrecognized code cannot leave a stream
// running with unknown state.
func FatalStreamError(code int64) bool {
	switch code {
	case streamErrMalformedFrame, streamErrInvalidMedia, streamErrRateLimit:
		return false
	}
	return true
}

// Close releases the stream. The bridge owns no network resources. Held audio is
// discarded, so nothing is released after the stream has ended.
func (s *BridgeSink) Close() error {
	s.mu.Lock()
	s.held, s.heldBytes, s.heldDue = nil, 0, false
	s.tail, s.tailSrc = nil, audio.SourceRef{}
	s.mu.Unlock()
	return nil
}

// AgentAudio sends one provider output chunk to Telnyx followed by its mark.
// wmu is held from the cut check through the media and mark writes, so a
// concurrent Interrupt cannot put clear between them or before them.
//
// Gating: an item ID that was cut suppresses that item, and identified items
// never touch the anonymous state. Audio without an item ID is suppressed while
// the anonymous turn is closed. A cut closes the gate, and the caller's speech
// end edge (or the turn-length bound) reopens it, both inside Media. After that
// reopen, unidentified audio that keeps arriving without a quiet gap of
// StaleReplyGap is treated as the cut reply's tail and dropped, for at most
// StaleDrainMax. Because the check is by the presence of an item ID alone, no
// unidentified chunk can bypass a closed gate.
//
// A full pending-mark ledger returns ErrPlayoutBackpressure before anything is
// sent, so the stream never writes media it cannot account for.
func (s *BridgeSink) AgentAudio(ctx context.Context, src audio.SourceRef, provider []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	// Held audio is older than this chunk, so it is released first. It is only
	// non-empty while the gate is open, so this is a no-op while the gate is closed.
	if err := s.flushHeld(ctx, false); err != nil {
		return err
	}
	s.mu.Lock()
	now := s.now()
	if src.ItemID != "" {
		if s.cut[src.ItemID] {
			s.mu.Unlock()
			return nil
		}
	} else {
		class := s.anonClassLocked(now)
		s.anonLast = now
		if s.heldDue && class == anonSend {
			// A release is pending: this chunk follows the held ones, so it is
			// queued behind them and sent by the release.
			class = anonHold
		}
		if class != anonSend {
			if class == anonHold {
				s.holdLocked(now, provider)
			}
			s.mu.Unlock()
			return nil
		}
	}
	chunks, err := s.frameLocked(src, provider, now)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.emitAll(ctx, chunks, now)
}

// wireChunk is one outbound media chunk: its payload in leg bytes, and, once
// committed, its mark and the time it starts playing.
type wireChunk struct {
	src audio.SourceRef
	// payload is the chunk as sent, in leg bytes, including any silence padding.
	payload []byte
	// model is the length in leg bytes of the provider audio at the start of
	// payload. The rest of payload is padding. It is len(payload) when unpadded.
	model     int
	mark      string
	playStart time.Time
}

// frameLocked converts one provider chunk and frames it into wire chunks, each
// recorded in the playout ledger in order. Audio shorter than MinOutboundChunk
// stays in the tail. A chunk from another source first flushes the tail padded
// with silence. A tail is also flushed when the leg is idle. Chunks longer than
// MaxOutboundChunk are split. The whole plan is checked against the ledger's
// pending capacity before any chunk is committed, so ErrPlayoutBackpressure
// leaves the ledger and tail unchanged. After that check, commitLocked cannot
// fail in practice: every planned payload is a whole, non-empty number of
// samples, and the ledger rejects only empty chunks. Should it fail anyway, the
// chunks committed so far stay in the ledger and are not sent, and the error is
// returned. The caller holds wmu and mu.
func (s *BridgeSink) frameLocked(src audio.SourceRef, provider []byte, now time.Time) ([]wireChunk, error) {
	// Overdue marks are only counted here; the expiry error is not a stream
	// failure, and the unconfirmed audio is already accounted for in the ledger.
	_ = s.bridge.Expire(now)
	if s.bridge.PendingLive() >= MaxPendingMarks {
		return nil, ErrPlayoutBackpressure
	}
	leg, err := s.bridge.ConvertAgent(provider)
	if err != nil {
		return nil, err
	}
	minB, maxB := s.chunkBytes(MinOutboundChunk), s.chunkBytes(MaxOutboundChunk)
	var plan []wireChunk
	buf := s.tail
	if len(buf) > 0 && s.tailSrc != src {
		p, err := s.padTail(buf)
		if err != nil {
			return nil, err
		}
		plan = append(plan, wireChunk{src: s.tailSrc, payload: p, model: len(buf)})
		buf = nil
	}
	buf = append(append([]byte(nil), buf...), leg...)
	for len(buf) >= minB {
		n := min(len(buf), maxB)
		plan = append(plan, wireChunk{src: src, payload: buf[:n], model: n})
		buf = buf[n:]
	}
	if len(buf) > 0 && !s.bridge.PlayoutEnd().After(now.Add(MinOutboundChunk)) {
		p, err := s.padTail(buf)
		if err != nil {
			return nil, err
		}
		plan = append(plan, wireChunk{src: src, payload: p, model: len(buf)})
		buf = nil
	}
	if s.bridge.PendingLive()+len(plan) > MaxPendingMarks {
		// The converted audio is consumed with the error, as the resampler
		// state has already advanced. Nothing was recorded or sent.
		return nil, ErrPlayoutBackpressure
	}
	out := make([]wireChunk, 0, len(plan))
	for _, c := range plan {
		committed, err := s.commitLocked(c, now)
		if err != nil {
			return nil, err
		}
		out = append(out, committed)
	}
	s.tail, s.tailSrc = buf, src
	if len(buf) == 0 {
		s.tail, s.tailSrc = nil, audio.SourceRef{}
	}
	return out, nil
}

// chunkBytes is the leg byte size of d, whole samples.
func (s *BridgeSink) chunkBytes(d time.Duration) int {
	f := s.bridge.LegFormat()
	return f.Samples(d) * f.BytesPerSample()
}

// padTail returns b extended with codec silence to MinOutboundChunk. Silence is
// the encoding of zero samples, so it is PCMU 0xFF, PCMA 0xD5 or L16 zero.
func (s *BridgeSink) padTail(b []byte) ([]byte, error) {
	f := s.bridge.LegFormat()
	missing := f.Samples(MinOutboundChunk) - len(b)/f.BytesPerSample()
	sil, err := audio.Encode(nil, f, make([]int16, missing))
	if err != nil {
		return nil, err
	}
	return append(append([]byte(nil), b...), sil...), nil
}

// commitLocked records one wire chunk in the playout ledger and returns it with
// its mark and play start. The caller holds wmu and mu.
func (s *BridgeSink) commitLocked(c wireChunk, now time.Time) (wireChunk, error) {
	// The chunk starts when the leg's queue drains or now, whichever is later.
	playStart := s.bridge.PlayoutEnd()
	if playStart.Before(now) {
		playStart = now
	}
	mark, err := s.bridge.Send(c.src, len(c.payload), c.model, now)
	if err != nil {
		return wireChunk{}, err
	}
	s.last, s.hasLast = c.src, true
	c.mark, c.playStart = mark, playStart
	return c, nil
}

// flushTailLocked sends the pending tail now, padded to MinOutboundChunk. The
// caller holds wmu and mu and must check that a tail exists.
func (s *BridgeSink) flushTailLocked(now time.Time) ([]wireChunk, error) {
	_ = s.bridge.Expire(now)
	if s.bridge.PendingLive() >= MaxPendingMarks {
		return nil, ErrPlayoutBackpressure
	}
	p, err := s.padTail(s.tail)
	if err != nil {
		return nil, err
	}
	c, err := s.commitLocked(wireChunk{src: s.tailSrc, payload: p, model: len(s.tail)}, now)
	if err != nil {
		return nil, err
	}
	s.tail, s.tailSrc = nil, audio.SourceRef{}
	return []wireChunk{c}, nil
}

// emitAll writes prepared chunks in order. The caller holds wmu.
func (s *BridgeSink) emitAll(ctx context.Context, chunks []wireChunk, now time.Time) error {
	for _, c := range chunks {
		if err := s.emit(ctx, c.payload, c.mark, c.playStart, now); err != nil {
			return err
		}
	}
	return nil
}

// emit writes one prepared chunk: its media, then its mark. The caller holds
// wmu, so a Cut cannot interleave with the chunk.
func (s *BridgeSink) emit(ctx context.Context, payload []byte, mark string, playStart, now time.Time) error {
	media, err := MediaMessage(payload)
	if err != nil {
		return err
	}
	if err := s.send(ctx, media); err != nil {
		return err
	}
	// Tapped only once the media is on the wire. wmu is still held, so a Cut
	// cannot interleave between the send and the tap, and audio the provider
	// never received is not recorded as played.
	if s.Tap != nil {
		s.Tap.AgentPayload(playStart, payload, now)
	}
	markMsg, err := MarkMessage(mark)
	if err != nil {
		return err
	}
	return s.send(ctx, markMsg)
}

// flushIdleTail sends a pending tail, padded, once the leg would otherwise go
// idle within MinOutboundChunk. It is called from Media and from Mark. Media
// covers the leg while caller audio flows. Mark covers the echo of the last
// mark, which arrives when the leg queue drains, so the final short tail of a
// reply is sent even if inbound media has paused. Callers must not hold wmu or
// mu. It takes wmu, then mu, and does nothing when no tail is pending.
func (s *BridgeSink) flushIdleTail() error {
	// Fast path: with no tail there is nothing to flush, so the inbound read
	// loop does not wait on wmu, which a slow outbound write may hold.
	s.mu.Lock()
	idle := len(s.tail) == 0
	s.mu.Unlock()
	if idle {
		return nil
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), heldFlushTimeout)
	defer cancel()
	s.mu.Lock()
	now := s.now()
	if len(s.tail) == 0 || s.bridge.PlayoutEnd().After(now.Add(MinOutboundChunk)) {
		s.mu.Unlock()
		return nil
	}
	chunks, err := s.flushTailLocked(now)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.emitAll(ctx, chunks, now)
}

// releaseHeld sends held audio after a reopen. It takes wmu, then mu, the order
// AgentAudio and Interrupt use, and it is called from Media with no lock held.
// A failure ends the stream through Media's error return.
func (s *BridgeSink) releaseHeld() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), heldFlushTimeout)
	defer cancel()
	return s.flushHeld(ctx, true)
}

// flushHeld releases held anonymous audio in arrival order while the gate is
// open. Each chunk is accounted under the source HeldSource gives at release, so
// a reply that began before the caller's end edge is booked to the utterance
// that edge opened. Backpressure is checked before conversion: if the ledger
// cannot take another chunk, the chunk stays held and ErrPlayoutBackpressure is
// returned. Once a chunk has been converted it leaves the held queue whatever
// the outcome. A framing failure after conversion drops it with the error, so a
// retry never converts it twice. flushHeld is called with wmu held and mu
// released. fromMedia is true only for the end-edge release from Media; the agent
// path passes false and leaves a pending release to Media.
func (s *BridgeSink) flushHeld(ctx context.Context, fromMedia bool) error {
	for {
		s.mu.Lock()
		if s.releasableLocked(fromMedia) {
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		// HeldSource reads another lock, so it is called without mu held.
		src := audio.SourceRef{}
		if s.HeldSource != nil {
			src = s.HeldSource()
		}
		s.mu.Lock()
		if s.releasableLocked(fromMedia) {
			s.mu.Unlock()
			return nil
		}
		now := s.now()
		// Capacity is checked before conversion. ConvertAgent advances the
		// resampler, so a chunk that failed after conversion would be
		// converted again on retry and fed to the resampler twice.
		_ = s.bridge.Expire(now)
		if s.bridge.PendingLive() >= MaxPendingMarks {
			s.mu.Unlock()
			return ErrPlayoutBackpressure
		}
		provider := s.held[0]
		chunks, err := s.frameLocked(src, provider, now)
		// Whatever the outcome, this chunk leaves the held queue. Conversion
		// may already have advanced the resampler, so a retry would convert it
		// again. A failure ends the stream, and held audio is discarded with it.
		s.held[0] = nil
		s.held = s.held[1:]
		s.heldBytes -= len(provider)
		if err != nil {
			s.mu.Unlock()
			return err
		}
		s.mu.Unlock()
		if err := s.emitAll(ctx, chunks, now); err != nil {
			return err
		}
	}
}

// releasableLocked reports whether flushHeld has nothing to send now. It clears
// heldDue when no release can be pending: the gate is closed or nothing is held.
// A pending release belongs to the caller's end edge in Media, so the agent path
// (fromMedia false) leaves held audio to Media until that edge has advanced the
// utterance. The caller holds mu.
func (s *BridgeSink) releasableLocked(fromMedia bool) bool {
	if s.anonClosed || len(s.held) == 0 {
		s.heldDue = false
		return true
	}
	return s.heldDue && !fromMedia
}

// Interrupt cuts agent audio unconditionally: queued audio is dropped, the
// anonymous gate closes and enters its stale drain (see StaleReplyGap), and
// Telnyx is sent a clear. The cut and clear are
// ordered after any agent media already being written. It returns what was cut
// so the engine can truncate the provider's record of the item to the audio the
// caller actually heard.
func (s *BridgeSink) Interrupt(ctx context.Context) (Cut, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	cut := s.cutLocked()
	s.mu.Unlock()
	return cut, s.send(ctx, ClearMessage())
}

// InterruptTurn cuts agent audio only while the caller is still in turn, the
// turn number of the Start edge that requested the cut. If the caller has since
// ended that turn, or a later turn has begun, the cut is refused: no clear is
// sent and ok is false. The check and the cut happen under the same locks as
// AgentAudio and Media, so they cannot interleave with a reply or an edge.
func (s *BridgeSink) InterruptTurn(ctx context.Context, turn uint64) (Cut, bool, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	if s.turn != turn || !s.inTurn {
		s.mu.Unlock()
		return Cut{}, false, nil
	}
	cut := s.cutLocked()
	s.mu.Unlock()
	return cut, true, s.send(ctx, ClearMessage())
}

// cutLocked records and performs the cut. The caller holds wmu and mu.
func (s *BridgeSink) cutLocked() Cut {
	var cut Cut
	if s.Tap != nil {
		s.Tap.Cut(s.now())
	}
	if s.hasLast {
		cut.ItemID, cut.ContentIndex, cut.Source = s.last.ItemID, s.last.ContentIndex, s.last
		if s.last.ItemID != "" {
			s.cut[s.last.ItemID] = true
		}
	}
	s.anonClosed = true
	s.anonDrain = true
	// A cut discards held audio: it belongs to the reply that the cut answered.
	s.held, s.heldBytes, s.heldDue = nil, 0, false
	// The pending tail was never sent, so it leaves no ledger entry, mark or
	// tap. Discarding it here keeps it from being sent after the cut. Its source
	// may be a different item from s.last (a short first delta of a new reply
	// that has not yet reached the ledger), so that item is marked cut too. Its
	// later deltas are then refused by the gate in AgentAudio.
	if len(s.tail) > 0 && s.tailSrc.ItemID != "" {
		s.cut[s.tailSrc.ItemID] = true
	}
	s.tail, s.tailSrc = nil, audio.SourceRef{}
	// The cut starts the quiet-gap clock. A stale anonLast from before the cut
	// would clear the drain on the first tail chunk.
	s.anonLast = s.now()
	cut.Audible = s.bridge.Interrupt(s.now())
	// Read after the clear: Clear adds the in-flight played portion to the
	// item's estimate, which is the value truncate must report.
	if cut.ItemID != "" {
		if it, ok := s.bridge.Item(s.last); ok {
			cut.Played, cut.Sent = s.bridge.Position(s.last, s.now()), it.Sent
		}
	}
	return cut
}

// PlayoutEnd is when queued agent audio finishes at real-time rate. The engine
// reads it to decide whether agent audio is audible at a caller speech onset.
func (s *BridgeSink) PlayoutEnd() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bridge.PlayoutEnd()
}

// AnyUnconfirmed reports whether any agent item has playout the leg never
// echoed. It takes the sink lock, so it is safe after the stream has ended.
func (s *BridgeSink) AnyUnconfirmed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.bridge.Items() {
		if it.Unconfirmed > 0 {
			return true
		}
	}
	return false
}

// Playout returns the playout accounting for one source. It takes the sink
// lock, so it is safe to call from any goroutine while the stream runs. The
// ledger counts model audio only, so padding is never reported as played.
func (s *BridgeSink) Playout(src audio.SourceRef) (audio.ItemPlayout, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bridge.Item(src)
}

// ReopenTurn opens the anonymous turn after the caller has finished speaking,
// so the model's next reply, which carries no item ID, can play. Unidentified
// audio still arriving as the cut reply's tail is drained (see StaleReplyGap).
// Identified items cut earlier stay suppressed. Media already calls this on
// every speech end edge; it is exported for transports that learn of the end
// elsewhere.
func (s *BridgeSink) ReopenTurn() {
	s.mu.Lock()
	s.reopenAnonLocked(s.now())
	s.mu.Unlock()
}
