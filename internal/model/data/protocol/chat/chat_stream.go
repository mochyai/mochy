package chat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/cloudwego/eino/schema"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/respjson"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// chatPiece is what the row reads from one stream chunk or a whole reply:
// its fields as raw JSON where their shape is checked here, the rest as
// the SDK decoded them. Both entries fill it, and one set of rules reads
// it (readChatPiece); a whole reply's annotations are kept for a search.
type chatPiece struct {
	content, refusal, reasoning string
	calls                       []schema.ToolCall
	images, details             string
	finish, id                  string
	usage                       *openai.CompletionUsage
	annotations                 string
}

// chatStream turns Chat Completions chunks into message chunks: text and
// refusals into Content, reasoning text into ReasoningContent, tool call
// pieces as they come (the stream's concatenation joins a call's pieces by
// their index), images as output parts, and the usage on its own chunk.
// Every chunk is read to the end of the stream: an upstream may send
// content after its finish reason. The finish reason, the response id and
// OpenRouter's reasoning details go once, on the last chunk.
type chatStream struct {
	emit    func(*schema.Message)
	dialect chatDialect
	finish  string
	id      string
	details []json.RawMessage
	// lost: some data of the reply was replaced, as invalid UTF-8 or NUL
	// that history cannot store, so its reasoning details, which the
	// upstream signed, are not kept to be sent back.
	lost           bool
	filtered       bool
	filteredReason string
	settled        bool
	split          chatSplitState
}

// handle applies one event: [DONE] ends the reply; anything else is a
// chunk.
func (s *chatStream) handle(data []byte) (end bool, err error) {
	if string(bytes.TrimSpace(data)) == "[DONE]" {
		if !s.filtered && s.finish == "" && len(s.split.calls) > 0 && !s.split.allCallsCompleteAndContiguous() {
			s.settled = true
			if sp := s.split.buildSplit(s.id, true, ""); sp != nil {
				s.emit(codec.SplitOnlyFrame(sp))
			}
			return true, errors.New("protocol: chat stream ended before finish_reason with incomplete tool calls")
		}
		s.settle()
		return true, nil
	}
	var chunk openai.ChatCompletionChunk
	data, replaced, skip, err := codec.StreamEvent(s.dialect.row, data, &chunk)
	if skip || err != nil {
		return false, err
	}
	s.lost = s.lost || replaced
	return false, s.apply(data, chunkPiece(&chunk))
}

// eof ends a stream that sent no [DONE]: the reply is whole once it gave
// its finish reason.
func (s *chatStream) eof() bool {
	if s.finish == "" && !s.filtered {
		return false
	}
	s.settle()
	return true
}

// onAbort runs on read/decode error or premature EOF. If a filtered finish
// reason was already observed, it finalizes cleanly as that refusal/filter;
// otherwise it emits any salvageable complete tool prefix before failing.
func (s *chatStream) onAbort() bool {
	if s.filtered {
		if !s.settled {
			s.settle()
		}
		return true
	}
	if s.settled {
		return false
	}
	s.settled = true
	if sp := s.split.buildSplit(s.id, true, ""); sp != nil {
		s.emit(codec.SplitOnlyFrame(sp))
	}
	return false
}

// apply sends what one chunk carries: its usage on its own chunk, even
// beside an error, then its content; its finish reason, id and reasoning
// details wait for the last chunk.
func (s *chatStream) apply(data []byte, p chatPiece) error {
	r, err := readChatPiece(s.dialect, "stream chunk", data, p)
	if r.usage != nil {
		s.emit(&schema.Message{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{Usage: r.usage}})
	}
	if err != nil {
		return err
	}
	s.details, s.lost = append(s.details, r.details...), s.lost || r.nul
	if out := r.msg; out.Content != "" || out.ReasoningContent != "" || len(out.ToolCalls) > 0 || len(out.AssistantGenMultiContent) > 0 {
		s.emit(out)
	}
	s.split.observe(r.msg, p.finish)
	if p.finish != "" {
		s.finish = p.finish
		if domain.ClassifyFinish(p.finish) == domain.FinishStoppedEarly && !s.filtered {
			s.filtered = true
			s.filteredReason = p.finish
		}
	}
	if p.id != "" {
		s.id = p.id
	}
	return nil
}

// settle sends the reply's last chunk: its finish reason, id and OpenRouter
// reasoning details. The pump ends the stream right after, at [DONE] or at
// its end, so it runs once.
func (s *chatStream) settle() {
	s.settled = true
	out := &schema.Message{Role: schema.Assistant}
	finish := s.finish
	if s.filtered {
		finish = s.filteredReason
	}
	if finish != "" {
		out.ResponseMeta = &schema.ResponseMeta{FinishReason: finish}
	}
	extra := replyExtra(s.id, s.details, s.lost)
	if !s.filtered && domain.ClassifyFinish(finish).CutAtLength() {
		if sp := s.split.buildSplit(s.id, false, finish); sp != nil {
			extra[app.StreamSplitKey] = sp
		}
	}
	if len(extra) > 0 {
		out.Extra = extra
	}
	if out.ResponseMeta != nil || out.Extra != nil {
		s.emit(out)
	}
}

// replyExtra is what a reply keeps in Extra: its response id and, unless
// some of its data was lost, its reasoning details as one JSON array.
func replyExtra(id string, details []json.RawMessage, lost bool) map[string]any {
	extra := map[string]any{}
	if id != "" {
		extra[codec.ExtraRequestID] = id
	}
	if len(details) > 0 && !lost {
		extra[codec.OpenRouterDetails] = joinDetails(details)
	}
	return extra
}

// chunkPiece is what one stream chunk carries in its first choice; any
// other choice is ignored, as one reply is asked for.
func chunkPiece(c *openai.ChatCompletionChunk) chatPiece {
	p := chatPiece{id: c.ID}
	if c.JSON.Usage.Valid() {
		p.usage = &c.Usage
	}
	for i := range c.Choices {
		ch := &c.Choices[i]
		if ch.Index != 0 {
			continue
		}
		d := &ch.Delta
		p.content, p.refusal, p.finish = d.JSON.Content.Raw(), d.Refusal, ch.FinishReason
		p.reasoning = reasoningText(d.JSON.ExtraFields)
		p.images, p.details = d.JSON.ExtraFields["images"].Raw(), d.JSON.ExtraFields["reasoning_details"].Raw()
		for _, tc := range d.ToolCalls {
			call := schema.ToolCall{ID: tc.ID, Type: tc.Type, Function: schema.FunctionCall{Name: tc.Function.Name, Arguments: tc.Function.Arguments}}
			// A call without its index is not merged with others: the
			// concatenation joins pieces by index only.
			if tc.JSON.Index.Valid() {
				idx := int(tc.Index)
				call.Index = &idx
			}
			p.calls = append(p.calls, call)
		}
		break
	}
	return p
}

// replyPiece is what a whole reply carries in its first choice, and
// whether it has one; any other choice is ignored, as one reply is asked
// for.
func replyPiece(r *openai.ChatCompletion) (chatPiece, bool) {
	p := chatPiece{id: r.ID}
	if r.JSON.Usage.Valid() {
		p.usage = &r.Usage
	}
	var choice *openai.ChatCompletionChoice
	for i := range r.Choices {
		if r.Choices[i].Index == 0 {
			choice = &r.Choices[i]
			break
		}
	}
	if choice == nil {
		return p, false
	}
	msg := &choice.Message
	p.content, p.refusal, p.finish = msg.JSON.Content.Raw(), msg.Refusal, choice.FinishReason
	p.reasoning = reasoningText(msg.JSON.ExtraFields)
	p.images, p.details = msg.JSON.ExtraFields["images"].Raw(), msg.JSON.ExtraFields["reasoning_details"].Raw()
	p.annotations = msg.JSON.Annotations.Raw()
	for _, tc := range msg.ToolCalls {
		fn := tc.AsFunction()
		call := schema.ToolCall{ID: tc.ID, Type: tc.Type, Function: schema.FunctionCall{Name: fn.Function.Name, Arguments: fn.Function.Arguments}}
		var idx *int
		if f, ok := fn.JSON.ExtraFields["index"]; ok && json.Unmarshal([]byte(f.Raw()), &idx) == nil {
			call.Index = idx
		}
		p.calls = append(p.calls, call)
	}
	return p, true
}

// chatRead is what readChatPiece read from a piece: its usage, nil without
// one; its text, reasoning, calls and images as a message chunk; and, on
// OpenRouter, its reasoning details and whether history would replace NUL
// in them or in the text it stores of the piece.
type chatRead struct {
	usage   *schema.TokenUsage
	msg     *schema.Message
	details []json.RawMessage
	nul     bool
}

// readChatPiece reads one piece, a stream's chunk or a whole reply, in the
// order that keeps what it billed: its usage first, so an error beside it
// does not lose it; then an error in place of the piece or as its finish
// reason; then its content; then OpenRouter's reasoning details and
// images. what names the piece in a failure, which quotes data, its JSON.
func readChatPiece(d chatDialect, what string, data []byte, p chatPiece) (r chatRead, err error) {
	if p.usage != nil {
		if r.usage, err = chatUsage(p.usage); err != nil {
			return r, fmt.Errorf("%w: %s", err, codec.ReplyExcerpt(data))
		}
	}
	if err := chatError(d.row, data, p.finish); err != nil {
		return r, err
	}
	if r.msg, err = chatContent(p); err != nil {
		return r, fmt.Errorf("protocol: %s %s: %w: %s", d.row, what, err, codec.ReplyExcerpt(data))
	}
	if d.openRouter {
		var nul bool
		r.details, nul = detailItems(p.details)
		r.nul = nul || storedNUL(r.msg)
		if r.msg.AssistantGenMultiContent, err = chatImages(p.images); err != nil {
			return r, err
		}
	}
	return r, nil
}

// storedNUL reports NUL in the text of m that history stores with NUL
// replaced (msg.ToWire): its content, its reasoning, and its calls' names
// and arguments.
func storedNUL(m *schema.Message) bool {
	if strings.ContainsRune(m.Content, 0) || strings.ContainsRune(m.ReasoningContent, 0) {
		return true
	}
	return slices.ContainsFunc(m.ToolCalls, func(tc schema.ToolCall) bool {
		return strings.ContainsRune(tc.Function.Name, 0) || strings.ContainsRune(tc.Function.Arguments, 0)
	})
}

// reasoningText is a delta's or message's reasoning text: reasoning_content,
// else reasoning, the first that is a non-empty string.
func reasoningText(extra map[string]respjson.Field) string {
	for _, k := range []string{"reasoning_content", "reasoning"} {
		var s string
		if f, ok := extra[k]; ok && json.Unmarshal([]byte(f.Raw()), &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

// chatContent is a piece's text, reasoning and calls as a message chunk.
// Content is read by its JSON shape: a string, or the text of a list of
// parts; missing or null is none, and any other shape fails the reply. A
// refusal is text too, after the content.
func chatContent(p chatPiece) (*schema.Message, error) {
	out := &schema.Message{Role: schema.Assistant, ReasoningContent: p.reasoning, ToolCalls: p.calls}
	text, err := chatText(p.content)
	if err != nil {
		return nil, err
	}
	out.Content = text + p.refusal
	return out, nil
}

func chatText(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return "", nil
	}
	var s string
	if raw[0] == '"' {
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return "", fmt.Errorf("content does not decode: %w", err)
		}
		return s, nil
	}
	var parts []json.RawMessage
	if raw[0] != '[' || json.Unmarshal([]byte(raw), &parts) != nil {
		return "", errors.New("content is neither text nor a list of parts")
	}
	// A part is read by its type, so one of a kind unknown here, whatever
	// its fields hold, leaves the text parts beside it.
	var b strings.Builder
	for _, raw := range parts {
		var part struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &part) != nil || part.Type != "text" {
			slog.Warn("protocol: reply content part of another type is ignored", "type", part.Type)
			continue
		}
		var text struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", fmt.Errorf("content text part does not decode: %w", err)
		}
		b.WriteString(text.Text)
	}
	return b.String(), nil
}

// chatError is the error a piece carries: an error in place of the chunk
// (a relay's, or OpenRouter's mid-stream one), or a finish reason of error,
// its data whole for the failure classification.
func chatError(row string, data []byte, finish string) error {
	if codec.ErrorShape(data) || finish == "error" {
		return fmt.Errorf("protocol: %s reply error: %s", row, bytes.TrimSpace(data))
	}
	return nil
}

// chatUsage is a reply's usage, every count read from its raw JSON. The
// cached prompt is the standard field when it counts above zero, else
// DeepSeek's prompt_cache_hit_tokens: a relay that rewrites the usage can
// write a zero standard field beside DeepSeek's real count, and no upstream
// reports a hit there while reporting none in the standard field.
func chatUsage(u *openai.CompletionUsage) (*schema.TokenUsage, error) {
	var c codec.UsageCounts
	cached := c.Count(u.PromptTokensDetails.JSON.CachedTokens.Raw())
	if cached == 0 {
		cached = c.Count(u.JSON.ExtraFields["prompt_cache_hit_tokens"].Raw())
	}
	out := &schema.TokenUsage{
		PromptTokens:            c.Count(u.JSON.PromptTokens.Raw()),
		PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: cached},
		CompletionTokens:        c.Count(u.JSON.CompletionTokens.Raw()),
		TotalTokens:             c.Count(u.JSON.TotalTokens.Raw()),
		CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: c.Count(u.CompletionTokensDetails.JSON.ReasoningTokens.Raw())},
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// chatMessage is a non-streamed reply as one message, read by the same
// rules as a stream's chunks. A reply that fails after its usage was read
// reports that usage with the error, for the attempt to settle once; one
// without usage still has a usage, of zero.
func (m *chatModel) chatMessage(body []byte, reply *openai.ChatCompletion, replaced bool) (*schema.Message, error) {
	p, first := replyPiece(reply)
	r, err := readChatPiece(m.dialect, "reply", body, p)
	fail := func(err error) error {
		if r.usage == nil {
			return err
		}
		return &app.UsageError{Usage: *r.usage, Err: err}
	}
	if err != nil {
		return nil, fail(err)
	}
	if !first {
		return nil, fail(fmt.Errorf("protocol: %s reply has no first choice: %s", m.dialect.row, codec.ReplyExcerpt(body)))
	}
	out, usage := r.msg, r.usage
	if usage == nil {
		usage = &schema.TokenUsage{}
	}
	out.ResponseMeta = &schema.ResponseMeta{FinishReason: p.finish, Usage: usage}
	extra := replyExtra(p.id, r.details, replaced || r.nul)
	if m.cfg.Search != nil {
		extra[chatSearchKey] = p.annotations
	}
	if domain.ClassifyFinish(p.finish).CutAtLength() {
		if sp := chatSplitFromMessage(out, p.id, p.finish); sp != nil {
			extra[app.StreamSplitKey] = sp
		}
	}
	if len(extra) > 0 {
		out.Extra = extra
	}
	return out, nil
}
