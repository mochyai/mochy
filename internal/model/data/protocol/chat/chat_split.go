package chat

import (
	"cmp"
	"slices"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

type chatCallState struct {
	index    int
	id       string
	typ      string
	name     string
	args     strings.Builder
	conflict bool
	badRune  bool
}

type chatSplitState struct {
	text         strings.Builder
	reasoning    strings.Builder
	filtered     bool
	fromGenerate bool
	hasIndexed   bool
	nilIndex     bool
	nextAutoIdx  int
	calls        map[int]*chatCallState
}

func mergeAtomicField(dst *string, val string) bool {
	if val == "" {
		return true
	}
	if *dst == "" {
		*dst = val
		return true
	}
	return *dst == val
}

func (s *chatSplitState) observe(m *schema.Message, finish string) {
	if domain.ClassifyFinish(finish) == domain.FinishStoppedEarly {
		s.filtered = true
	}
	if m == nil {
		return
	}
	if m.Content != "" {
		s.text.WriteString(m.Content)
	}
	if m.ReasoningContent != "" {
		s.reasoning.WriteString(m.ReasoningContent)
	}
	if len(m.ToolCalls) == 0 {
		return
	}
	if s.calls == nil {
		s.calls = map[int]*chatCallState{}
	}
	for i, tc := range m.ToolCalls {
		var idx int
		if tc.Index != nil {
			s.hasIndexed = true
			idx = *tc.Index
			if idx >= s.nextAutoIdx {
				s.nextAutoIdx = idx + 1
			}
		} else if s.fromGenerate {
			idx = i
			if idx >= s.nextAutoIdx {
				s.nextAutoIdx = idx + 1
			}
		} else {
			// Streaming tool call without Index cannot safely be merged across
			// chunks or salvaged; assign a fresh slot per call so distinct calls
			// never collapse into slot 0 and mask missing arguments.
			s.nilIndex = true
			idx = s.nextAutoIdx
			s.nextAutoIdx++
		}
		cs, ok := s.calls[idx]
		if !ok {
			cs = &chatCallState{index: idx}
			s.calls[idx] = cs
		}
		if !mergeAtomicField(&cs.id, tc.ID) ||
			!mergeAtomicField(&cs.typ, tc.Type) ||
			!mergeAtomicField(&cs.name, tc.Function.Name) {
			cs.conflict = true
		}
		if tc.Function.Arguments != "" {
			cs.args.WriteString(tc.Function.Arguments)
		}
		if codec.HasCorruptRune(tc.ID + tc.Function.Name + tc.Function.Arguments) {
			cs.badRune = true
		}
	}
}

func (c *chatCallState) complete() bool {
	return !c.conflict && !c.badRune && c.name != "" && codec.ValidJSONObject(c.args.String())
}

func (s *chatSplitState) allCallsCompleteAndContiguous() bool {
	if s.hasIndexed && s.nilIndex {
		return false
	}
	for i := 0; i < len(s.calls); i++ {
		cs, ok := s.calls[i]
		if !ok || cs.conflict || cs.name == "" {
			return false
		}
		args := cs.args.String()
		if !codec.ValidJSONObject(args) && (!strings.ContainsRune(args, 0) || !codec.ValidJSONObject(strings.ReplaceAll(args, "\x00", `\u0000`))) {
			return false
		}
	}
	return true
}

func (s *chatSplitState) buildSplit(reqID string, interrupted bool, finish string) *app.StreamSplit {
	if s.filtered || s.nilIndex || len(s.calls) == 0 {
		return nil
	}
	var keepCalls, remCalls []schema.ToolCall
	cutoff := 0
	for {
		cs, ok := s.calls[cutoff]
		if !ok || !cs.complete() {
			break
		}
		idx := cs.index
		keepCalls = append(keepCalls, schema.ToolCall{
			Index:    &idx,
			ID:       cs.id,
			Type:     cs.typ,
			Function: schema.FunctionCall{Name: cs.name, Arguments: cs.args.String()},
		})
		cutoff++
	}
	if len(keepCalls) == 0 {
		return nil
	}
	var remKeys []int
	for idx := range s.calls {
		if idx >= cutoff {
			remKeys = append(remKeys, idx)
		}
	}
	slices.SortFunc(remKeys, cmp.Compare[int])
	for _, idx := range remKeys {
		cs := s.calls[idx]
		i := cs.index
		remCalls = append(remCalls, schema.ToolCall{
			Index:    &i,
			ID:       cs.id,
			Type:     cs.typ,
			Function: schema.FunctionCall{Name: cs.name, Arguments: cs.args.String()},
		})
	}
	keep := &schema.Message{
		Role:             schema.Assistant,
		Content:          s.text.String(),
		ReasoningContent: s.reasoning.String(),
		ToolCalls:        keepCalls,
	}
	// Keep only the response id (never OpenRouter's signed reasoning_details,
	// which binds to the full unmodified output).
	if reqID != "" {
		keep.Extra = map[string]any{codec.ExtraRequestID: reqID}
	}
	var rem *schema.Message
	if len(remCalls) > 0 {
		rem = &schema.Message{
			Role:      schema.Assistant,
			ToolCalls: remCalls,
		}
		if !interrupted && finish != "" {
			rem.ResponseMeta = &schema.ResponseMeta{FinishReason: finish}
		}
	}
	return &app.StreamSplit{Keep: keep, Remnant: rem}
}

func chatSplitFromMessage(m *schema.Message, reqID, finish string) *app.StreamSplit {
	if m == nil || len(m.ToolCalls) == 0 {
		return nil
	}
	st := &chatSplitState{fromGenerate: true}
	st.observe(m, finish)
	return st.buildSplit(reqID, false, finish)
}
