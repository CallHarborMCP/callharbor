package realtimews

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/realtime"
)

// Out-of-band caller transcription. For each caller audio item the session
// sends one response.create with conversation "none" that references the item
// and asks the configured voice model for a verbatim, text-only transcription.
// That response is not part of the call conversation: its audio and agent
// transcript events are never forwarded, and its text is reported only as
// caller transcript. Input transcription (audio.input.transcription) is never
// set, so no separately billed transcription model is involved.
const (
	oobPurposeKey       = "callharbor_purpose"
	oobPurpose          = "caller_transcript"
	oobItemKey          = "callharbor_item_id"
	oobEventPrefix      = "ch_oob_"
	oobCancelPrefix     = "ch_oob_cancel_"
	oobMaxOutputTokens  = 1024
	maxOOBTracked       = 4096
	MaxPendingOutOfBand = 8
	// maxOOBParts bounds the text parts one out-of-band response may carry. A
	// response past it fails as output_parts_limit and keeps the text it streamed.
	maxOOBParts = 32
	// maxOOBText bounds the caller text one out-of-band response may hold: per
	// part, the larger of its streamed deltas and its output_text.done text,
	// summed over the parts. The completed response.done output text is measured
	// the same way. A response past it fails as output_text_limit and keeps the
	// text it streamed. The literal matches transcript.MaxTurnText but is not
	// imported: realtimews is a transport adapter and must not depend on the
	// transcript recorder.
	maxOOBText       = 32 << 10
	OutOfBandTimeout = 30 * time.Second
	oobPrompt        = "Transcribe only the referenced caller audio, verbatim, in the language spoken. " +
		"Do not translate, answer, summarize or add anything. If there is no speech, output nothing."
)

// itemIDPattern is the item_reference id pattern of the Realtime client schema.
var itemIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

// oobRequest is one out-of-band transcription from send to a terminal state.
type oobRequest struct {
	itemID     string
	eventID    string
	responseID string
	seq        int
	started    time.Time
	// parts holds the text parts seen so far, by output and content index.
	parts map[oobPartKey]*oobPart
}

// oobPartKey identifies one text part of an out-of-band response.
type oobPartKey struct{ output, content int }

// oobPart is one text part of an out-of-band response.
type oobPart struct {
	// streamed is the text already forwarded as provisional caller text: the
	// deltas, plus any output_text.done text the deltas did not carry. It is what
	// a non-completed response keeps. It is a byte slice so each delta appends in
	// amortised constant time instead of copying the whole text.
	streamed []byte
	// done is the text of the part's output_text.done. It replaces streamed as
	// the part's text. A later delta clears it, since the stream moved on.
	done *string
}

func (p *oobPart) text() string {
	if p.done != nil {
		return *p.done
	}
	return string(p.streamed)
}

// held is the caller text the part holds for the cap. The streamed bytes and the
// done bytes are usually the same text: a done that extends the deltas makes
// streamed equal to done. Counting the two buffers separately would count that
// text twice, so the measure is the larger of the two. A done that is not a
// prefix of the deltas can make the two differ; the measure still bounds the
// text, and the memory held for the part is at most two buffers of this size.
func (p *oobPart) held() int {
	n := len(p.streamed)
	if p.done != nil && len(*p.done) > n {
		n = len(*p.done)
	}
	return n
}

// heldBytes is the bytes of text the request holds across all its parts. It is
// recomputed from the parts rather than kept as a running total, so it cannot
// drift from them. The parts are capped at maxOOBParts, so this stays cheap.
func (req *oobRequest) heldBytes() int {
	n := 0
	for _, p := range req.parts {
		n += p.held()
	}
	return n
}

// hasDone reports whether any output_text.done part arrived for the request.
func (req *oobRequest) hasDone() bool {
	for _, p := range req.parts {
		if p.done != nil {
			return true
		}
	}
	return false
}

// collectedText returns the text of the request's parts in (output, content)
// index order, joined by plain concatenation, as the deltas are joined. ok is
// false when no text part was seen.
func (req *oobRequest) collectedText() (string, bool) {
	if len(req.parts) == 0 {
		return "", false
	}
	keys := make([]oobPartKey, 0, len(req.parts))
	for k := range req.parts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].output != keys[j].output {
			return keys[i].output < keys[j].output
		}
		return keys[i].content < keys[j].content
	})
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(req.parts[k].text())
	}
	return b.String(), true
}

// finalText is the text of a completed response. When any output_text.done part
// arrived, the collected parts are the source. Otherwise the text parts of the
// response.done output are, since they are the response's own final output. With
// neither, the streamed deltas are the only text the response produced.
func (req *oobRequest) finalText(outText string, hasOutputText bool) (string, bool) {
	if !req.hasDone() && hasOutputText {
		return outText, true
	}
	return req.collectedText()
}

// oobState is owned by one Session and touched only from Next, the single
// downlink reader, so it needs no lock.
type oobState struct {
	now         func() time.Time
	seq         int
	cancelSeq   int
	unsupported bool
	// requested is the bounded set of item ids already requested or failed.
	requested     map[string]bool
	requestedList []string
	// pending holds every in-flight request, keyed by client event id.
	pending map[string]*oobRequest
	// byResponse maps a correlated response id to its request.
	byResponse map[string]*oobRequest
	// retired holds response ids that reached a terminal state or timed out.
	// Their late events are dropped, never delivered as call audio or text.
	retired     map[string]bool
	retiredList []string
	// fifo holds normalized events that Next returns before reading again.
	fifo []realtime.Event
	// cancel holds targeted response.cancel messages for our own responses,
	// sent by Next through the bounded write.
	cancel [][]byte
}

func newOOBState(now func() time.Time) *oobState {
	return &oobState{
		now:        now,
		requested:  map[string]bool{},
		pending:    map[string]*oobRequest{},
		byResponse: map[string]*oobRequest{},
		retired:    map[string]bool{},
	}
}

// localFail is a failure decided by CallHarbor, not by a provider message.
func localFail(itemID, code string) realtime.Event {
	return realtime.Event{Kind: realtime.EventCallerTranscriptFailed, RawType: "callharbor.out_of_band", ItemID: itemID, ErrCode: code, OutOfBand: true}
}

func (o *oobState) pop() (realtime.Event, bool) {
	if len(o.fifo) == 0 {
		return realtime.Event{}, false
	}
	ev := o.fifo[0]
	o.fifo = o.fifo[1:]
	return ev, true
}

func (o *oobState) remember(itemID string) {
	if len(o.requestedList) >= maxOOBTracked {
		delete(o.requested, o.requestedList[0])
		o.requestedList = o.requestedList[1:]
	}
	o.requested[itemID] = true
	o.requestedList = append(o.requestedList, itemID)
}

func (o *oobState) retire(responseID string) {
	if responseID == "" {
		return
	}
	if len(o.retiredList) >= maxOOBTracked {
		delete(o.retired, o.retiredList[0])
		o.retiredList = o.retiredList[1:]
	}
	o.retired[responseID] = true
	o.retiredList = append(o.retiredList, responseID)
}

// finish removes a request from every table once it is terminal.
func (o *oobState) finish(req *oobRequest) {
	delete(o.pending, req.eventID)
	if req.responseID != "" {
		delete(o.byResponse, req.responseID)
		o.retire(req.responseID)
	}
}

// request decides what to do for a caller audio item. It queues any failure
// event and returns the response.create to send, if one is needed.
func (o *oobState) request(itemID string) ([]byte, error) {
	if o.requested[itemID] {
		return nil, nil
	}
	o.remember(itemID)
	switch {
	case !itemIDPattern.MatchString(itemID):
		o.fifo = append(o.fifo, localFail(itemID, "item_id_invalid"))
		return nil, nil
	case o.unsupported:
		o.fifo = append(o.fifo, localFail(itemID, "out_of_band_unsupported"))
		return nil, nil
	case len(o.pending) >= MaxPendingOutOfBand:
		o.fifo = append(o.fifo, localFail(itemID, "pending_limit"))
		return nil, nil
	}
	o.seq++
	eventID := fmt.Sprintf("%s%d", oobEventPrefix, o.seq)
	o.pending[eventID] = &oobRequest{itemID: itemID, eventID: eventID, seq: o.seq, started: o.now()}
	return json.Marshal(map[string]any{
		"type":     "response.create",
		"event_id": eventID,
		"response": map[string]any{
			"conversation":      "none",
			"output_modalities": []string{"text"},
			// A response uses the session's tools unless overridden. The
			// transcription must never call the report tool, so it gets none.
			"tools":             []any{},
			"tool_choice":       "none",
			"instructions":      oobPrompt,
			"max_output_tokens": oobMaxOutputTokens,
			"metadata":          map[string]string{oobPurposeKey: oobPurpose, oobItemKey: itemID},
			"input":             []map[string]string{{"type": "item_reference", "id": itemID}},
		},
	})
}

// expire fails requests older than OutOfBandTimeout, oldest first. It runs when
// Next processes a message, so no socket read is cancelled to implement a timer.
// A request is not final until its response.done completes, so a request that
// reaches the timeout always fails, even if its output_text.done already arrived.
func (o *oobState) expire() {
	now := o.now()
	var due []*oobRequest
	for _, req := range o.pending {
		if now.Sub(req.started) >= OutOfBandTimeout {
			due = append(due, req)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].seq < due[j].seq })
	for _, req := range due {
		o.finish(req)
		o.fifo = append(o.fifo, localFail(req.itemID, "timeout"))
	}
}

// providerCode bounds a provider error code before it is stored: at most 64
// bytes of [A-Za-z0-9_.-], every other byte replaced by '_'.
func providerCode(code string) string {
	if code == "" {
		return "unspecified"
	}
	b := []byte(code)
	if len(b) > 64 {
		b = b[:64]
	}
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '.', c == '-':
		default:
			b[i] = '_'
		}
	}
	return string(b)
}

// callerAudioItem reports whether a conversation item is a completed user
// message carrying input audio. Only such items are transcribed.
func callerAudioItem(raw []byte) (string, bool) {
	var it struct {
		Item struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Status  string `json:"status"`
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
			} `json:"content"`
		} `json:"item"`
	}
	if json.Unmarshal(raw, &it) != nil {
		return "", false
	}
	x := it.Item
	if x.Type != "message" || x.Role != "user" || x.Status != "completed" {
		return "", false
	}
	for _, p := range x.Content {
		if p.Type == "input_audio" {
			return x.ID, true
		}
	}
	return "", false
}

// handleOOB consumes a server message that belongs to the out-of-band protocol.
// It queues the events to deliver in o.fifo and returns the client messages to
// send and whether the message was consumed. An unconsumed message is an
// ordinary server event for ParseServerEvent.
func (o *oobState) handleOOB(typ string, raw []byte) (sends [][]byte, consumed bool, err error) {
	switch typ {
	case "conversation.item.added", "conversation.item.done":
		if id, ok := callerAudioItem(raw); ok {
			b, err := o.request(id)
			if err != nil {
				return nil, false, err
			}
			if b != nil {
				sends = append(sends, b)
			}
		}
		return sends, false, nil
	case "response.created":
		consumed := o.correlate(raw)
		return o.takeCancels(), consumed, nil
	case "error":
		consumed := o.rejected(raw)
		return o.takeCancels(), consumed, nil
	case "response.done":
		consumed := o.complete(raw)
		return o.takeCancels(), consumed, nil
	case "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.output_item.added", "response.output_item.done":
		// A function call inside an out-of-band response is never a task
		// report. Its events are consumed here, so they cannot reach the
		// engine as EventTaskReport, and the response is failed as non-text
		// when it completes.
		var m struct {
			ResponseID string `json:"response_id"`
		}
		if json.Unmarshal(raw, &m) != nil {
			return nil, false, nil //nolint:nilerr // intentional: an undecodable message is left unconsumed so ParseServerEvent rejects it as ErrProtocol
		}
		if o.retired[m.ResponseID] || o.byResponse[m.ResponseID] != nil {
			return nil, true, nil
		}
		return nil, false, nil
	case "response.output_text.delta", "response.output_text.done",
		"response.output_audio.delta", "response.output_audio_transcript.delta", "response.output_audio_transcript.done":
		var m struct {
			EventID      string `json:"event_id"`
			ResponseID   string `json:"response_id"`
			ItemID       string `json:"item_id"`
			OutputIndex  int    `json:"output_index"`
			ContentIndex int    `json:"content_index"`
			Delta        string `json:"delta"`
			Text         string `json:"text"`
			Transcript   string `json:"transcript"`
		}
		if json.Unmarshal(raw, &m) != nil {
			return nil, false, nil //nolint:nilerr // intentional: an undecodable message is left unconsumed so ParseServerEvent rejects it as ErrProtocol
		}
		if o.retired[m.ResponseID] {
			return nil, true, nil
		}
		req := o.byResponse[m.ResponseID]
		if req == nil {
			return nil, false, nil
		}
		o.textOrAudio(typ, req, m.EventID, oobPartKey{output: m.OutputIndex, content: m.ContentIndex}, m.Delta, m.Text)
		return o.takeCancels(), true, nil
	}
	return nil, false, nil
}

// takeCancels returns and clears the queued cancel messages.
func (o *oobState) takeCancels() [][]byte {
	out := o.cancel
	o.cancel = nil
	return out
}

// correlate handles response.created. The purpose echo and conversation_id
// decide what the response is. conversation_id is decoded as a raw value so a
// missing field is distinct from JSON null:
//
//   - echo and conversation_id null: the response was made with
//     conversation "none", as requested. It is bound to the oldest pending
//     request with no response id. With none pending, it is retired.
//   - echo and conversation_id non-null: the endpoint ignored conversation
//     "none". The request fails as conversation_not_none, the endpoint is
//     marked unsupported, and the response is retired.
//   - no echo and conversation_id missing: an ordinary response.
//
// A response retired here never reaches the call: its later events are dropped.
func (o *oobState) correlate(raw []byte) bool {
	var m struct {
		Response struct {
			ID             string          `json:"id"`
			ConversationID json.RawMessage `json:"conversation_id"`
			Metadata       map[string]any  `json:"metadata"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	id := m.Response.ID
	echoed := m.Response.Metadata != nil && m.Response.Metadata[oobPurposeKey] == oobPurpose
	convMissing := len(m.Response.ConversationID) == 0
	convNull := string(m.Response.ConversationID) == "null"
	// conversation_id set to a real id is the conversation's own response,
	// unless it echoes our purpose, which only an out-of-band request does.
	// A missing conversation_id is not evidence the endpoint ignored "none",
	// so it is treated like null, never like a conversation response.
	if !echoed && convMissing {
		return false
	}
	if !echoed && !convNull {
		return false
	}
	if o.retired[id] {
		return true
	}
	if !echoed {
		// conversation_id is null with no echo. Only an out-of-band request
		// can produce that, so it is bound to the oldest unbound request.
		// Without one, it is retired: its events must not reach the call.
		o.bindOldest(id)
		return true
	}
	if !convNull && !convMissing {
		// The endpoint did not honour conversation "none". Fail the item that
		// asked for it, latch the endpoint, and drop everything for this id.
		if req := o.oldestUnbound(); req != nil {
			req.responseID = id
			o.byResponse[id] = req
			ev := localFail(req.itemID, "conversation_not_none")
			ev.RawType = "response.created"
			o.fifo = append(o.fifo, ev)
			o.finish(req)
		}
		o.unsupported = true
		o.retire(id)
		return true
	}
	item, _ := m.Response.Metadata[oobItemKey].(string)
	for _, req := range o.pendingInOrder() {
		if req.itemID == item && req.responseID == "" {
			req.responseID = id
			o.byResponse[id] = req
			return true
		}
	}
	// The echo matches no pending request. It carries CallHarbor's purpose,
	// so it is retired and every event that follows is dropped.
	o.retire(id)
	return true
}

// pendingInOrder returns the pending requests, oldest first.
func (o *oobState) pendingInOrder() []*oobRequest {
	out := make([]*oobRequest, 0, len(o.pending))
	for _, req := range o.pending {
		out = append(out, req)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out
}

// oldestUnbound returns the oldest pending request with no response id yet.
func (o *oobState) oldestUnbound() *oobRequest {
	for _, req := range o.pendingInOrder() {
		if req.responseID == "" {
			return req
		}
	}
	return nil
}

// bindOldest binds a response id with no echo to the oldest unbound request,
// or retires it when none is waiting.
func (o *oobState) bindOldest(id string) {
	if req := o.oldestUnbound(); req != nil {
		req.responseID = id
		o.byResponse[id] = req
		return
	}
	o.retire(id)
}

// textOrAudio applies one event of a correlated out-of-band response. Audio
// and agent transcript events are dropped: the request asked for text only,
// so audio from the endpoint means it ignored the request, and the transcription
// is failed instead of being played into the call.
//
// Text is provisional until the response.done completes: deltas and the
// output_text.done text are forwarded as caller deltas, and only the completed
// response.done emits the final (see complete). A part whose text was not
// streamed by its deltas has the missing suffix forwarded here, so a later
// non-completion keeps that text. The forwarded text is never sent twice.
func (o *oobState) textOrAudio(typ string, req *oobRequest, eventID string, key oobPartKey, delta, text string) {
	ev := realtime.Event{RawType: typ, EventID: eventID, ItemID: req.itemID, ResponseID: req.responseID, OutOfBand: true}
	switch typ {
	case "response.output_text.delta":
		p, code := req.part(key)
		if code != "" {
			o.limit(typ, req, eventID, code)
			return
		}
		// The cap is checked before the delta is held or forwarded, so an
		// over-limit delta is never sent. A delta clears the part's done text,
		// so the part then holds only its streamed text plus this delta.
		partAfter := len(p.streamed) + len(delta)
		if req.heldBytes()-p.held()+partAfter > maxOOBText {
			o.limit(typ, req, eventID, "output_text_limit")
			return
		}
		p.streamed = append(p.streamed, delta...)
		p.done = nil
		ev.Kind, ev.Text = realtime.EventCallerTranscriptDelta, delta
		o.fifo = append(o.fifo, ev)
	case "response.output_text.done":
		// A repeated done for the same part replaces its text. The forwarded
		// text grows only by the part of text not yet streamed, so it is never
		// duplicated.
		p, code := req.part(key)
		if code != "" {
			o.limit(typ, req, eventID, code)
			return
		}
		// The prefix test compares in place, so a repeated done does not copy the
		// streamed bytes.
		forward := len(text) > len(p.streamed) && text[:len(p.streamed)] == string(p.streamed)
		// After this done the part holds max(streamed, done). A forwarded suffix
		// grows streamed to len(text), so the same measure covers both cases.
		partAfter := max(len(p.streamed), len(text))
		if req.heldBytes()-p.held()+partAfter > maxOOBText {
			o.limit(typ, req, eventID, "output_text_limit")
			return
		}
		p.done = &text
		if forward {
			suffix := text[len(p.streamed):]
			p.streamed = append(p.streamed, suffix...)
			ev.Kind, ev.Text = realtime.EventCallerTranscriptDelta, suffix
			o.fifo = append(o.fifo, ev)
		}
	case "response.output_audio.delta":
		// The endpoint ignored the text-only request. The item fails, the
		// endpoint is marked unsupported, and our own response is cancelled.
		// The cancel names this response id only, never the conversation.
		ev.Kind, ev.ErrCode = realtime.EventCallerTranscriptFailed, "modalities_ignored"
		o.fifo = append(o.fifo, ev)
		o.unsupported = true
		o.cancelSeq++
		o.cancel = append(o.cancel, cancelFor(fmt.Sprintf("%s%d", oobCancelPrefix, o.cancelSeq), req.responseID))
		o.finish(req)
	}
}

// limit fails a response that exceeds one of its bounds, output_parts_limit or
// output_text_limit. The text already streamed is kept by the recorder as partial
// text, the request finishes, and the response's later events are dropped. The
// over-limit delta or done is never forwarded.
func (o *oobState) limit(typ string, req *oobRequest, eventID, code string) {
	o.fifo = append(o.fifo, realtime.Event{Kind: realtime.EventCallerTranscriptFailed, RawType: typ, EventID: eventID,
		ItemID: req.itemID, ResponseID: req.responseID, ErrCode: code, OutOfBand: true})
	o.finish(req)
}

// part returns the text part at key, creating it. When the response already
// holds maxOOBParts parts and key is a new one, it returns a nil part and
// output_parts_limit.
func (req *oobRequest) part(key oobPartKey) (*oobPart, string) {
	if p, ok := req.parts[key]; ok {
		return p, ""
	}
	if len(req.parts) >= maxOOBParts {
		return nil, "output_parts_limit"
	}
	if req.parts == nil {
		req.parts = map[oobPartKey]*oobPart{}
	}
	p := &oobPart{}
	req.parts[key] = p
	return p, ""
}

// cancelFor is the cancel for one out-of-band response. It names the response
// id and nothing else, so it can never cancel the call's conversation. It
// carries its own event id, so an error about it is recognised and dropped if
// the response had already finished.
func cancelFor(eventID, responseID string) []byte {
	b, _ := json.Marshal(map[string]string{"type": "response.cancel", "event_id": eventID, "response_id": responseID})
	return b
}

// complete handles response.done for a correlated out-of-band response. It is
// never delivered as the agent's response.done.
//
// Only a completed response settles the caller text: it emits the one final,
// the text of its parts in order. Any other status fails the request, and the
// text streamed so far stays as partial caller text. A completed response with
// no text at all is a successful transcription with no speech: the prompt asks
// for no output when there is no speech, so it is an empty final, not a missing
// one. missing_text is reserved for a completed response whose output carries
// non-text content and no text part, where the text genuinely cannot be found.
func (o *oobState) complete(raw []byte) bool {
	var m struct {
		Response struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Output []struct {
				Type    string `json:"type"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"output"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	if o.retired[m.Response.ID] {
		return true
	}
	req := o.byResponse[m.Response.ID]
	if req == nil {
		// Not correlated. It is still CallHarbor's response when it carries
		// the purpose, and its done must not surface as the agent's done.
		var meta struct {
			Response struct {
				Metadata map[string]any `json:"metadata"`
			} `json:"response"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.Response.Metadata[oobPurposeKey] == oobPurpose {
			o.retire(m.Response.ID)
			return true
		}
		return false
	}
	base := realtime.Event{RawType: "response.done", ItemID: req.itemID, ResponseID: req.responseID, OutOfBand: true}
	switch m.Response.Status {
	case "completed":
		// The output text is computed once: it is the final when no output_text.done
		// arrived, and it is measured against the cap in that case.
		outText, hasOutputText := outputText(m.Response.Output)
		text, ok := req.finalText(outText, hasOutputText)
		switch {
		case !req.hasDone() && !hasOutputText && outputHasNonText(m.Response.Output):
			// The response's own output is non-text (a function call or any
			// other non-message item) and has no text part. Streamed deltas
			// cannot turn that into a final: the request fails missing_text,
			// as it did before deltas were forwarded.
			base.Kind, base.ErrCode = realtime.EventCallerTranscriptFailed, "missing_text"
		case !req.hasDone() && hasOutputText && len(outText) > maxOOBText:
			// The response.done output text is the final, and it is over the
			// cap. Its text was not measured as deltas, so the cap applies
			// here. The streamed text is kept as partial text.
			base.Kind, base.ErrCode = realtime.EventCallerTranscriptFailed, "output_text_limit"
		case ok:
			base.Kind, base.Text = realtime.EventCallerTranscriptFinal, text
		case outputHasNonText(m.Response.Output):
			// A function call or any other non-message output item
			// is not text, so the request fails rather than reading
			// as an empty transcription.
			base.Kind, base.ErrCode = realtime.EventCallerTranscriptFailed, "missing_text"
		default:
			// Completed, no text and no other output: nothing was said.
			base.Kind, base.Text = realtime.EventCallerTranscriptFinal, ""
		}
		o.fifo = append(o.fifo, base)
	case "cancelled", "failed", "incomplete":
		base.Kind, base.ErrCode = realtime.EventCallerTranscriptFailed, "response_"+m.Response.Status
		o.fifo = append(o.fifo, base)
	default:
		base.Kind, base.ErrCode = realtime.EventCallerTranscriptFailed, "response_"+providerCode(m.Response.Status)
		o.fifo = append(o.fifo, base)
	}
	o.finish(req)
	return true
}

// outputHasNonText reports whether the response output carries any item that is
// not a message, such as a function call, or any content part other than text.
func outputHasNonText(out []struct {
	Type    string `json:"type"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}) bool {
	for _, item := range out {
		if item.Type != "message" {
			return true
		}
		for _, p := range item.Content {
			if p.Type != "text" && p.Type != "output_text" {
				return true
			}
		}
	}
	return false
}

// outputText returns the text of every text part of the response output, in
// order, joined by plain concatenation. Only "text" and "output_text" parts
// count, never audio transcripts. It is the fallback when no output_text.done
// part was streamed.
func outputText(out []struct {
	Type    string `json:"type"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}) (string, bool) {
	var b strings.Builder
	found := false
	for _, item := range out {
		for _, p := range item.Content {
			if (p.Type == "text" || p.Type == "output_text") && p.Text != "" {
				b.WriteString(p.Text)
				found = true
			}
		}
	}
	return b.String(), found
}

// rejected handles an error that belongs to an out-of-band request.
//
// An error whose error.event_id names a pending request is that request's
// rejection. An error with no event_id is attributed only in the narrow case
// that cannot be a call error by mistake: exactly one request is pending, it
// has no response id yet, and error.param is empty or names a response field.
// Any other error with no event_id is an ordinary call error and returns false.
//
// A rejection fails that item. The endpoint is marked unsupported only for an
// invalid_request_error; a rate limit or server error fails the item alone.
func (o *oobState) rejected(raw []byte) bool {
	var m struct {
		Error struct {
			Type    string `json:"type"`
			Code    string `json:"code"`
			Param   string `json:"param"`
			EventID string `json:"event_id"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	if strings.HasPrefix(m.Error.EventID, oobEventPrefix) {
		// An error about one of our own events is never a call error. A
		// cancel or request that already finished drops out here.
		req := o.pending[m.Error.EventID]
		if req == nil {
			return true
		}
		o.fifo = append(o.fifo, localFail(req.itemID, "out_of_band_rejected:"+providerCode(m.Error.Code)))
		o.finish(req)
		if m.Error.Type == "invalid_request_error" {
			o.unsupported = true
		}
		return true
	}
	if m.Error.EventID != "" || len(o.pending) != 1 {
		return false
	}
	// Heuristic attribution: no event id to match, so the item fails but the
	// endpoint is never latched on this path.
	for _, p := range o.pending {
		if p.responseID == "" && (m.Error.Param == "" || strings.HasPrefix(m.Error.Param, "response")) {
			o.fifo = append(o.fifo, localFail(p.itemID, "out_of_band_rejected:"+providerCode(m.Error.Code)))
			o.finish(p)
			return true
		}
	}
	return false
}
