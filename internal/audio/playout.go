package audio

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Played-audio accounting for a telephony leg whose only playback evidence is
// an echoed marker (Telnyx "mark"). Telnyx echoes a mark when the media queued
// before it finishes, but ALSO immediately when nothing is queued and in bulk
// after "clear", with no field distinguishing the cases. The ledger therefore
// classifies every echo against its own send history instead of trusting it.

// SourceRef ties an outbound chunk to the voice-provider output it came from.
type SourceRef struct {
	// ItemID is the provider output identifier (Realtime item_id). It is empty
	// for protocols without one (GPT-Live).
	ItemID       string
	ContentIndex int
	// Utterance is a locally assigned agent utterance number for audio without
	// an ItemID, so playout can be accounted per utterance. It is zero when
	// ItemID is set. It never takes part in barge-in gating, which is decided
	// by ItemID alone.
	Utterance uint64
}

// MarkOutcome classifies an echoed mark.
type MarkOutcome int

const (
	// MarkPlayed: the echo arrived no earlier than real-time playout allows
	// and no clear was issued while it was pending.
	MarkPlayed MarkOutcome = iota + 1
	// MarkFlushed: the chunk was discarded by a clear; it is not played audio.
	MarkFlushed
	// MarkEarly: echoed before its audio could have finished at real-time
	// rate (e.g. Telnyx returned it because its queue was empty). Not
	// accepted as playback evidence.
	MarkEarly
)

func (o MarkOutcome) String() string {
	switch o {
	case MarkPlayed:
		return "played"
	case MarkFlushed:
		return "flushed"
	case MarkEarly:
		return "early"
	}
	return "unknown"
}

var (
	ErrUnknownMark     = errors.New("audio: echo for unknown mark")
	ErrMarkOutOfOrder  = errors.New("audio: mark echoed out of FIFO order")
	ErrPlayoutTimedOut = errors.New("audio: playout confirmation missing")
)

// ItemPlayout is the per-source accounting result. Every duration below is
// model audio: the provider's audio, excluding any silence padding a chunk
// carries on the wire. Padding is never Sent, Confirmed, Estimated, Discarded or
// Unconfirmed.
type ItemPlayout struct {
	Source SourceRef
	// Sent is model audio handed to the telephony leg.
	Sent time.Duration
	// Confirmed is model audio whose following mark echoed as MarkPlayed.
	Confirmed time.Duration
	// Estimated is the best estimate of audible model audio: Confirmed plus the
	// real-time elapsed model portion of chunks interrupted by a clear. It is an
	// approximation and always within [Confirmed, Sent].
	Estimated time.Duration
	// Discarded is model audio removed by clear before it could have played.
	Discarded time.Duration
	// Unconfirmed is model audio whose mark never echoed within the grace period
	// or echoed too early.
	Unconfirmed time.Duration
	// Interrupted is true if a clear cut this item.
	Interrupted bool
}

type chunk struct {
	mark      string
	seq       uint64
	src       SourceRef
	dur       time.Duration // wire duration: queue timing and echo windows
	model     time.Duration // model duration: the prefix of the chunk that is not padding
	playStart time.Time
	cleared   bool
	expired   bool
}

// seqRange is an inclusive run of trimmed mark sequence numbers.
type seqRange struct{ lo, hi uint64 }

// PlayoutLedger tracks chunks sent to one telephony leg. It is not safe for
// concurrent use; the owning media loop serialises access.
type PlayoutLedger struct {
	format    Format
	tolerance time.Duration
	grace     time.Duration
	seq       uint64
	queueEnd  time.Time
	pending   []*chunk
	// trimmed holds the sequence numbers of expired chunks that trimExpired
	// dropped from pending, as sorted, disjoint inclusive ranges, at most
	// maxTrimmedRanges of them. Older ranges are folded into trimmedThrough.
	// An echo for one of them is a genuine late echo, not a forged or unknown
	// mark, so it is accepted without touching the accounting, which was
	// settled at expiry.
	trimmed []seqRange
	// trimmedThrough is the highest sequence folded out of trimmed. Every
	// sequence at or below it that is no longer pending is accepted as a late
	// echo; see takeTrimmed.
	trimmedThrough uint64
	items          map[SourceRef]*ItemPlayout
	order          []SourceRef
}

// NewPlayoutLedger creates a ledger. tolerance bounds how much earlier than
// real-time an echo may arrive and still count as played (jitter); grace is
// how long after expected completion an echo may be outstanding.
func NewPlayoutLedger(f Format, tolerance, grace time.Duration) (*PlayoutLedger, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	if tolerance < 0 || grace <= 0 {
		return nil, fmt.Errorf("audio: invalid ledger timing tolerance=%v grace=%v", tolerance, grace)
	}
	return &PlayoutLedger{format: f, tolerance: tolerance, grace: grace, items: map[SourceRef]*ItemPlayout{}}, nil
}

func (l *PlayoutLedger) item(src SourceRef) *ItemPlayout {
	it, ok := l.items[src]
	if !ok {
		it = &ItemPlayout{Source: src}
		l.items[src] = it
		l.order = append(l.order, src)
	}
	return it
}

// Send records one chunk handed to the leg at now and returns the mark name the
// caller must send immediately after the media. wireN is the encoded length on
// the leg, which includes any silence padding; modelN is the part of it that is
// the provider's audio, and it is a prefix of the chunk. Queue timing and echo
// classification use the wire length. Every accounting total uses the model
// length, so padding never counts as model audio. modelN must be whole samples,
// at least one sample, and at most wireN.
func (l *PlayoutLedger) Send(src SourceRef, wireN, modelN int, now time.Time) (string, error) {
	d, err := l.format.Duration(wireN)
	if err != nil {
		return "", err
	}
	if d <= 0 {
		return "", fmt.Errorf("audio: empty playout chunk")
	}
	m, err := l.format.Duration(modelN)
	if err != nil {
		return "", err
	}
	if m <= 0 || modelN > wireN {
		return "", fmt.Errorf("audio: model length %d must be 1..%d bytes", modelN, wireN)
	}
	start := now
	if l.queueEnd.After(start) {
		start = l.queueEnd
	}
	l.queueEnd = start.Add(d)
	l.seq++
	c := &chunk{mark: "ch-" + strconv.FormatUint(l.seq, 10), seq: l.seq, src: src, dur: d, model: m, playStart: start}
	l.pending = append(l.pending, c)
	l.item(src).Sent += m
	return c.mark, nil
}

// Echo classifies an echoed mark received at now.
func (l *PlayoutLedger) Echo(name string, now time.Time) (MarkOutcome, error) {
	idx := -1
	for i, c := range l.pending {
		if c.mark == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		// Not pending: either trimmed (a genuine late echo, see trimExpired) or
		// unknown. A trimmed echo is accepted as MarkEarly and changes no
		// accounting: Unconfirmed was recorded at expiry. At or below
		// trimmedThrough a repeat echo is accepted too, for the same reason.
		if seq, ok := parseMarkSeq(name); ok && l.takeTrimmed(seq) {
			return MarkEarly, nil
		}
		return 0, fmt.Errorf("%w %q", ErrUnknownMark, name)
	}
	c := l.pending[idx]
	if c.cleared {
		l.remove(idx)
		return MarkFlushed, nil
	}
	for _, p := range l.pending[:idx] {
		if !p.cleared && !p.expired {
			return 0, fmt.Errorf("%w: %q before %q", ErrMarkOutOfOrder, name, p.mark)
		}
	}
	l.remove(idx)
	it := l.item(c.src)
	if c.expired {
		// Late echo after timeout: keep it unconfirmed; evidence already failed.
		return MarkEarly, nil
	}
	if now.Before(c.playStart.Add(c.dur).Add(-l.tolerance)) {
		it.Unconfirmed += c.model
		return MarkEarly, nil
	}
	it.Confirmed += c.model
	it.Estimated += c.model
	return MarkPlayed, nil
}

func (l *PlayoutLedger) remove(i int) {
	copy(l.pending[i:], l.pending[i+1:])
	l.pending[len(l.pending)-1] = nil
	l.pending = l.pending[:len(l.pending)-1]
}

// Clear records that a clear command was sent at now. Pending chunks that
// had not finished by now are split into an estimated-played prefix and a
// discarded remainder; their eventual echoes are classified as MarkFlushed.
// Chunks that should already have finished keep awaiting their in-flight
// echo, which still confirms or fails them individually. It reports whether
// any chunk was still playing at now, i.e. whether the clear cut audible audio.
func (l *PlayoutLedger) Clear(now time.Time) (cut bool) {
	for _, c := range l.pending {
		if c.cleared || c.expired {
			continue
		}
		if !now.Before(c.playStart.Add(c.dur)) {
			continue
		}
		c.cleared = true
		cut = true
		it := l.item(c.src)
		played := playedModel(c, now)
		it.Estimated += played
		it.Discarded += c.model - played
		it.Interrupted = true
	}
	l.queueEnd = now
	return cut
}

// QueueEnd is the media time at which everything sent so far finishes playing
// at real-time rate. A time at or before now means nothing is queued.
func (l *PlayoutLedger) QueueEnd() time.Time { return l.queueEnd }

// Expire marks chunks whose echo is overdue at now and returns
// ErrPlayoutTimedOut if any were found. Overdue chunks count as Unconfirmed,
// once, when they are marked expired. An expired chunk stays in the pending
// list so a late echo is still classified in FIFO order; the list is bounded
// by MaxExpiredPending, see trimExpired.
func (l *PlayoutLedger) Expire(now time.Time) error {
	var n int
	for _, c := range l.pending {
		if c.cleared || c.expired {
			continue
		}
		if now.After(c.playStart.Add(c.dur).Add(l.grace)) {
			c.expired = true
			l.item(c.src).Unconfirmed += c.model
			n++
		}
	}
	l.trimExpired()
	if n > 0 {
		return fmt.Errorf("%w: %d chunk(s)", ErrPlayoutTimedOut, n)
	}
	return nil
}

// MaxExpiredPending bounds the expired chunks kept for late echoes on one leg.
// A stalled leg would otherwise grow the pending list for as long as it stalls.
// Past the bound the oldest expired chunks are dropped. Their Unconfirmed time
// was recorded at expiry, so the accounting is unchanged; only a very late echo
// for a dropped chunk is no longer recognised, and it is reported as unknown.
const MaxExpiredPending = 256

// maxTrimmedRanges bounds the trimmed-sequence ranges kept for late echoes. Each
// trim run that is not contiguous with the previous one adds a range, so an
// alternating loss pattern would otherwise grow the list without limit. Past
// this bound the oldest range is folded into trimmedThrough. Folding widens
// what is accepted: a repeat echo of an already-echoed mark below the watermark
// is accepted as well. That changes no accounting, so it is harmless.
const maxTrimmedRanges = 64

// trimExpired drops the oldest expired chunks once more than MaxExpiredPending
// of them are waiting. Unexpired chunks are never dropped. Each dropped
// sequence is recorded in trimmed, so its late echo is still classified.
func (l *PlayoutLedger) trimExpired() {
	expired := 0
	for _, c := range l.pending {
		if c.expired {
			expired++
		}
	}
	excess := expired - MaxExpiredPending
	if excess <= 0 {
		return
	}
	kept := l.pending[:0]
	for _, c := range l.pending {
		if c.expired && excess > 0 {
			excess--
			l.addTrimmed(c.seq)
			continue
		}
		kept = append(kept, c)
	}
	for i := len(kept); i < len(l.pending); i++ {
		l.pending[i] = nil
	}
	l.pending = kept
}

// addTrimmed records one dropped sequence, merging it into the ranges.
// Trimming is oldest-first, so sequences arrive in ascending order and the
// common case extends the last range.
func (l *PlayoutLedger) addTrimmed(seq uint64) {
	if n := len(l.trimmed); n > 0 && l.trimmed[n-1].hi+1 == seq {
		l.trimmed[n-1].hi = seq
	} else {
		l.trimmed = append(l.trimmed, seqRange{lo: seq, hi: seq})
	}
	l.foldTrimmed()
}

// foldTrimmed folds the oldest ranges into trimmedThrough until the list is
// within maxTrimmedRanges. Ranges are sorted, so the oldest has the lowest
// sequences and folding it keeps the watermark a single upper bound.
func (l *PlayoutLedger) foldTrimmed() {
	for len(l.trimmed) > maxTrimmedRanges {
		if hi := l.trimmed[0].hi; hi > l.trimmedThrough {
			l.trimmedThrough = hi
		}
		copy(l.trimmed, l.trimmed[1:])
		l.trimmed = l.trimmed[:len(l.trimmed)-1]
	}
}

// takeTrimmed reports whether a non-pending sequence is a trimmed mark whose
// late echo must be accepted. A sequence at or below trimmedThrough is always
// accepted and is not removed. Its accounting was settled at expiry, so a
// repeat echo there changes nothing. Every such sequence was issued, because
// trimmedThrough never exceeds the last issued sequence. A sequence inside a
// range is accepted once and removed, so a repeat echo above the watermark is
// unknown. A sequence above the watermark outside every range was never trimmed
// and is not accepted.
func (l *PlayoutLedger) takeTrimmed(seq uint64) bool {
	if seq <= l.trimmedThrough {
		return true
	}
	for i, r := range l.trimmed {
		if seq < r.lo || seq > r.hi {
			continue
		}
		switch {
		case r.lo == r.hi:
			l.trimmed = append(l.trimmed[:i], l.trimmed[i+1:]...)
		case seq == r.lo:
			l.trimmed[i].lo++
		case seq == r.hi:
			l.trimmed[i].hi--
		default:
			// Split the range around seq.
			tail := seqRange{lo: seq + 1, hi: r.hi}
			l.trimmed[i].hi = seq - 1
			l.trimmed = append(l.trimmed[:i+1], append([]seqRange{tail}, l.trimmed[i+1:]...)...)
			l.foldTrimmed()
		}
		return true
	}
	return false
}

// parseMarkSeq extracts the sequence number from a mark name issued by Send.
func parseMarkSeq(name string) (uint64, bool) {
	const prefix = "ch-"
	if len(name) <= len(prefix) || name[:len(prefix)] != prefix {
		return 0, false
	}
	seq, err := strconv.ParseUint(name[len(prefix):], 10, 64)
	if err != nil || seq == 0 {
		return 0, false
	}
	return seq, true
}

// Pending reports chunks still awaiting an echo.
func (l *PlayoutLedger) Pending() int { return len(l.pending) }

// PendingLive counts marks still awaiting an echo that have not expired. An
// expired mark is kept only so a late echo can be classified; it no longer
// represents audio the stream is waiting on, so it does not count toward a
// playout cap.
func (l *PlayoutLedger) PendingLive() int {
	n := 0
	for _, c := range l.pending {
		if !c.expired {
			n++
		}
	}
	return n
}

// Position reports the audible position of one source at now, for a truncate
// at a cut. It is Estimated plus the model duration of chunks that finished at
// real-rate but whose echo has not arrived yet, capped at Sent. Padding is never
// counted, so Position is model audio. Estimated alone
// lags by those chunks, because only an echo moves a chunk into Confirmed.
//
// This is derived from the send-time queue, so it can overstate by network and
// jitter latency: a chunk counted as finished may still be in transit to the
// caller. It is never more than Sent.
func (l *PlayoutLedger) Position(src SourceRef, now time.Time) time.Duration {
	it, ok := l.items[src]
	if !ok {
		return 0
	}
	pos := it.Estimated
	for _, c := range l.pending {
		if c.src != src || c.cleared || c.expired {
			continue
		}
		if !now.Before(c.playStart.Add(c.dur)) {
			pos += c.model
		}
	}
	if pos > it.Sent {
		pos = it.Sent
	}
	return pos
}

// playedModel is the model audio of chunk c that has played by now: the
// elapsed wire time within the chunk, capped at its model length. Padding is a
// suffix of the chunk, so the played wire time maps to played model time by the
// same cap.
func playedModel(c *chunk, now time.Time) time.Duration {
	elapsed := now.Sub(c.playStart)
	if elapsed < 0 {
		elapsed = 0
	}
	if elapsed > c.dur {
		elapsed = c.dur
	}
	return min(elapsed, c.model)
}

// Item returns the accounting for one source.
func (l *PlayoutLedger) Item(src SourceRef) (ItemPlayout, bool) {
	it, ok := l.items[src]
	if !ok {
		return ItemPlayout{}, false
	}
	return *it, true
}

// Items returns all sources in first-sent order.
func (l *PlayoutLedger) Items() []ItemPlayout {
	out := make([]ItemPlayout, 0, len(l.order))
	for _, s := range l.order {
		out = append(out, *l.items[s])
	}
	return out
}
