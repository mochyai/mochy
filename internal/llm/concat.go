package llm

import (
	"fmt"
	"maps"
	"reflect"
	"sort"
	"strings"
	"time"
)

// ConcatMessages merges stream chunks into a single message.
//
// TokenUsage is merged with snapshot-side replacement (not per-field max) so
// later frames may revise either the prompt or output side downward while
// preserving the other side on one-sided frames.
func ConcatMessages(msgs []*Message) (*Message, error) {
	var (
		contents                      []string
		contentLen                    int
		reasoningContents             []string
		reasoningContentLen           int
		toolCalls                     []ToolCall
		assistantGenMultiContentParts []MessageOutputPart
		userInputMultiContentParts    []MessageInputPart
		extraList                     = make([]map[string]any, 0, len(msgs))
		ret                           Message
	)

	for idx, msg := range msgs {
		if msg == nil {
			return nil, fmt.Errorf("unexpected nil chunk in message stream, index: %d", idx)
		}

		if msg.Role != "" {
			if ret.Role == "" {
				ret.Role = msg.Role
			} else if ret.Role != msg.Role {
				return nil, fmt.Errorf("cannot concat messages with different roles: '%s' '%s'", ret.Role, msg.Role)
			}
		}

		if msg.Name != "" {
			if ret.Name == "" {
				ret.Name = msg.Name
			} else if ret.Name != msg.Name {
				return nil, fmt.Errorf("cannot concat messages with different names: '%s' '%s'", ret.Name, msg.Name)
			}
		}

		if msg.ToolCallID != "" {
			if ret.ToolCallID == "" {
				ret.ToolCallID = msg.ToolCallID
			} else if ret.ToolCallID != msg.ToolCallID {
				return nil, fmt.Errorf("cannot concat messages with different toolCallIDs: '%s' '%s'", ret.ToolCallID, msg.ToolCallID)
			}
		}

		if msg.ToolName != "" {
			if ret.ToolName == "" {
				ret.ToolName = msg.ToolName
			} else if ret.ToolName != msg.ToolName {
				return nil, fmt.Errorf("cannot concat messages with different toolNames: '%s' '%s'", ret.ToolName, msg.ToolName)
			}
		}

		if msg.Content != "" {
			contents = append(contents, msg.Content)
			contentLen += len(msg.Content)
		}
		if msg.ReasoningContent != "" {
			reasoningContents = append(reasoningContents, msg.ReasoningContent)
			reasoningContentLen += len(msg.ReasoningContent)
		}
		if len(msg.ToolCalls) > 0 {
			toolCalls = append(toolCalls, msg.ToolCalls...)
		}
		if len(msg.Extra) > 0 {
			extraList = append(extraList, msg.Extra)
		}
		if len(msg.AssistantGenMultiContent) > 0 {
			assistantGenMultiContentParts = append(assistantGenMultiContentParts, msg.AssistantGenMultiContent...)
		}
		if len(msg.UserInputMultiContent) > 0 {
			userInputMultiContentParts = append(userInputMultiContentParts, msg.UserInputMultiContent...)
		}

		if msg.ResponseMeta != nil {
			if ret.ResponseMeta == nil {
				ret.ResponseMeta = &ResponseMeta{}
			}
			if msg.ResponseMeta.FinishReason != "" {
				ret.ResponseMeta.FinishReason = msg.ResponseMeta.FinishReason
			}
			if msg.ResponseMeta.Usage != nil {
				if ret.ResponseMeta.Usage == nil {
					ret.ResponseMeta.Usage = &TokenUsage{}
				}
				MergeTokenUsage(ret.ResponseMeta.Usage, msg.ResponseMeta.Usage)
			}
		}
	}

	if len(contents) > 0 {
		ret.Content = joinStrings(contents, contentLen)
	}
	if len(reasoningContents) > 0 {
		ret.ReasoningContent = joinStrings(reasoningContents, reasoningContentLen)
	}
	if len(toolCalls) > 0 {
		merged, err := concatToolCalls(toolCalls)
		if err != nil {
			return nil, err
		}
		ret.ToolCalls = merged
	}
	if len(extraList) > 0 {
		extra, err := concatExtra(extraList)
		if err != nil {
			return nil, fmt.Errorf("failed to concat message's extra: %w", err)
		}
		if len(extra) > 0 {
			ret.Extra = extra
		}
	}
	if len(assistantGenMultiContentParts) > 0 {
		merged, err := concatAssistantMultiContent(assistantGenMultiContentParts)
		if err != nil {
			return nil, fmt.Errorf("failed to concat message's assistant multicontent: %w", err)
		}
		ret.AssistantGenMultiContent = merged
	}
	if len(userInputMultiContentParts) > 0 {
		ret.UserInputMultiContent = concatUserMultiContent(userInputMultiContentParts)
	}

	return &ret, nil
}

// MergeTokenUsage folds one snapshot usage report into dst. Frames are
// snapshots, not deltas, and upstreams may revise either side downward on a
// later frame. Each side is replaced whole from the latest frame that reports
// it so counts from two frames are never mixed within a side. When an
// output-only frame revises output or reasoning down, a stale prior total is
// cleared (or replaced when no prompt was reported and the new total is
// strictly lower); otherwise a non-falling output-only frame adopts a higher
// reported total so complete zero-prompt reports keep their total.
func MergeTokenUsage(dst, src *TokenUsage) {
	if src == nil {
		return
	}
	prompt := src.PromptTokens > 0
	output := src.CompletionTokens > 0 || src.CompletionTokensDetails.ReasoningTokens > 0
	if !prompt && !output {
		return
	}
	if prompt {
		dst.PromptTokens = src.PromptTokens
		dst.PromptTokenDetails = src.PromptTokenDetails
		dst.TotalTokens = src.TotalTokens
	} else if src.CompletionTokens < dst.CompletionTokens ||
		src.CompletionTokensDetails.ReasoningTokens < dst.CompletionTokensDetails.ReasoningTokens {
		if dst.PromptTokens == 0 && src.TotalTokens > 0 && src.TotalTokens < dst.TotalTokens {
			dst.TotalTokens = src.TotalTokens
		} else {
			dst.TotalTokens = 0
		}
	} else if src.TotalTokens > dst.TotalTokens {
		dst.TotalTokens = src.TotalTokens
	}
	if output {
		dst.CompletionTokens = src.CompletionTokens
		dst.CompletionTokensDetails = src.CompletionTokensDetails
	}
	dst.TotalTokens = max(dst.TotalTokens, dst.PromptTokens+dst.CompletionTokens)
}

func joinStrings(parts []string, totalLen int) string {
	var sb strings.Builder
	sb.Grow(totalLen)
	for _, s := range parts {
		sb.WriteString(s)
	}
	return sb.String()
}

func concatToolCalls(chunks []ToolCall) ([]ToolCall, error) {
	var merged []ToolCall
	byIndex := make(map[int][]int)
	for i := range chunks {
		if chunks[i].Index == nil {
			merged = append(merged, chunks[i])
			continue
		}
		idx := *chunks[i].Index
		byIndex[idx] = append(byIndex[idx], i)
	}

	var args strings.Builder
	for _, positions := range byIndex {
		toolCall := chunks[positions[0]]
		args.Reset()
		var toolID, toolType, toolName string
		var extraList []map[string]any
		for _, pos := range positions {
			chunk := chunks[pos]
			if chunk.ID != "" {
				if toolID == "" {
					toolID = chunk.ID
				} else if toolID != chunk.ID {
					return nil, fmt.Errorf("cannot concat ToolCalls with different tool id: '%s' '%s'", toolID, chunk.ID)
				}
			}
			if chunk.Type != "" {
				if toolType == "" {
					toolType = chunk.Type
				} else if toolType != chunk.Type {
					return nil, fmt.Errorf("cannot concat ToolCalls with different tool type: '%s' '%s'", toolType, chunk.Type)
				}
			}
			if chunk.Function.Name != "" {
				if toolName == "" {
					toolName = chunk.Function.Name
				} else if toolName != chunk.Function.Name {
					return nil, fmt.Errorf("cannot concat ToolCalls with different tool name: '%s' '%s'", toolName, chunk.Function.Name)
				}
			}
			if chunk.Function.Arguments != "" {
				args.WriteString(chunk.Function.Arguments)
			}
			if len(chunk.Extra) > 0 {
				extraList = append(extraList, chunk.Extra)
			}
		}
		toolCall.ID = toolID
		toolCall.Type = toolType
		toolCall.Function.Name = toolName
		toolCall.Function.Arguments = args.String()
		extra, err := concatOptionalExtra(extraList, "tool call extra")
		if err != nil {
			return nil, err
		}
		toolCall.Extra = extra
		merged = append(merged, toolCall)
	}

	if len(merged) > 1 {
		sort.SliceStable(merged, func(i, j int) bool {
			iVal, jVal := merged[i].Index, merged[j].Index
			if iVal == nil && jVal == nil {
				return false
			}
			if iVal == nil {
				return true
			}
			if jVal == nil {
				return false
			}
			return *iVal < *jVal
		})
	}
	return merged, nil
}

func concatAssistantMultiContent(parts []MessageOutputPart) ([]MessageOutputPart, error) {
	if len(parts) == 0 {
		return parts, nil
	}
	var groups [][]MessageOutputPart
	cur := []MessageOutputPart{parts[0]}
	for i := 1; i < len(parts); i++ {
		if canMergeOutputParts(cur[0], parts[i]) {
			cur = append(cur, parts[i])
		} else {
			groups = append(groups, cur)
			cur = []MessageOutputPart{parts[i]}
		}
	}
	groups = append(groups, cur)

	merged := make([]MessageOutputPart, 0, len(groups))
	for _, g := range groups {
		part, err := mergeOutputPartGroup(g)
		if err != nil {
			return nil, err
		}
		merged = append(merged, part)
	}
	return merged, nil
}

func canMergeOutputParts(current, next MessageOutputPart) bool {
	if current.Type != next.Type || !isMergeableOutputPartType(current) {
		return false
	}
	if current.StreamingMeta != nil && next.StreamingMeta != nil {
		return current.StreamingMeta.Index == next.StreamingMeta.Index
	}
	return current.StreamingMeta == nil && next.StreamingMeta == nil
}

func isMergeableOutputPartType(part MessageOutputPart) bool {
	switch part.Type {
	case ChatMessagePartTypeText, ChatMessagePartTypeReasoning:
		return true
	case ChatMessagePartTypeAudioURL:
		return part.Audio != nil && part.Audio.Base64Data != nil && part.Audio.URL == nil
	default:
		return false
	}
}

func mergeOutputPartGroup(group []MessageOutputPart) (MessageOutputPart, error) {
	if len(group) == 1 {
		return group[0], nil
	}
	first := group[0]
	switch first.Type {
	case ChatMessagePartTypeText:
		return mergeOutputTextParts(group)
	case ChatMessagePartTypeReasoning:
		return mergeOutputReasoningParts(group)
	case ChatMessagePartTypeAudioURL:
		return mergeOutputAudioParts(group)
	default:
		return first, nil
	}
}

func mergeOutputTextParts(group []MessageOutputPart) (MessageOutputPart, error) {
	var sb strings.Builder
	extraList := make([]map[string]any, 0, len(group))
	for _, part := range group {
		sb.WriteString(part.Text)
		if len(part.Extra) > 0 {
			extraList = append(extraList, part.Extra)
		}
	}
	extra, err := concatOptionalExtra(extraList, "text part extra")
	if err != nil {
		return MessageOutputPart{}, err
	}
	return MessageOutputPart{
		Type:          ChatMessagePartTypeText,
		Text:          sb.String(),
		Extra:         extra,
		StreamingMeta: group[0].StreamingMeta,
	}, nil
}

func mergeOutputReasoningParts(group []MessageOutputPart) (MessageOutputPart, error) {
	var sb strings.Builder
	var signature string
	extraList := make([]map[string]any, 0, len(group))
	for _, part := range group {
		if part.Reasoning != nil {
			sb.WriteString(part.Reasoning.Text)
			if part.Reasoning.Signature != "" {
				signature = part.Reasoning.Signature
			}
		}
		if len(part.Extra) > 0 {
			extraList = append(extraList, part.Extra)
		}
	}
	extra, err := concatOptionalExtra(extraList, "reasoning part extra")
	if err != nil {
		return MessageOutputPart{}, err
	}
	return MessageOutputPart{
		Type:          ChatMessagePartTypeReasoning,
		Reasoning:     &MessageOutputReasoning{Text: sb.String(), Signature: signature},
		Extra:         extra,
		StreamingMeta: group[0].StreamingMeta,
	}, nil
}

func mergeOutputAudioParts(group []MessageOutputPart) (MessageOutputPart, error) {
	var b64 strings.Builder
	var mimeType string
	audioExtras := make([]map[string]any, 0, len(group))
	partExtras := make([]map[string]any, 0, len(group))
	for _, part := range group {
		if part.Audio.Base64Data != nil {
			b64.WriteString(*part.Audio.Base64Data)
		}
		if mimeType == "" {
			mimeType = part.Audio.MIMEType
		}
		if len(part.Audio.Extra) > 0 {
			audioExtras = append(audioExtras, part.Audio.Extra)
		}
		if len(part.Extra) > 0 {
			partExtras = append(partExtras, part.Extra)
		}
	}
	audioExtra, err := concatOptionalExtra(audioExtras, "audio extra")
	if err != nil {
		return MessageOutputPart{}, err
	}
	partExtra, err := concatOptionalExtra(partExtras, "audio part extra")
	if err != nil {
		return MessageOutputPart{}, err
	}
	data := b64.String()
	return MessageOutputPart{
		Type: ChatMessagePartTypeAudioURL,
		Audio: &MessageOutputAudio{
			MessagePartCommon: MessagePartCommon{
				Base64Data: &data,
				MIMEType:   mimeType,
				Extra:      audioExtra,
			},
		},
		Extra:         partExtra,
		StreamingMeta: group[0].StreamingMeta,
	}, nil
}

func concatUserMultiContent(parts []MessageInputPart) []MessageInputPart {
	if len(parts) == 0 {
		return parts
	}
	merged := make([]MessageInputPart, 0, len(parts))
	for i := 0; i < len(parts); {
		if parts[i].Type != ChatMessagePartTypeText {
			merged = append(merged, parts[i])
			i++
			continue
		}
		end := i + 1
		for end < len(parts) && parts[end].Type == ChatMessagePartTypeText {
			end++
		}
		if end == i+1 {
			merged = append(merged, parts[i])
		} else {
			var sb strings.Builder
			for k := i; k < end; k++ {
				sb.WriteString(parts[k].Text)
			}
			merged = append(merged, MessageInputPart{Type: ChatMessagePartTypeText, Text: sb.String()})
		}
		i = end
	}
	return merged
}

func concatOptionalExtra(extraList []map[string]any, label string) (map[string]any, error) {
	if len(extraList) == 0 {
		return nil, nil
	}
	extra, err := concatExtra(extraList)
	if err != nil {
		return nil, fmt.Errorf("failed to concat %s: %w", label, err)
	}
	return extra, nil
}

// concatExtra clones a single map and recursively merges multiple maps:
// strings concatenate, nested maps merge recursively, slices append, and
// common scalar types keep their last value.
func concatExtra(extraList []map[string]any) (map[string]any, error) {
	if len(extraList) == 1 {
		return maps.Clone(extraList[0]), nil
	}
	grouped := make(map[string][]any)
	for _, m := range extraList {
		for k, v := range m {
			grouped[k] = append(grouped[k], v)
		}
	}
	out := make(map[string]any, len(grouped))
	for k, vals := range grouped {
		if len(vals) == 1 {
			out[k] = vals[0]
			continue
		}
		merged, err := concatExtraValues(vals)
		if err != nil {
			return nil, fmt.Errorf("key %q: %w", k, err)
		}
		out[k] = merged
	}
	return out, nil
}

func concatExtraValues(vals []any) (any, error) {
	typ := reflect.TypeOf(vals[0])
	if typ == nil {
		for _, v := range vals[1:] {
			if v != nil {
				return nil, fmt.Errorf("unexpected extra value type: got %T, expected <nil>", v)
			}
		}
		return nil, nil
	}
	for _, v := range vals[1:] {
		if reflect.TypeOf(v) != typ {
			return nil, fmt.Errorf("unexpected extra value type: got %T, expected %s", v, typ)
		}
	}

	if typ == reflect.TypeOf(map[string]any(nil)) {
		nested := make([]map[string]any, len(vals))
		for i, v := range vals {
			nested[i] = v.(map[string]any)
		}
		return concatExtra(nested)
	}
	if typ.Kind() == reflect.String && typ == reflect.TypeOf("") {
		var sb strings.Builder
		for _, v := range vals {
			sb.WriteString(v.(string))
		}
		return sb.String(), nil
	}
	if typ.Kind() == reflect.Slice {
		var total int
		for _, v := range vals {
			total += reflect.ValueOf(v).Len()
		}
		out := reflect.MakeSlice(typ, 0, total)
		for _, v := range vals {
			out = reflect.AppendSlice(out, reflect.ValueOf(v))
		}
		return out.Interface(), nil
	}
	if isLastWinsScalar(vals[0]) {
		return vals[len(vals)-1], nil
	}

	// For other types, allow at most one non-zero value.
	var picked any
	for _, v := range vals {
		if !reflect.ValueOf(v).IsZero() {
			if picked != nil {
				return nil, fmt.Errorf("cannot concat multiple non-zero values of type %s", typ)
			}
			picked = v
		}
	}
	if picked != nil {
		return picked, nil
	}
	return vals[0], nil
}

func isLastWinsScalar(v any) bool {
	switch v.(type) {
	case bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64,
		time.Time, time.Duration:
		return true
	default:
		return false
	}
}
