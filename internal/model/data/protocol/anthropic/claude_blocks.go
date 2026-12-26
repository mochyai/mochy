package anthropic

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Exported keys and types for cross-protocol tests.
const (
	BlocksKey    = claudeBlocksKey
	PrefixKey    = claudePrefixKey
	SignatureKey = claudeSignature
	KindThinking = claudeKindThinking
	KindRedacted = claudeKindRedacted
	KindText     = claudeKindText
	KindToolUse  = claudeKindToolUse
)

type (
	Blocks = claudeBlocks
	Block  = claudeBlock
)

// Extras returns the wire codecs owned by the Messages API row.
func Extras() ([]codec.ExtraCodec, error) {
	lost, err := json.Marshal(claudeBlocks{Lost: true})
	if err != nil {
		return nil, err
	}
	return []codec.ExtraCodec{
		{Key: claudeSignature, Codec: wire.HeaderBoundTo(wire.JSONCodec[string](), nil)},
		{Key: claudeBlocksKey, Codec: wire.HeaderBoundTo(wire.PartBoundTo(wire.RuntimeOnly(wire.JSONCodec[claudeBlocks]()), lost), lost)},
		{Key: claudePrefixKey, Codec: wire.HeaderBoundTo(wire.RuntimeOnly(wire.JSONCodec[string]()), nil)},
	}, nil
}

// ScrubPublicExtra copies plain text and tool-call order from a foreign
// claudeBlocks Extra into dst under codec.InterleavedOrderKey.
func ScrubPublicExtra(src, dst map[string]any) {
	if order, ok := publicInterleavedOrder(src[claudeBlocksKey]); ok {
		dst[codec.InterleavedOrderKey] = order
	}
}

// claudeBlocksKey is where a reply keeps what its thinking needs to go
// back: its blocks in their order, when the plain shape (one signed
// thinking first, its text and calls after) cannot say them, or Lost when
// the reply thought but cannot be sent back unchanged. The API rejects a
// thinking block that was edited, reordered or partly dropped, and takes a
// reply sent without its thinking; it is runtime-only, kept out of client
// copies, and its replay is bound to the origin and endpoint (originModel).
const claudeBlocksKey = "claude_blocks"

type claudeBlocks struct {
	Blocks []claudeBlock `json:"blocks,omitempty"`
	Lost   bool          `json:"lost,omitempty"`
}

// claudeBlock is one block of a reply: thinking with its signature,
// redacted thinking's data, text, or a tool call by its index among the
// reply's calls.
type claudeBlock struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	Signature string `json:"signature,omitempty"`
	Data      string `json:"data,omitempty"`
	Call      *int   `json:"call,omitempty"`
	CallID    string `json:"call_id,omitempty"`
}

// The kinds of block a reply keeps, as the API names them; claudeKindServer
// and claudeKindIgnored are the stream's own, for blocks it reads but does
// not keep.
const (
	claudeKindText     = "text"
	claudeKindThinking = "thinking"
	claudeKindRedacted = "redacted_thinking"
	claudeKindToolUse  = "tool_use"
	claudeKindServer   = "server"
	claudeKindIgnored  = "ignored"
)

// claudeReplay is what a reply keeps for its thinking, from its blocks by
// index: nil for a reply that did not think (thought); Lost for one that
// cannot go back whole (lost); the signature alone for the plain shape; else
// its blocks, empty text left out (the API takes no empty text block). When
// thinking is intact and prefix is non-empty, claudePrefixKey is recorded too.
func claudeReplay(blocks map[int64]*claudeBlockState, lost, thought bool, prefix string) map[string]any {
	order := slices.SortedFunc(maps.Keys(blocks), cmp.Compare[int64])
	for _, i := range order {
		b := blocks[i]
		lost = lost || b.lost
		switch b.kind {
		case claudeKindThinking:
			thought = true
			lost = lost || b.sig.Len() == 0 || strings.ContainsRune(b.text.String()+b.sig.String(), 0)
		case claudeKindRedacted:
			thought = true
			lost = lost || b.data == "" || strings.ContainsRune(b.data, 0)
		case claudeKindText:
			lost = lost || strings.ContainsRune(b.text.String(), 0)
		}
	}
	switch {
	case !thought:
		return nil
	case lost:
		return map[string]any{claudeBlocksKey: claudeBlocks{Lost: true}}
	}
	extra := make(map[string]any, 2)
	if sig, ok := claudePlain(order, blocks); ok {
		extra[claudeSignature] = sig
	} else {
		var out claudeBlocks
		for _, i := range order {
			b := blocks[i]
			switch b.kind {
			case claudeKindThinking:
				out.Blocks = append(out.Blocks, claudeBlock{Type: claudeKindThinking, Text: b.text.String(), Signature: b.sig.String()})
			case claudeKindRedacted:
				out.Blocks = append(out.Blocks, claudeBlock{Type: claudeKindRedacted, Data: b.data})
			case claudeKindText:
				if b.text.Len() > 0 {
					out.Blocks = append(out.Blocks, claudeBlock{Type: claudeKindText, Text: b.text.String()})
				}
			case claudeKindToolUse:
				call := b.call
				out.Blocks = append(out.Blocks, claudeBlock{Type: claudeKindToolUse, Call: &call, CallID: b.id})
			}
		}
		extra[claudeBlocksKey] = out
	}
	if prefix != "" {
		extra[claudePrefixKey] = prefix
	}
	return extra
}

// claudePlain reports the plain shape and its signature: exactly one
// thinking, first, with text and signature; at most one text with any;
// the calls last, in the order of their indexes in the reply. Empty text
// blocks do not count. History sends it from the message's fields as it
// always has, byte for byte.
func claudePlain(order []int64, blocks map[int64]*claudeBlockState) (string, bool) {
	sig, seen, texts, calls := "", 0, 0, 0
	for _, i := range order {
		b := blocks[i]
		if b.kind == claudeKindText && b.text.Len() == 0 {
			continue
		}
		seen++
		switch b.kind {
		case claudeKindThinking:
			if seen != 1 || b.text.Len() == 0 {
				return "", false
			}
			sig = b.sig.String()
		case claudeKindText:
			if texts++; texts > 1 || calls > 0 {
				return "", false
			}
		case claudeKindToolUse:
			if b.call != calls {
				return "", false
			}
			calls++
		default:
			return "", false
		}
	}
	return sig, sig != ""
}

// assistantBlocks is a reply sent back in its own block order, when it
// kept one that still holds: each call by its index from the committed
// calls, whose ids pair with their results. The API binds the signatures
// to the whole sequence, so a skeleton that does not match the reply's
// calls, or holds a block that cannot be sent, is not sent at all
// (claudeLost).
func assistantBlocks(m *schema.Message) ([]anthropic.ContentBlockParamUnion, bool) {
	b, ok := m.Extra[claudeBlocksKey].(claudeBlocks)
	if !ok || !claudeIntact(b, m) {
		return nil, false
	}
	out := make([]anthropic.ContentBlockParamUnion, 0, len(b.Blocks))
	for _, blk := range b.Blocks {
		switch blk.Type {
		case claudeKindThinking:
			out = append(out, anthropic.NewThinkingBlock(blk.Signature, blk.Text))
		case claudeKindRedacted:
			out = append(out, anthropic.NewRedactedThinkingBlock(blk.Data))
		case claudeKindText:
			out = append(out, anthropic.NewTextBlock(blk.Text))
		case claudeKindToolUse:
			out = append(out, claudeCall(m.ToolCalls[*blk.Call]))
		}
	}
	return out, true
}

// claudeIntact reports a skeleton that can go back as it is: it thought,
// every block is one the API takes whole, and its calls are the reply's
// calls, each once.
func claudeIntact(b claudeBlocks, m *schema.Message) bool {
	if b.Lost || len(b.Blocks) == 0 || len(m.AssistantGenMultiContent) > 0 {
		return false
	}
	used := make([]bool, len(m.ToolCalls))
	thought, calls := false, 0
	for _, blk := range b.Blocks {
		switch blk.Type {
		case claudeKindThinking:
			thought = true
			if blk.Signature == "" {
				return false
			}
		case claudeKindRedacted:
			thought = true
			if blk.Data == "" {
				return false
			}
		case claudeKindText:
			if blk.Text == "" {
				return false
			}
		case claudeKindToolUse:
			if blk.Call == nil || *blk.Call < 0 || *blk.Call >= len(used) || used[*blk.Call] {
				return false
			}
			if blk.CallID != "" && m.ToolCalls[*blk.Call].ID != blk.CallID {
				return false
			}
			used[*blk.Call] = true
			calls++
		default:
			return false
		}
	}
	return thought && calls == len(m.ToolCalls)
}

// publicInterleavedOrder extracts plain text and tool call order from a
// foreign claudeBlocks value without keeping signatures, thinking, or Lost.
func publicInterleavedOrder(v any) ([]codec.AssistantPart, bool) {
	b, ok := v.(claudeBlocks)
	if !ok || b.Lost || len(b.Blocks) == 0 {
		return nil, false
	}
	var out []codec.AssistantPart
	for _, blk := range b.Blocks {
		switch blk.Type {
		case claudeKindText:
			if blk.Text != "" {
				out = append(out, codec.AssistantPart{Text: blk.Text, Call: -1})
			}
		case claudeKindToolUse:
			if blk.Call != nil {
				out = append(out, codec.AssistantPart{Call: *blk.Call})
			}
		}
	}
	return out, len(out) > 0
}

// claudeOrderedParts builds non-thinking content blocks preserving interleaved
// text and tool_use order via interleavedParts. Same-origin replies stay in
// plain text-then-calls order on thinking fallback so prefix hashes stay exact.
func claudeOrderedParts(m *schema.Message) ([]anthropic.ContentBlockParamUnion, bool) {
	parts, ok := codec.InterleavedParts(m)
	if !ok {
		return nil, false
	}
	out := make([]anthropic.ContentBlockParamUnion, 0, len(parts))
	for _, p := range parts {
		if p.Call < 0 {
			out = append(out, anthropic.NewTextBlock(p.Text))
			continue
		}
		out = append(out, claudeCall(m.ToolCalls[p.Call]))
	}
	return out, true
}

// claudeLost reports a reply of this endpoint that thought but cannot send
// its thinking back: marked so when it was written, or with a skeleton
// that no longer holds.
func claudeLost(m *schema.Message) bool {
	b, ok := m.Extra[claudeBlocksKey].(claudeBlocks)
	return ok && !claudeIntact(b, m)
}

func (b *claudeBlockState) reusable() bool {
	if !b.closed {
		return false
	}
	switch b.kind {
	case claudeKindText, claudeKindThinking:
		return !b.lost
	case claudeKindRedacted:
		return !b.lost && b.data != ""
	case claudeKindServer:
		return true
	case claudeKindToolUse:
		if b.corrupt || b.name == "" {
			return false
		}
		args := b.args.String()
		return codec.ValidJSONObject(args) || (args == "" && b.sawEmptyObj)
	default:
		return false
	}
}

// buildSplit partitions streamed Claude blocks along canonical block index
// order 0..prefixEnd into a reusable Keep prefix (requiring >= 1 complete
// tool_use) and an optional un-reusable Remnant tail.
func (s *claudeStream) buildSplit(settled bool, stop string) *app.StreamSplit {
	if s.refused || len(s.blocks) == 0 {
		return nil
	}
	order := slices.SortedFunc(maps.Keys(s.blocks), cmp.Compare[int64])
	maxIdx := order[len(order)-1]
	prefixEnd := int64(-1)
	keepTools := 0
	for idx := int64(0); idx <= maxIdx; idx++ {
		st, ok := s.blocks[idx]
		if !ok || !st.reusable() {
			break
		}
		prefixEnd = idx
		if st.kind == claudeKindToolUse {
			keepTools++
		}
	}
	if keepTools == 0 {
		return nil
	}
	var keepText, keepReason strings.Builder
	var keepCalls []schema.ToolCall
	keepBlocks := map[int64]*claudeBlockState{}
	prefixLost := false
	for idx := int64(0); idx <= prefixEnd; idx++ {
		st := s.blocks[idx]
		prefixLost = prefixLost || st.lost
		cp := &claudeBlockState{kind: st.kind, data: st.data, id: st.id, call: -1, closed: st.closed, lost: st.lost}
		cp.text.WriteString(st.text.String())
		cp.sig.WriteString(st.sig.String())
		switch st.kind {
		case claudeKindText:
			keepText.WriteString(st.text.String())
		case claudeKindThinking:
			if t := st.text.String(); t != "" {
				if keepReason.Len() > 0 {
					keepReason.WriteString("\n\n")
				}
				keepReason.WriteString(t)
			}
		case claudeKindToolUse:
			args := st.args.String()
			if args == "" && st.sawEmptyObj {
				args = "{}"
			}
			liveIdx := st.call
			cp.call = len(keepCalls)
			keepCalls = append(keepCalls, schema.ToolCall{
				Index:    &liveIdx,
				ID:       st.id,
				Function: schema.FunctionCall{Name: st.name, Arguments: args},
			})
		}
		keepBlocks[idx] = cp
	}
	keep := &schema.Message{
		Role:             schema.Assistant,
		Content:          keepText.String(),
		ReasoningContent: keepReason.String(),
		ToolCalls:        keepCalls,
	}
	remnantHasThought := false
	var remText, remReason strings.Builder
	var remCalls []schema.ToolCall
	for _, idx := range order {
		if idx <= prefixEnd {
			continue
		}
		st := s.blocks[idx]
		switch st.kind {
		case claudeKindText:
			remText.WriteString(st.text.String())
		case claudeKindThinking:
			remnantHasThought = true
			if t := st.text.String(); t != "" {
				if remReason.Len() > 0 {
					remReason.WriteString("\n\n")
				}
				remReason.WriteString(t)
			}
		case claudeKindRedacted:
			remnantHasThought = true
		case claudeKindToolUse:
			liveIdx := st.call
			remCalls = append(remCalls, schema.ToolCall{
				Index:    &liveIdx,
				ID:       st.id,
				Function: schema.FunctionCall{Name: st.name, Arguments: st.args.String()},
			})
		}
	}
	if s.thought {
		if !settled || remnantHasThought || s.lost || prefixLost {
			keep.Extra = map[string]any{claudeBlocksKey: claudeBlocks{Lost: true}}
		} else if extra := claudeReplay(keepBlocks, false, true, s.prefix); extra != nil {
			keep.Extra = extra
		}
	}
	var rem *schema.Message
	if remText.Len() > 0 || remReason.Len() > 0 || len(remCalls) > 0 {
		rem = &schema.Message{
			Role:             schema.Assistant,
			Content:          remText.String(),
			ReasoningContent: remReason.String(),
			ToolCalls:        remCalls,
		}
		if stop != "" {
			rem.ResponseMeta = &schema.ResponseMeta{FinishReason: stop}
		}
	}
	return &app.StreamSplit{Keep: keep, Remnant: rem}
}
