package responses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/cloudwego/eino/schema"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/openai/openai-go/v3/responses"
)

// responsesStream turns Responses events into message chunks: text and
// refusals into Content, summaries and reasoning text into
// ReasoningContent, function calls into ToolCalls indexed by their order
// in the reply. Each piece of text reaches the chunks once, whether it
// came as deltas, in a done event or only in the final response. Two
// segments of one field are joined by a blank line, in output order: a
// segment that starts while an earlier item's is still open waits for it.
type responsesStream struct {
	emit func(*schema.Message)
	// searching: the request attached the web search, so its calls are
	// expected output; elsewhere they are output nobody asked for.
	searching bool
	// byIndex holds the items by output_index (ordered sorts them); byID
	// finds an item by its id for an event that names no index.
	byIndex map[int64]*streamItem
	byID    map[string]int64
	calls   int
	fields  [2]fieldState
	reqID   string
	idSent  bool
	// broken is a contradiction in the stream (arguments that changed after
	// they were delivered): the reply fails rather than run the wrong call.
	broken error
	search responsesSearch
	// refused and answered: the reply's text included a refusal, and
	// answer text, as streamed (the settled items say the same).
	refused, answered bool
	terminalSent      bool
}

// The two text fields chunks carry.
const (
	fieldContent = iota
	fieldReasoning
)

type fieldState struct {
	open    *streamItem
	lastSeg string
	any     bool
}

// streamItem is one output item as it streams.
type streamItem struct {
	index int64
	item  responsesItem
	// parts are the item's text segments by key, in the order first seen.
	parts  map[string]*streamPart
	keys   []string
	call   int
	callID string
	name   string
	args   strings.Builder
	done   bool
	known  bool
	warned bool
	// settled: the item's final form was read, from its done event or the
	// final output, so the skeleton holds all of it.
	settled      bool
	incomplete   bool
	corrupt      bool
	argsDone     bool
	seenItemDone bool
}

// streamPart is one text segment: what reached the chunks (sent) and what
// waits for an earlier item (pending), kept in builders so a long reply
// is not copied whole on every delta.
type streamPart struct {
	field   int
	sent    strings.Builder
	pending strings.Builder
}

func newResponsesStream(emit func(*schema.Message), searching bool) *responsesStream {
	return &responsesStream{emit: emit, searching: searching, byIndex: map[int64]*streamItem{}, byID: map[string]int64{}}
}

// handle applies one event. It returns end when the reply is over and an
// error for an event that ends the call (or a broken stream).
func (s *responsesStream) handle(data []byte) (end bool, err error) {
	var ev responses.ResponseStreamEventUnion
	data, badUTF8, skip, err := codec.StreamEvent("responses", data, &ev)
	if skip || err != nil {
		return false, err
	}
	at := s.index(ev)
	markBad := func() {
		if !badUTF8 {
			return
		}
		if it := s.byIndex[at]; it != nil {
			if it.item.Type == itemFunctionCall || strings.HasPrefix(ev.Type, "response.function_call") {
				it.corrupt = true
				it.settled = false
			} else if it.item.Type == itemReasoning {
				it.item.Encrypted = ""
				it.corrupt = true
				it.settled = false
			}
		}
	}
	if ev.Type != "error" && ev.Type == "" && codec.ErrorShape(data) {
		code, message := responsesErrorShape(data)
		s.release()
		return true, upstreamError("responses stream error", code, message)
	}
	switch ev.Type {
	case "response.created", "response.in_progress":
		if s.reqID == "" {
			s.reqID = ev.Response.ID
		}
		if err := s.usageSnapshot(ev.Response); err != nil {
			return true, err
		}
	case "response.output_item.added":
		s.added(at, ev.Item)
		markBad()
	case "response.output_text.delta":
		s.answered = s.answered || ev.Delta != ""
		s.text(at, fieldContent, fmt.Sprint("c", ev.ContentIndex), ev.Delta)
	case "response.refusal.delta":
		s.refused = true
		s.text(at, fieldContent, fmt.Sprint("c", ev.ContentIndex), ev.Delta)
	case "response.reasoning_summary_text.delta":
		s.text(at, fieldReasoning, fmt.Sprint("s", ev.SummaryIndex), ev.Delta)
	case "response.output_text.done":
		s.final(at, fieldContent, fmt.Sprint("c", ev.ContentIndex), ev.Text)
	case "response.refusal.done":
		s.refused = true
		s.final(at, fieldContent, fmt.Sprint("c", ev.ContentIndex), ev.Refusal)
	case "response.reasoning_summary_text.done":
		s.final(at, fieldReasoning, fmt.Sprint("s", ev.SummaryIndex), ev.Text)
	case "response.function_call_arguments.delta":
		s.argsDelta(at, ev.Delta)
		markBad()
	case "response.function_call_arguments.done":
		s.argsFinal(at, ev.Arguments)
		markBad()
	case "response.output_item.done":
		s.itemDone(at, ev.Item)
		markBad()
	case "response.completed", "response.incomplete", "response.failed":
		if badUTF8 {
			for i, u := range ev.Response.Output {
				if u.Type == itemFunctionCall || u.Type == itemReasoning {
					idx := int64(i)
					if known, ok := s.byID[u.ID]; u.ID != "" && ok {
						idx = known
					}
					it := s.item(idx)
					if u.Type == itemReasoning {
						it.item.Encrypted = ""
					}
					it.corrupt = true
					it.settled = false
				}
			}
		}
		return true, s.terminal(ev.Response, strings.TrimPrefix(ev.Type, "response."))
	case "error":
		code, message := ev.Code, ev.Message
		if code == "" && message == "" {
			code, message = responsesErrorShape(data)
		}
		s.release()
		return true, upstreamError("responses stream error", code, message)
	}
	if s.broken != nil {
		return true, s.broken
	}
	return false, nil
}

// index is the output index an event names; an event that names none but
// names its item goes to that item.
func (s *responsesStream) index(ev responses.ResponseStreamEventUnion) int64 {
	if !ev.JSON.OutputIndex.Valid() && ev.ItemID != "" {
		if at, ok := s.byID[ev.ItemID]; ok {
			return at
		}
	}
	return ev.OutputIndex
}

// responsesErrorShape extracts (code, message) from a top-level "error" field,
// whether it is an object {"code": ..., "message": ...} or a bare string.
func responsesErrorShape(data []byte) (string, string) {
	raw := bytes.TrimSpace(codec.TopField(data, "error"))
	if len(raw) == 0 {
		return "", ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return "", s
		}
		return "", ""
	}
	var e struct {
		Code    string `json:"code"`
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		if m, ok := codec.ErrorMessage(data); ok {
			return "", m
		}
		return "", ""
	}
	code := e.Code
	if code == "" {
		code = e.Type
	}
	msg := e.Message
	if msg == "" {
		if m, ok := codec.ErrorMessage(data); ok {
			msg = m
		}
	}
	return code, msg
}

// usageSnapshot delivers the usage an in-progress response already
// reports, so a reply that fails later still settles what it billed.
func (s *responsesStream) usageSnapshot(r responses.Response) error {
	if !r.JSON.Usage.Valid() {
		return nil
	}
	u, err := responsesUsage(r.Usage)
	if err != nil || u.TotalTokens == 0 && u.PromptTokens == 0 && u.CompletionTokens == 0 {
		return err
	}
	s.send(&schema.Message{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{Usage: u}})
	return nil
}

// release delivers every text still waiting, in output order, for a reply
// that ends before its items do.
func (s *responsesStream) release() {
	for _, it := range s.byIndex {
		it.done = true
	}
	s.flush()
}

// item is the item at index, created on first sight.
func (s *responsesStream) item(index int64) *streamItem {
	it, ok := s.byIndex[index]
	if !ok {
		it = &streamItem{index: index, parts: map[string]*streamPart{}, call: -1}
		s.byIndex[index] = it
	}
	return it
}

func (s *responsesStream) added(index int64, u responses.ResponseOutputItemUnion) {
	it := s.item(index)
	it.item.Type, it.item.ID = u.Type, u.ID
	if u.ID != "" {
		s.byID[u.ID] = index
	}
	switch {
	case u.Type == itemMessage:
		it.known, it.item.Phase = true, string(u.Phase)
	case u.Type == itemReasoning:
		it.known = true
	case u.Type == itemFunctionCall:
		it.known, it.callID, it.name = true, u.CallID, u.Name
		if strings.ContainsRune(u.CallID+u.Name, 0) {
			it.corrupt = true
		}
		s.startCall(it)
	case u.Type == itemWebSearch && s.searching:
	default:
		it.warned = true
		slog.Warn("protocol: responses output item of an unrequested type is ignored", "type", u.Type)
	}
}

// startCall gives a function call its index among the reply's calls and
// announces it with its id and name.
func (s *responsesStream) startCall(it *streamItem) {
	if it.call >= 0 {
		return
	}
	it.call = s.calls
	call := it.call
	it.item.Call = &call
	s.calls++
	s.send(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &it.call, ID: it.callID,
		Type: "function", Function: schema.FunctionCall{Name: it.name}}}})
}

func (s *responsesStream) argsDelta(index int64, delta string) {
	it := s.item(index)
	if it.call < 0 || delta == "" {
		return
	}
	if strings.ContainsRune(delta, 0) {
		it.corrupt = true
	}
	it.args.WriteString(delta)
	s.sendArgs(it, delta)
}

// argsFinal delivers what the deltas did not of the full arguments; full
// arguments that contradict what was delivered break the reply.
func (s *responsesStream) argsFinal(index int64, full string) {
	it := s.item(index)
	if it.call < 0 {
		return
	}
	if strings.ContainsRune(full, 0) {
		it.corrupt = true
	}
	rest, ok := strings.CutPrefix(full, it.args.String())
	if !ok {
		s.broken = fmt.Errorf("protocol: arguments of call %q changed after they were streamed", it.callID)
		return
	}
	if rest != "" {
		it.args.WriteString(rest)
		s.sendArgs(it, rest)
	}
	it.argsDone = true
}

func (s *responsesStream) sendArgs(it *streamItem, part string) {
	s.send(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &it.call, Type: "function",
		Function: schema.FunctionCall{Arguments: part}}}})
}

// text takes a delta of the segment key of the item at index.
func (s *responsesStream) text(index int64, field int, key, delta string) {
	it := s.item(index)
	p := it.part(field, key)
	if delta == "" {
		return
	}
	p.pending.WriteString(delta)
	s.flush()
}

// final takes a segment's full text and keeps what has not been seen yet.
func (s *responsesStream) final(index int64, field int, key, full string) {
	it := s.item(index)
	p := it.part(field, key)
	if rest, ok := strings.CutPrefix(full, p.sent.String()+p.pending.String()); ok {
		p.pending.WriteString(rest)
	}
	s.flush()
}

func (it *streamItem) part(field int, key string) *streamPart {
	p, ok := it.parts[key]
	if !ok {
		p = &streamPart{field: field}
		it.parts[key] = p
		it.keys = append(it.keys, key)
	}
	return p
}

// flush delivers pending text in output order: per field, an open item's
// segments go out as they come, and a later item's wait until the open one
// is done.
func (s *responsesStream) flush() {
	for _, it := range s.ordered() {
		for _, key := range it.keys {
			p := it.parts[key]
			if p.pending.Len() == 0 {
				continue
			}
			f := &s.fields[p.field]
			if f.open != nil && f.open != it && !f.open.done || s.earlierOpen(it, p.field) {
				continue
			}
			f.open = it
			seg := fmt.Sprint(it.index, "/", key)
			text := p.pending.String()
			if f.any && f.lastSeg != seg {
				text = "\n\n" + text
			}
			f.any, f.lastSeg = true, seg
			p.sent.WriteString(p.pending.String())
			p.pending.Reset()
			m := &schema.Message{Role: schema.Assistant}
			if p.field == fieldContent {
				m.Content = text
			} else {
				m.ReasoningContent = text
			}
			s.send(m)
		}
	}
}

// earlierOpen reports whether an item before it in output order may still
// add text to field: one not done whose type says it writes that field,
// or whose type is not known yet.
func (s *responsesStream) earlierOpen(it *streamItem, field int) bool {
	for _, prev := range s.byIndex {
		if prev.index >= it.index || prev.done {
			continue
		}
		switch prev.item.Type {
		case "":
			return true
		case itemMessage:
			if field == fieldContent {
				return true
			}
		case itemReasoning:
			if field == fieldReasoning {
				return true
			}
		}
	}
	return false
}

func (s *responsesStream) send(m *schema.Message) {
	if !s.idSent && s.reqID != "" {
		s.idSent = true
		if m.Extra == nil {
			m.Extra = map[string]any{}
		}
		m.Extra[codec.ExtraRequestID] = s.reqID
	}
	s.emit(m)
}

// upstreamError is a failure the upstream reported with a 2xx head; its
// code stays in the text, which is what the failure classification reads.
func upstreamError(what, code, message string) error {
	if code == "" {
		code = "unknown_error"
	}
	return fmt.Errorf("protocol: %s: %s: %s", what, code, message)
}
