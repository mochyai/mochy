package responses

import (
	"cmp"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/cloudwego/eino/schema"
	"github.com/openai/openai-go/v3/responses"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// ordered is the stream's items by output index.
func (s *responsesStream) ordered() []*streamItem {
	out := make([]*streamItem, 0, len(s.byIndex))
	for _, it := range s.byIndex {
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b *streamItem) int { return cmp.Compare(a.index, b.index) })
	return out
}

// itemDone settles an item from its final form, a done event or the final
// response's output: what of its text and arguments was not delivered yet
// goes out, and it takes its place in the skeleton. When called a second time
// with the terminal response snapshot, it still verifies status, refusal and
// call-field agreement so an authoritative incomplete/contradictory snapshot
// vetoes salvage.
func (s *responsesStream) itemDone(index int64, u responses.ResponseOutputItemUnion) {
	it := s.item(index)
	alreadyDone := it.done
	it.seenItemDone = true
	if u.Status == "incomplete" || u.Status == "in_progress" {
		it.incomplete = true
		it.settled = false
	}
	if u.Type == itemMessage {
		for _, c := range u.Content {
			if c.Type == contentRefusal {
				s.refused = true
			}
		}
	}
	if alreadyDone {
		it.item.Status = u.Status
		if u.Type != "" && it.item.Type != "" && u.Type != it.item.Type {
			it.corrupt = true
		}
		if u.Type == itemFunctionCall {
			if u.JSON.CallID.Valid() && u.CallID != it.callID {
				it.corrupt = true
			}
			if u.JSON.Name.Valid() && u.Name != it.name {
				it.corrupt = true
			}
			if u.JSON.Arguments.Valid() && u.Arguments.OfString != it.args.String() {
				it.corrupt = true
			}
		}
		if u.Type == itemReasoning && u.EncryptedContent != "" && !it.corrupt {
			it.item.Encrypted = u.EncryptedContent
		}
		if it.incomplete || it.corrupt {
			it.settled = false
		}
		return
	}
	if it.item.Type == "" {
		it.item.Type = u.Type
	}
	if it.item.ID == "" {
		it.item.ID = u.ID
	}
	if u.ID != "" {
		s.byID[u.ID] = index
	}
	it.item.Status = u.Status
	switch u.Type {
	case itemMessage:
		it.known, it.item.Content = true, nil
		if u.Phase != "" {
			it.item.Phase = string(u.Phase)
		}
		for i, c := range u.Content {
			text := c.Text
			if c.Type == contentRefusal {
				text = c.Refusal
			}
			it.item.Content = append(it.item.Content, responsesContent{Type: c.Type, Text: text})
			s.final(index, fieldContent, fmt.Sprint("c", i), text)
			s.citations(c)
		}
	case itemReasoning:
		it.known, it.item.Summary = true, nil
		for i, sm := range u.Summary {
			it.item.Summary = append(it.item.Summary, sm.Text)
			s.final(index, fieldReasoning, fmt.Sprint("s", i), sm.Text)
		}
		if !it.corrupt {
			it.item.Encrypted = u.EncryptedContent
		}
	case itemFunctionCall:
		it.known = true
		announced := it.call >= 0
		if it.callID == "" {
			it.callID = u.CallID
		} else if u.CallID != "" && u.CallID != it.callID {
			it.corrupt = true
		}
		late := it.name == "" && u.Name != ""
		if it.name == "" {
			it.name = u.Name
		} else if u.Name != "" && u.Name != it.name {
			it.corrupt = true
		}
		if strings.ContainsRune(u.CallID+u.Name, 0) {
			it.corrupt = true
		}
		s.startCall(it)
		if announced && late {
			s.send(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &it.call, Type: "function",
				Function: schema.FunctionCall{Name: it.name}}}})
		}
		s.argsFinal(index, u.Arguments.OfString)
	case itemWebSearch:
		if !s.searching {
			s.ignore(it, u.Type)
			break
		}
		s.searchItem(u)
	default:
		s.ignore(it, u.Type)
	}
	it.settled = it.known && !it.incomplete && !it.corrupt
	it.done = true
	s.flush()
}

// ignore logs an output item of a type nobody asked for, once.
func (s *responsesStream) ignore(it *streamItem, typ string) {
	it.known = false
	if !it.warned {
		it.warned = true
		slog.Warn("protocol: responses output item of an unrequested type is ignored", "type", typ)
	}
}

// terminal ends the reply on its final response. Items the stream did not
// finish are settled from the response's output, and anything still
// waiting is delivered. A completed reply ends with its usage, finish
// reason and skeleton; an incomplete one with its usage and a cut-short
// reason, or as an interruption when the reason is not one the loop knows;
// a failed one delivers its usage and fails with the upstream's code.
func (s *responsesStream) terminal(r responses.Response, status string) error {
	s.terminalSent = true
	if s.reqID == "" {
		s.reqID = r.ID
	}
	for i, u := range r.Output {
		at := int64(i)
		if known, ok := s.byID[u.ID]; u.ID != "" && ok {
			at = known
		}
		s.itemDone(at, u)
	}
	for _, it := range s.byIndex {
		it.done = true
	}
	s.flush()
	var usage *schema.TokenUsage
	if r.JSON.Usage.Valid() {
		var err error
		if usage, err = responsesUsage(r.Usage); err != nil {
			return err
		}
	}
	end := &schema.Message{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{Usage: usage}}
	var err error
	var split *app.StreamSplit
	switch status {
	case "completed":
		end.ResponseMeta.FinishReason = s.finishReason()
		if items, ok := s.skeleton(); ok {
			end.Extra = map[string]any{responsesItemsKey: responsesItems{Items: items}}
		}
	case "incomplete":
		switch r.IncompleteDetails.Reason {
		case "max_output_tokens":
			if s.refused {
				end.ResponseMeta.FinishReason = "refusal"
			} else {
				end.ResponseMeta.FinishReason = "length"
				split = s.buildSplit("length")
			}
		case "content_filter":
			s.refused = true
			end.ResponseMeta.FinishReason = "content_filter"
		default:
			if s.refused {
				end.ResponseMeta.FinishReason = "refusal"
			} else {
				err = &app.ProtocolError{Class: domain.FailUnavailable,
					Message: fmt.Sprintf("protocol: response incomplete: %s", r.IncompleteDetails.Reason)}
				split = s.buildSplit("")
			}
		}
	case "failed":
		if s.refused {
			end.ResponseMeta.FinishReason = "refusal"
		} else {
			err = upstreamError("response failed", string(r.Error.Code), r.Error.Message)
			split = s.buildSplit("")
		}
	default:
		if s.refused {
			end.ResponseMeta.FinishReason = "refusal"
		} else {
			if r.Error.Code != "" || r.Error.Message != "" {
				err = upstreamError("response failed", string(r.Error.Code), r.Error.Message)
			} else {
				err = fmt.Errorf("protocol: response ended with status %q", status)
			}
			split = s.buildSplit("")
		}
	}
	if err == nil && (s.search.Calls > 0 || len(s.search.Cited) > 0) {
		if end.Extra == nil {
			end.Extra = map[string]any{}
		}
		end.Extra[responsesSearchKey] = s.search
	}
	if split != nil {
		if end.Extra == nil {
			end.Extra = map[string]any{}
		}
		end.Extra[app.StreamSplitKey] = split
	}
	s.send(end)
	return err
}

func (s *responsesStream) onAbort() bool {
	if s.refused {
		s.release()
		if !s.terminalSent {
			s.terminalSent = true
			s.send(&schema.Message{
				Role:         schema.Assistant,
				ResponseMeta: &schema.ResponseMeta{FinishReason: "refusal"},
			})
		}
		return true
	}
	if s.terminalSent || s.broken != nil {
		return false
	}
	if sp := s.buildSplit(""); sp != nil {
		s.send(codec.SplitOnlyFrame(sp))
	}
	return false
}

func (it *streamItem) reusable(searching bool) bool {
	if it.incomplete || it.corrupt {
		return false
	}
	if it.item.Type == itemWebSearch && searching {
		return it.settled
	}
	if !it.known {
		return false
	}
	switch it.item.Type {
	case itemFunctionCall:
		args := it.args.String()
		return it.name != "" && codec.ValidJSONObject(args) &&
			!codec.HasCorruptRune(it.callID+it.name+args) &&
			(it.settled || (it.argsDone && !it.seenItemDone))
	case itemMessage, itemReasoning:
		return it.settled
	default:
		return false
	}
}

func (it *streamItem) fieldText(field int) string {
	var b strings.Builder
	for _, key := range it.keys {
		p := it.parts[key]
		if p.field != field {
			continue
		}
		seg := p.sent.String() + p.pending.String()
		if seg == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(seg)
	}
	return b.String()
}

func (s *responsesStream) buildSplit(stop string) *app.StreamSplit {
	if s.refused || s.broken != nil || len(s.byIndex) == 0 {
		return nil
	}
	ordered := s.ordered()
	maxIdx := ordered[len(ordered)-1].index
	prefixEnd := int64(-1)
	keepTools := 0
	for idx := int64(0); idx <= maxIdx; idx++ {
		it, ok := s.byIndex[idx]
		if !ok || !it.reusable(s.searching) {
			break
		}
		prefixEnd = idx
		if it.item.Type == itemFunctionCall {
			keepTools++
		}
	}
	if keepTools == 0 {
		return nil
	}
	var keepText, keepReason strings.Builder
	var keepCalls []schema.ToolCall
	var skeletonItems []responsesItem
	canSkeleton := true
	for idx := int64(0); idx <= prefixEnd; idx++ {
		it := s.byIndex[idx]
		switch it.item.Type {
		case itemMessage:
			if t := it.fieldText(fieldContent); t != "" {
				if keepText.Len() > 0 {
					keepText.WriteString("\n\n")
				}
				keepText.WriteString(t)
			}
			if !it.settled {
				canSkeleton = false
			} else if it.known {
				skeletonItems = append(skeletonItems, it.item)
			}
		case itemReasoning:
			if t := it.fieldText(fieldReasoning); t != "" {
				if keepReason.Len() > 0 {
					keepReason.WriteString("\n\n")
				}
				keepReason.WriteString(t)
			}
			// Never replay encrypted_content from an incomplete/errored/aborted split:
			// omit the reasoning skeleton so subsequent turns do not send tainted state.
			canSkeleton = false
		case itemFunctionCall:
			liveIdx := it.call
			newOrd := len(keepCalls)
			keepCalls = append(keepCalls, schema.ToolCall{
				Index:    &liveIdx,
				ID:       it.callID,
				Type:     "function",
				Function: schema.FunctionCall{Name: it.name, Arguments: it.args.String()},
			})
			if !it.settled {
				canSkeleton = false
			} else if it.known {
				cp := it.item
				ord := newOrd
				cp.Call = &ord
				skeletonItems = append(skeletonItems, cp)
			}
		}
	}
	keep := &schema.Message{
		Role:             schema.Assistant,
		Content:          keepText.String(),
		ReasoningContent: keepReason.String(),
		ToolCalls:        keepCalls,
	}
	if s.reqID != "" || (canSkeleton && len(skeletonItems) > 0) {
		keep.Extra = map[string]any{}
		if s.reqID != "" {
			keep.Extra[codec.ExtraRequestID] = s.reqID
		}
		if canSkeleton && len(skeletonItems) > 0 {
			keep.Extra[responsesItemsKey] = responsesItems{Items: skeletonItems}
		}
	}
	var remText, remReason strings.Builder
	var remCalls []schema.ToolCall
	for _, it := range ordered {
		if it.index <= prefixEnd {
			continue
		}
		if t := it.fieldText(fieldContent); t != "" {
			if remText.Len() > 0 {
				remText.WriteString("\n\n")
			}
			remText.WriteString(t)
		}
		if t := it.fieldText(fieldReasoning); t != "" {
			if remReason.Len() > 0 {
				remReason.WriteString("\n\n")
			}
			remReason.WriteString(t)
		}
		if it.item.Type == itemFunctionCall && it.call >= 0 {
			liveIdx := it.call
			remCalls = append(remCalls, schema.ToolCall{
				Index:    &liveIdx,
				ID:       it.callID,
				Type:     "function",
				Function: schema.FunctionCall{Name: it.name, Arguments: it.args.String()},
			})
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

// finishReason is refusal when the reply refused (taking precedence over tool
// calls so safety refusals never execute tools), tool_calls when it called a
// tool, else stop.
func (s *responsesStream) finishReason() string {
	refused, answered := s.refused, s.answered
	for _, it := range s.byIndex {
		for _, c := range it.item.Content {
			switch {
			case c.Type == contentRefusal:
				refused = true
			case c.Text != "":
				answered = true
			}
		}
	}
	if refused && (!answered || s.calls > 0) {
		return "refusal"
	}
	if s.calls > 0 {
		return "tool_calls"
	}
	return "stop"
}

// skeleton is the known items in output order, when each was settled: a
// reply whose final form of some item never arrived keeps no skeleton, and
// the next turn sends back what was shown instead of a hollow item.
func (s *responsesStream) skeleton() ([]responsesItem, bool) {
	var out []responsesItem
	for _, it := range s.ordered() {
		if !it.known {
			continue
		}
		if !it.settled {
			return nil, false
		}
		out = append(out, it.item)
	}
	return out, len(out) > 0
}

// responsesUsage is a reply's usage, its counts read by usageCounts.
func responsesUsage(u responses.ResponseUsage) (*schema.TokenUsage, error) {
	var c codec.UsageCounts
	out := &schema.TokenUsage{
		PromptTokens: c.Count(u.JSON.InputTokens.Raw()),
		PromptTokenDetails: schema.PromptTokenDetails{
			CachedTokens:     c.Count(u.InputTokensDetails.JSON.CachedTokens.Raw()),
			CacheWriteTokens: c.Count(u.InputTokensDetails.JSON.CacheWriteTokens.Raw())},
		CompletionTokens: c.Count(u.JSON.OutputTokens.Raw()),
		CompletionTokensDetails: schema.CompletionTokensDetails{
			ReasoningTokens: c.Count(u.OutputTokensDetails.JSON.ReasoningTokens.Raw())},
		TotalTokens: c.Count(u.JSON.TotalTokens.Raw()),
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// responseMessage is a non-streamed reply as one message, through the same
// settling as a stream's end. A reply that failed after billing reports its
// usage with the error, for the attempt to settle once. When replaced is true
// (invalid UTF-8 was scrubbed from the raw JSON), reasoning encrypted_content
// is tainted and stripped from the stored skeleton.
func responseMessage(r *responses.Response, searching, replaced bool) (*schema.Message, error) {
	var chunks []*schema.Message
	s := newResponsesStream(func(m *schema.Message) { chunks = append(chunks, m) }, searching)
	if replaced {
		for i, u := range r.Output {
			if u.Type == itemReasoning {
				it := s.item(int64(i))
				it.corrupt = true
				it.settled = false
			}
		}
	}
	err := s.terminal(*r, string(r.Status))
	out, cerr := schema.ConcatMessages(chunks)
	if cerr != nil {
		return nil, fmt.Errorf("protocol: responses reply does not join: %w", cerr)
	}
	if err != nil {
		u := schema.TokenUsage{}
		if out.ResponseMeta != nil && out.ResponseMeta.Usage != nil {
			u = *out.ResponseMeta.Usage
		}
		return nil, &app.UsageError{Usage: u, Err: err}
	}
	return out, nil
}
