package codec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/cloudwego/eino/callbacks"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// UntimedStreamKey must equal msg.UntimedStreamKey, which the loop reads;
// protocol may not import msg (05-layout), so the value is repeated here.
const UntimedStreamKey = "_untimed_stream"

// EventRow is how a row reads its framed stream. Handle applies one event:
// end reports that the reply is over, an error ends the call. EOF, when
// set, is called once at the body's clean end and reports whether the
// reply is whole there, so that end is no interruption; it may send the
// reply's last chunk first. A row without it needs Handle to end the reply.
type EventRow struct {
	Handle  func(data []byte) (end bool, err error)
	EOF     func() (whole bool)
	OnAbort func() bool
}

// OpenStream hands a row's streamed reply to its pump: the body must be an
// event stream, then the pump reads it in its own goroutine, and the call
// ends when the stream does.
func OpenStream(ctx context.Context, raw *http.Response, conf *einomodel.Config, row string,
	start func(emit func(*schema.Message)) EventRow) (*schema.StreamReader[*schema.Message], error) {
	if err := eventStream(raw); err != nil {
		raw.Body.Close()
		return nil, err
	}
	sr, sw := schema.Pipe[*einomodel.CallbackOutput](8)
	go pumpEvents(raw.Body, sw, conf, row, start)
	_, sr = callbacks.OnEndWithStreamOutput(ctx, sr)
	return schema.StreamReaderWithConvert(sr, func(o *einomodel.CallbackOutput) (*schema.Message, error) {
		return o.Message, nil
	}), nil
}

// pumpEvents reads body's events into sw until the row ends the reply, the
// stream breaks or the reader is closed; it then stops reading. A clean end
// of the body before the reply is whole is an interruption. A panic in the
// row becomes the stream's error, never the process's. start builds the
// row around the emit the pump gives it; once the reader has left, emit
// sends nothing, and the pump stops at the row's next output (or when the
// call's context ends the body). row names the row in errors.
func pumpEvents(body io.ReadCloser, sw *schema.StreamWriter[*einomodel.CallbackOutput], conf *einomodel.Config,
	row string, start func(emit func(*schema.Message)) EventRow) {
	defer body.Close()
	defer sw.Close()
	defer func() {
		if r := recover(); r != nil {
			sw.Send(nil, fmt.Errorf("protocol: %s stream failed: %v", row, r))
		}
	}()
	closed := false
	r := start(func(m *schema.Message) {
		if !closed {
			closed = sw.Send(CallbackOutput(m, conf), nil)
		}
	})
	events := newSSEReader(body)
	for !closed {
		data, err := events.Next()
		if err == io.EOF {
			if r.EOF == nil || !r.EOF() {
				if r.OnAbort != nil && r.OnAbort() {
					slog.Debug("protocol: stream EOF finalized as terminal refusal", "row", row)
					return
				}
				sw.Send(nil, fmt.Errorf("protocol: %s stream ended before the reply did", row))
			}
			return
		}
		if err != nil {
			if r.OnAbort != nil && r.OnAbort() {
				slog.Debug("protocol: stream read error ignored after terminal refusal", "row", row, "err", err)
				return
			}
			sw.Send(nil, fmt.Errorf("protocol: read %s stream: %w", row, err))
			return
		}
		end, err := r.Handle(data)
		if err != nil {
			if r.OnAbort != nil && r.OnAbort() {
				slog.Debug("protocol: stream event error ignored after terminal refusal", "row", row, "err", err)
				return
			}
			sw.Send(nil, err)
			return
		}
		if end {
			return
		}
	}
}

// CallbackOutput wraps m and conf into an eino CallbackOutput with token usage.
func CallbackOutput(m *schema.Message, conf *einomodel.Config) *einomodel.CallbackOutput {
	out := &einomodel.CallbackOutput{Message: m, Config: conf}
	if m.ResponseMeta != nil && m.ResponseMeta.Usage != nil {
		u := m.ResponseMeta.Usage
		out.TokenUsage = &einomodel.TokenUsage{PromptTokens: u.PromptTokens,
			PromptTokenDetails: einomodel.PromptTokenDetails{CachedTokens: u.PromptTokenDetails.CachedTokens,
				CacheWriteTokens: u.PromptTokenDetails.CacheWriteTokens},
			CompletionTokens: u.CompletionTokens, TotalTokens: u.TotalTokens,
			CompletionTokensDetails: einomodel.CompletionTokensDetails{ReasoningTokens: u.CompletionTokensDetails.ReasoningTokens}}
	}
	return out
}

// StreamEvent decodes one event's data into v. Data that is only white
// space is no event (skip): relays send it as a heartbeat. Invalid UTF-8
// inside strings becomes U+FFFD, as encoding/json makes it, since the SDK
// decoders keep it and history cannot store it; replaced reports that, for
// a row whose replayed data must stay as the upstream signed it. Data that
// is not JSON fails the call, with its start for the failure text.
func StreamEvent(row string, data []byte, v any) (clean []byte, replaced, skip bool, err error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, false, true, nil
	}
	clean = bytes.ToValidUTF8(data, []byte("\uFFFD"))
	replaced = !bytes.Equal(clean, data)
	if err := json.Unmarshal(clean, v); err != nil {
		return nil, replaced, false, fmt.Errorf("protocol: %s stream event is not valid JSON: %w: %s",
			row, err, ReplyExcerpt(clean))
	}
	return clean, replaced, false, nil
}

// ErrUsageRange is a token count that is not a whole number in the
// integer range: the count cannot be billed, so the reply fails as broken.
var ErrUsageRange = errors.New("protocol: usage count is not an integer in range")

// UsageCounts reads a reply's token counts from their raw JSON, one rule
// for every row: the SDKs decode an integer beyond the int64 range into a
// wrapped value they still report valid, and some counts reach a row only
// as raw JSON. A missing or null count is zero. An integer literal counts
// as written, up to the int64 range; a number written another way (1e2,
// 1.0) is read as a float64, exact up to 2^53, far beyond any token count,
// and must be whole, finite and below 2^63. A whole count below zero,
// which no upstream may report, is zero. Anything else fails the reply.
type UsageCounts struct{ bad bool }

// Count is the count raw holds. Both parsers take time linear in raw's
// length, whatever its exponent.
func (c *UsageCounts) Count(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return 0
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return int(max(n, 0))
	}
	f, err := strconv.ParseFloat(raw, 64)
	switch {
	case err != nil || f != math.Trunc(f):
		c.bad = true
		return 0
	case f < 0:
		return 0
	case f >= 1<<63:
		c.bad = true
		return 0
	}
	return int(f)
}

// Sum adds counts, each already at least zero; a sum beyond the integer
// range fails the reply too.
func (c *UsageCounts) Sum(counts ...int) int {
	total := 0
	for _, n := range counts {
		if total > math.MaxInt-n {
			c.bad = true
			return 0
		}
		total += n
	}
	return total
}

// Err reports whether any parsed count or sum overflowed the integer range.
func (c *UsageCounts) Err() error {
	if c.bad {
		return ErrUsageRange
	}
	return nil
}

// SimulatedChunks cuts a whole reply into the frames of a stream: the
// first is marked untimed (its frames arrive back to back, so their gaps
// time no thinking) and carries the reply's usage, so a reader that stops
// early still reports what was billed; the finish reason rides the last.
// resp itself is not changed.
func SimulatedChunks(resp *schema.Message) []*schema.Message {
	chunks := splitResponseToChunks(resp)
	first := maps.Clone(chunks[0].Extra)
	if first == nil {
		first = map[string]any{}
	}
	first[UntimedStreamKey] = true
	chunks[0].Extra = first
	if meta := resp.ResponseMeta; meta != nil {
		if meta.Usage != nil {
			u := *meta.Usage
			chunks[0].ResponseMeta = &schema.ResponseMeta{Usage: &u}
		}
		if meta.FinishReason != "" {
			last := chunks[len(chunks)-1]
			if last.ResponseMeta == nil {
				last.ResponseMeta = &schema.ResponseMeta{}
			}
			last.ResponseMeta.FinishReason = meta.FinishReason
		}
	}
	return chunks
}

// splitResponseToChunks cuts a reply as the old client did: reasoning by
// paragraph, else by line; the text and the generated parts in one frame,
// as in a real stream, since the encoder sends a part's text only when its
// frame has no Content; the calls in a frame of their own; the Extra on
// the last frame; an empty reply is one empty frame.
func splitResponseToChunks(resp *schema.Message) []*schema.Message {
	var chunks []*schema.Message
	if resp.ReasoningContent != "" {
		paras := strings.Split(resp.ReasoningContent, "\n\n")
		if len(paras) <= 1 {
			paras = strings.Split(resp.ReasoningContent, "\n")
		}
		for _, p := range paras {
			if p = strings.TrimSpace(p); p != "" {
				chunks = append(chunks, &schema.Message{Role: schema.Assistant, ReasoningContent: p + "\n"})
			}
		}
	}
	if resp.Content != "" || len(resp.AssistantGenMultiContent) > 0 {
		chunks = append(chunks, &schema.Message{Role: schema.Assistant, Content: resp.Content,
			AssistantGenMultiContent: resp.AssistantGenMultiContent})
	}
	if len(resp.ToolCalls) > 0 {
		chunks = append(chunks, &schema.Message{Role: schema.Assistant, ToolCalls: resp.ToolCalls})
	}
	if len(chunks) == 0 {
		chunks = []*schema.Message{{Role: schema.Assistant}}
	}
	if len(resp.Extra) > 0 {
		chunks[len(chunks)-1].Extra = resp.Extra
	}
	return chunks
}
