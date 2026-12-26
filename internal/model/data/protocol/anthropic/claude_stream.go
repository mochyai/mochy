package anthropic

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// claudeStream turns Messages API events into message chunks: text into
// Content, thinking into ReasoningContent (two blocks' text joined by a
// blank line), tool_use blocks into ToolCalls indexed by their order in
// the reply. Text and arguments go out as they arrive. The reply is whole
// at the first stop reason, which carries the finish reason and, once,
// what its thinking needs to go back (claudeReplay); reading goes on to
// the stream's end, for later usage or an error.
type claudeStream struct {
	emit func(*schema.Message)
	// searching: the request attached the web search, so its blocks are
	// expected output; elsewhere they are output nobody asked for.
	searching bool
	reqID     string
	prefix    string
	blocks    map[int64]*claudeBlockState
	calls     int
	// shown: ReasoningContent has text, so the next block's starts with a
	// blank line.
	shown bool
	// lost: something of the reply did not reach its blocks as it came
	// (a block or delta skipped, a block overwritten, citations, bytes that
	// history replaces), so its thinking cannot go back unchanged.
	lost bool
	// thought: a thinking or redacted thinking block started, even one a
	// later start replaced, so a reply that lost it is still known to
	// have thought.
	thought bool
	settled bool
	refused bool
	search  []claudeSearchResult
}

// claudeBlockState is one block as it streams, by its index.
type claudeBlockState struct {
	kind string
	text strings.Builder
	sig  strings.Builder
	data string
	id   string
	name string
	args strings.Builder
	// call is a tool_use block's live stream index among the reply's calls, -1
	// for other blocks; sent reports arguments already delivered.
	call        int
	sent        bool
	closed      bool
	corrupt     bool
	lost        bool
	sawEmptyObj bool
}

func newClaudeStream(emit func(*schema.Message), searching bool, reqID string) *claudeStream {
	return &claudeStream{emit: emit, searching: searching, reqID: reqID, blocks: map[int64]*claudeBlockState{}}
}

func (s *claudeStream) whole() bool { return s.settled }

// handle applies one event. It returns end at the stream's stop and an
// error for an event that ends the call.
func (s *claudeStream) handle(data []byte) (end bool, err error) {
	// Attribute invalid UTF-8 replacement after unmarshaling so Remnant-only
	// corruption does not taint a clean Keep prefix, while inline/block tool
	// corruption and whole-reply thinking replay loss are both caught.
	var ev anthropic.MessageStreamEventUnion
	data, badUTF8, skip, err := codec.StreamEvent("claude", data, &ev)
	if skip || err != nil {
		if badUTF8 {
			s.lost = true
		}
		return false, err
	}
	if s.settled {
		// The reply is whole; only its usage, an error and the stop follow.
		switch ev.Type {
		case "message_start":
			return false, s.startUsage(ev.Message)
		case "content_block_start", "content_block_delta":
			return false, nil
		}
	}
	switch ev.Type {
	case "message_start":
		return false, s.start(ev.Message, badUTF8)
	case "content_block_start":
		s.open(ev.Index, startBlock(ev.ContentBlock), false)
		if badUTF8 {
			if st := s.blocks[ev.Index]; st != nil {
				st.lost = true
				if st.kind == claudeKindToolUse {
					st.corrupt = true
				}
			} else {
				s.lost = true
			}
		}
	case "content_block_delta":
		s.delta(ev.Index, ev.Delta)
		if badUTF8 {
			if st := s.blocks[ev.Index]; st != nil {
				st.lost = true
				if st.kind == claudeKindToolUse || ev.Delta.Type == "input_json_delta" {
					st.corrupt = true
				}
			} else {
				s.lost = true
			}
		}
	case "content_block_stop":
		if st := s.blocks[ev.Index]; st != nil {
			st.closed = true
		}
		if badUTF8 {
			s.lost = true
		}
	case "message_delta":
		if badUTF8 {
			s.lost = true
		}
		return false, s.messageDelta(ev)
	case "message_stop":
		// A stop before the stop reason is read past: the reply's end is
		// its stop reason, and a clean end of the stream without one is an
		// interruption (pumpEvents).
		return s.settled, nil
	case "error":
		return true, s.streamError(data)
	case "":
		if codec.ErrorShape(data) {
			return true, s.streamError(data)
		}
	default:
		if badUTF8 {
			s.lost = true
		}
	}
	return false, nil
}

// streamError is the stream's error event, its data whole: the failure
// classes read the error's type and message from it, as they read the
// SDK's error before.
func (s *claudeStream) streamError(data []byte) error {
	if s.reqID != "" {
		return fmt.Errorf("protocol: claude stream error (request-id %s): %s", s.reqID, bytes.TrimSpace(data))
	}
	return fmt.Errorf("protocol: claude stream error: %s", bytes.TrimSpace(data))
}

// start applies message_start: its usage, the blocks it already holds
// (each whole, at indexes from 0), and a stop reason when it is the whole
// reply.
func (s *claudeStream) start(m anthropic.Message, badUTF8 bool) error {
	if err := s.startUsage(m); err != nil {
		return err
	}
	if badUTF8 {
		s.lost = true
	}
	for i, b := range m.Content {
		s.open(int64(i), messageBlock(b), true)
		if badUTF8 {
			if st := s.blocks[int64(i)]; st != nil {
				st.lost = true
				if st.kind == claudeKindToolUse {
					st.corrupt = true
				}
			}
		}
	}
	if m.StopReason != "" {
		s.settle(&schema.Message{Role: schema.Assistant}, string(m.StopReason))
	}
	return nil
}

// startUsage sends message_start's usage, when it reports one.
func (s *claudeStream) startUsage(m anthropic.Message) error {
	if m.JSON.Usage.Valid() {
		u, err := claudeUsage(m.Usage.JSON.InputTokens.Raw(), m.Usage.JSON.CacheReadInputTokens.Raw(),
			m.Usage.JSON.CacheCreationInputTokens.Raw(), m.Usage.JSON.OutputTokens.Raw(),
			m.Usage.OutputTokensDetails.JSON.ThinkingTokens.Raw())
		if err != nil {
			return err
		}
		s.emit(&schema.Message{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{Usage: u}})
	}
	return nil
}

// messageDelta applies message_delta: its usage, and the first stop
// reason, which settles the reply.
func (s *claudeStream) messageDelta(ev anthropic.MessageStreamEventUnion) error {
	out := &schema.Message{Role: schema.Assistant}
	if ev.JSON.Usage.Valid() {
		u := ev.Usage
		usage, err := claudeUsage(u.JSON.InputTokens.Raw(), u.JSON.CacheReadInputTokens.Raw(),
			u.JSON.CacheCreationInputTokens.Raw(), u.JSON.OutputTokens.Raw(),
			u.OutputTokensDetails.JSON.ThinkingTokens.Raw())
		if err != nil {
			return err
		}
		out.ResponseMeta = &schema.ResponseMeta{Usage: usage}
	}
	if stop := string(ev.Delta.StopReason); stop != "" && !s.settled {
		s.settle(out, stop)
		return nil
	}
	if out.ResponseMeta != nil {
		s.emit(out)
	}
	return nil
}

// settle sends the reply's finish reason with what its thinking and its
// searches leave, once.
func (s *claudeStream) settle(out *schema.Message, stop string) {
	s.settled = true
	if domain.ClassifyFinish(stop) == domain.FinishStoppedEarly {
		s.refused = true
	}
	if out.ResponseMeta == nil {
		out.ResponseMeta = &schema.ResponseMeta{}
	}
	out.ResponseMeta.FinishReason = stop
	if extra := claudeReplay(s.blocks, s.lost, s.thought, s.prefix); extra != nil {
		out.Extra = extra
	}
	if s.searching {
		if out.Extra == nil {
			out.Extra = map[string]any{}
		}
		out.Extra[claudeSearchKey] = s.search
	}
	if domain.ClassifyFinish(stop).CutAtLength() && !s.refused {
		if sp := s.buildSplit(true, stop); sp != nil {
			if out.Extra == nil {
				out.Extra = map[string]any{}
			}
			out.Extra[app.StreamSplitKey] = sp
		}
	}
	s.emit(out)
}

func (s *claudeStream) onAbort() bool {
	if s.refused {
		return true
	}
	if s.settled {
		return false
	}
	if sp := s.buildSplit(false, ""); sp != nil {
		s.emit(codec.SplitOnlyFrame(sp))
	}
	return false
}

// claudeStartBlock is a block as it starts, from content_block_start or
// from message_start's content.
type claudeStartBlock struct {
	typ, text, thinking, signature, data, id, name string
	input                                          json.RawMessage
	citations                                      bool
	search                                         *claudeSearchResult
}

func startBlock(u anthropic.ContentBlockStartEventContentBlockUnion) claudeStartBlock {
	b := claudeStartBlock{typ: u.Type, text: u.Text, thinking: u.Thinking, signature: u.Signature, data: u.Data,
		id: u.ID, name: u.Name, citations: len(u.Citations) > 0}
	switch u.Type {
	case claudeKindToolUse:
		b.input = u.AsToolUse().Input
	case "web_search_tool_result":
		r := claudeSearchOf(u.AsWebSearchToolResult().Content)
		b.search = &r
	}
	return b
}

func messageBlock(u anthropic.ContentBlockUnion) claudeStartBlock {
	b := claudeStartBlock{typ: u.Type, text: u.Text, thinking: u.Thinking, signature: u.Signature, data: u.Data,
		id: u.ID, name: u.Name, input: u.Input, citations: len(u.Citations) > 0}
	if u.Type == "web_search_tool_result" {
		r := claudeSearchOf(u.Content)
		b.search = &r
	}
	return b
}

// open starts the block at index. A second start at one index replaces
// the first, as before; the reply then lost a block it showed.
func (s *claudeStream) open(index int64, b claudeStartBlock, closed bool) {
	prev, replaced := s.blocks[index]
	if replaced {
		s.lost = true
	}
	st := &claudeBlockState{kind: b.typ, call: -1, closed: closed, lost: replaced}
	if replaced && (prev.kind == claudeKindToolUse || b.typ == claudeKindToolUse) {
		st.corrupt = true
	}
	s.blocks[index] = st
	switch b.typ {
	case claudeKindText:
		if b.citations {
			s.lost, st.lost = true, true
		}
		s.text(st, b.text)
	case claudeKindThinking:
		s.thought = true
		s.thinking(st, b.thinking)
		st.sig.WriteString(b.signature)
	case claudeKindRedacted:
		s.thought = true
		st.data = b.data
	case claudeKindToolUse:
		st.call = s.calls
		s.calls++
		st.id, st.name = b.id, b.name
		if strings.ContainsRune(b.id+b.name, 0) {
			s.lost, st.lost, st.corrupt = true, true, true
		}
		idx := st.call
		s.emit(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &idx, ID: b.id,
			Function: schema.FunctionCall{Name: b.name}}}})
		if in := string(b.input); in != "null" {
			if strings.TrimSpace(in) == "{}" {
				st.sawEmptyObj = true
			}
			s.args(st, in)
		}
	case "server_tool_use":
		if s.searching && b.name == "web_search" {
			st.kind = claudeKindServer
			return
		}
		s.ignore(st, b.typ)
	case "web_search_tool_result":
		if s.searching && b.search != nil {
			st.kind = claudeKindServer
			s.search = append(s.search, *b.search)
			return
		}
		s.ignore(st, b.typ)
	default:
		s.ignore(st, b.typ)
	}
}

// ignore skips a block nobody asked for, with all its deltas.
func (s *claudeStream) ignore(st *claudeBlockState, typ string) {
	st.kind, s.lost = claudeKindIgnored, true
	slog.Warn("protocol: claude reply block of an unrequested type is ignored", "type", typ)
}

// delta applies a block's delta. A delta before its block's start opens
// the block it implies, as the old client took it; arguments for no known
// call, or a delta of another block's kind, are skipped.
func (s *claudeStream) delta(index int64, d anthropic.MessageStreamEventUnionDelta) {
	st, ok := s.blocks[index]
	if !ok {
		kind := claudeDeltaKind(d.Type)
		if kind == "" || kind == claudeKindToolUse {
			s.lost = true
			slog.Warn("protocol: claude delta for a block that never started is ignored", "type", d.Type)
			return
		}
		st = &claudeBlockState{kind: kind, call: -1}
		s.blocks[index] = st
		s.thought = s.thought || kind == claudeKindThinking
	}
	if st.kind == claudeKindIgnored || st.kind == claudeKindServer {
		return
	}
	want := claudeDeltaKind(d.Type)
	switch {
	case d.Type == "citations_delta":
		s.lost, st.lost = true, true
		if st.kind == claudeKindToolUse {
			st.corrupt = true
		}
		return
	case want == "":
		// A delta the reply cannot keep changes what its blocks were.
		s.lost, st.lost = true, true
		if st.kind == claudeKindToolUse {
			st.corrupt = true
		}
		slog.Warn("protocol: claude delta of an unknown type is ignored", "type", d.Type)
		return
	case want != st.kind:
		s.lost, st.lost = true, true
		if st.kind == claudeKindToolUse || d.Type == "input_json_delta" {
			st.corrupt = true
		}
		slog.Warn("protocol: claude delta of another block's kind is ignored", "type", d.Type, "block", st.kind)
		return
	}
	switch d.Type {
	case "text_delta":
		s.text(st, d.Text)
	case "thinking_delta":
		s.thinking(st, d.Thinking)
	case "signature_delta":
		st.sig.WriteString(d.Signature)
	case "input_json_delta":
		s.args(st, d.PartialJSON)
	}
}

// claudeDeltaKind is the kind of block a delta belongs to, "" for one
// that carries nothing the reply keeps.
func claudeDeltaKind(typ string) string {
	switch typ {
	case "text_delta":
		return claudeKindText
	case "thinking_delta", "signature_delta":
		return claudeKindThinking
	case "input_json_delta":
		return claudeKindToolUse
	}
	return ""
}

func (s *claudeStream) text(st *claudeBlockState, t string) {
	if t == "" {
		return
	}
	st.text.WriteString(t)
	s.emit(&schema.Message{Role: schema.Assistant, Content: t})
}

// thinking sends a thinking block's text, a blank line before a block
// that follows earlier thinking.
func (s *claudeStream) thinking(st *claudeBlockState, t string) {
	if t == "" {
		return
	}
	shown := t
	if st.text.Len() == 0 && s.shown {
		shown = "\n\n" + t
	}
	st.text.WriteString(t)
	s.shown = true
	s.emit(&schema.Message{Role: schema.Assistant, ReasoningContent: shown})
}

// args sends a call's arguments. A call without parameters may repeat an
// empty object as its whole arguments, which joined would not parse: one
// before any other piece is dropped (an object inside the arguments is
// kept).
func (s *claudeStream) args(st *claudeBlockState, a string) {
	if a == "" {
		return
	}
	if a == "{}" && !st.sent {
		st.sawEmptyObj = true
		return
	}
	// History stores arguments with NUL replaced, which would change what
	// a later thinking block was signed after.
	if strings.ContainsRune(a, 0) {
		s.lost, st.lost, st.corrupt = true, true, true
	}
	st.sent = true
	st.args.WriteString(a)
	idx := st.call
	s.emit(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &idx,
		Function: schema.FunctionCall{Arguments: a}}}})
}

// claudeUsage is a usage snapshot from its counts as raw JSON: input,
// cache reads, cache writes, output, thinking. The prompt counts all three
// inputs.
func claudeUsage(rawIn, rawRead, rawWrite, rawOut, rawThink string) (*schema.TokenUsage, error) {
	var c codec.UsageCounts
	i, r, w := c.Count(rawIn), c.Count(rawRead), c.Count(rawWrite)
	o := c.Count(rawOut)
	prompt := c.Sum(i, r, w)
	u := &schema.TokenUsage{
		PromptTokens:            prompt,
		PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: r, CacheWriteTokens: w},
		CompletionTokens:        o,
		TotalTokens:             c.Sum(prompt, o),
		CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: c.Count(rawThink)},
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	return u, nil
}
