package gemini

import (
	"slices"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// syncGeminiCallSignatures dual-writes the legacy call-ID map from the
// positional signature list using the final committed tool call IDs so a
// rolled-back binary that only reads gemini_call_signatures still finds them.
func syncGeminiCallSignatures(v any, callIDs []string, values map[string]any) {
	list, ok := v.([][]byte)
	if !ok {
		return
	}
	seen := map[string]int{}
	for _, id := range callIDs {
		if id != "" {
			seen[id]++
		}
	}
	sigs := map[string][]byte{}
	for i, id := range callIDs {
		if i < len(list) && len(list[i]) > 0 && id != "" && seen[id] == 1 {
			sigs[id] = list[i]
		}
	}
	if len(sigs) > 0 {
		values[geminiCallSignatures] = sigs
	} else {
		delete(values, geminiCallSignatures)
	}
}

type geminiStreamCall struct {
	tc       schema.ToolCall
	sig      []byte
	complete bool
}

type geminiStreamFrame struct {
	text      string
	reasoning string
	parts     []schema.MessageOutputPart
	partSigs  [][]byte
	hasImage  bool
	topSig    []byte
	calls     []geminiStreamCall
}

type geminiSplitState struct {
	frames   []geminiStreamFrame
	filtered bool
}

func (s *geminiSplitState) observeChunk(c geminiChunk) {
	if domain.ClassifyFinish(c.finish) == domain.FinishStoppedEarly {
		s.filtered = true
	}
	f := geminiStreamFrame{
		text:      c.content,
		reasoning: c.reasoning,
		parts:     slices.Clone(c.parts),
		partSigs:  slices.Clone(c.partSigs),
		topSig:    c.streamSig(),
	}
	for _, p := range c.parts {
		if p.Type == schema.ChatMessagePartTypeImageURL || p.Image != nil {
			f.hasImage = true
			break
		}
	}
	for i, tc := range c.calls {
		var sig []byte
		if i < len(c.callSigList) {
			sig = c.callSigList[i]
		}
		complete := tc.Function.Name != "" && codec.ValidJSONObject(tc.Function.Arguments) &&
			!codec.HasCorruptRune(tc.ID+tc.Function.Name+tc.Function.Arguments)
		f.calls = append(f.calls, geminiStreamCall{tc: tc, sig: sig, complete: complete})
	}
	s.frames = append(s.frames, f)
}

func (s *geminiSplitState) allCallSigs() [][]byte {
	var list [][]byte
	hasSig := false
	for _, f := range s.frames {
		for _, c := range f.calls {
			list = append(list, c.sig)
			if len(c.sig) > 0 {
				hasSig = true
			}
		}
	}
	if !hasSig {
		return nil
	}
	return list
}

func (s *geminiSplitState) buildSplit(stop string) *app.StreamSplit {
	if s.filtered || len(s.frames) == 0 {
		return nil
	}
	var keepText, keepReason strings.Builder
	var keepParts []schema.MessageOutputPart
	var keepPartSigs [][]byte
	var keepCalls []schema.ToolCall
	var keepCallSigs [][]byte
	var keepTopSig []byte
	var remText, remReason strings.Builder
	var remParts []schema.MessageOutputPart
	var remCalls []schema.ToolCall

	cut := false
	for _, f := range s.frames {
		if cut {
			remText.WriteString(f.text)
			remReason.WriteString(f.reasoning)
			remParts = append(remParts, f.parts...)
			for _, c := range f.calls {
				remCalls = append(remCalls, c.tc)
			}
			continue
		}
		badIdx := -1
		for i, c := range f.calls {
			if !c.complete {
				badIdx = i
				break
			}
		}
		if badIdx < 0 {
			keepText.WriteString(f.text)
			keepReason.WriteString(f.reasoning)
			keepParts = append(keepParts, f.parts...)
			keepPartSigs = append(keepPartSigs, f.partSigs...)
			if keepTopSig == nil && len(f.topSig) > 0 {
				keepTopSig = f.topSig
			}
			for _, c := range f.calls {
				keepCalls = append(keepCalls, c.tc)
				keepCallSigs = append(keepCallSigs, c.sig)
			}
			continue
		}
		// Frame contains an incomplete call: keep complete calls before it,
		// and conservatively place any same-frame images into Remnant because
		// intra-frame part ordering relative to the incomplete call is unknown.
		cut = true
		if f.hasImage || badIdx == 0 {
			remParts = append(remParts, f.parts...)
			remText.WriteString(f.text)
			remReason.WriteString(f.reasoning)
		} else {
			keepText.WriteString(f.text)
			keepReason.WriteString(f.reasoning)
			keepParts = append(keepParts, f.parts...)
			keepPartSigs = append(keepPartSigs, f.partSigs...)
		}
		for _, c := range f.calls[:badIdx] {
			keepCalls = append(keepCalls, c.tc)
			keepCallSigs = append(keepCallSigs, c.sig)
		}
		for _, c := range f.calls[badIdx:] {
			remCalls = append(remCalls, c.tc)
		}
	}
	if len(keepCalls) == 0 {
		return nil
	}
	keep := &schema.Message{
		Role:                     schema.Assistant,
		Content:                  keepText.String(),
		ReasoningContent:         keepReason.String(),
		AssistantGenMultiContent: keepParts,
		ToolCalls:                keepCalls,
	}
	attachGeminiKeepSigs(keep, keepCallSigs, keepPartSigs, keepTopSig)
	var rem *schema.Message
	if remText.Len() > 0 || remReason.Len() > 0 || len(remParts) > 0 || len(remCalls) > 0 {
		rem = &schema.Message{
			Role:                     schema.Assistant,
			Content:                  remText.String(),
			ReasoningContent:         remReason.String(),
			AssistantGenMultiContent: remParts,
			ToolCalls:                remCalls,
		}
		if stop != "" {
			rem.ResponseMeta = &schema.ResponseMeta{FinishReason: stop}
		}
	}
	return &app.StreamSplit{Keep: keep, Remnant: rem}
}

func attachGeminiKeepSigs(keep *schema.Message, callSigs, partSigs [][]byte, topSig []byte) {
	if slices.ContainsFunc(callSigs, func(b []byte) bool { return len(b) > 0 }) {
		if keep.Extra == nil {
			keep.Extra = map[string]any{}
		}
		keep.Extra[geminiCallSigList] = callSigs
		ids := make([]string, len(keep.ToolCalls))
		for i, tc := range keep.ToolCalls {
			ids[i] = tc.ID
		}
		syncGeminiCallSignatures(callSigs, ids, keep.Extra)
	}
	if slices.ContainsFunc(partSigs, func(b []byte) bool { return len(b) > 0 }) {
		if keep.Extra == nil {
			keep.Extra = map[string]any{}
		}
		keep.Extra[geminiPartSignatures] = partSigs
		delete(keep.Extra, geminiSignature)
	} else if len(topSig) > 0 {
		if keep.Extra == nil {
			keep.Extra = map[string]any{}
		}
		keep.Extra[geminiSignature] = topSig
	}
}

func geminiSplitFromChunk(c geminiChunk) *app.StreamSplit {
	if len(c.calls) == 0 || domain.ClassifyFinish(c.finish) == domain.FinishStoppedEarly {
		return nil
	}
	var st geminiSplitState
	st.observeChunk(c)
	return st.buildSplit(c.finish)
}
