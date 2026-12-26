package gemini

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func TestGeminiSalvageSignaturesAndTailImage(t *testing.T) {
	t.Parallel()
	t.Run("duplicate raw IDs dual-write legacy gemini_call_signatures by rewritten public ID", func(t *testing.T) {
		r := wire.NewRegistry()
		for _, e := range Extras() {
			if err := r.Register(e.Key, e.Codec); err != nil {
				t.Fatal(err)
			}
		}
		sigA, sigB := []byte("sig-a"), []byte("sig-b")
		m := &schema.Message{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{
				{ID: "dup", Function: schema.FunctionCall{Name: "Read", Arguments: `{"p":"1"}`}},
				{ID: "dup", Function: schema.FunctionCall{Name: "Read", Arguments: `{"p":"2"}`}},
			},
			Extra: map[string]any{
				codec.OriginKey:   "ch/gem",
				geminiCallSigList: [][]byte{sigA, sigB},
			},
		}
		// Simulate barrier.go public ID rewrite for duplicate IDs.
		m.ToolCalls[1].ID = "mochy_call_n1_1"
		wn, err := msg.ToWire(r, msg.Node{ID: "n1", Msg: m})
		if err != nil {
			t.Fatal(err)
		}
		if r.Dropped() != 0 {
			t.Fatalf("dropped %d extras", r.Dropped())
		}
		// Verify legacy Values map has both final public IDs for rolled-back server.
		rawLegacy, ok := wn.Extras.Values[geminiCallSignatures]
		if !ok {
			t.Fatalf("missing legacy %s in Values: %+v", geminiCallSignatures, wn.Extras)
		}
		var legacy map[string][]byte
		if err := json.Unmarshal(rawLegacy, &legacy); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(legacy["dup"], sigA) || !bytes.Equal(legacy["mochy_call_n1_1"], sigB) {
			t.Fatalf("legacy map = %v, want dup=sig-a, mochy_call_n1_1=sig-b", legacy)
		}
		// Verify new server restores positional gemini_call_sig_list and replays both signatures.
		back, err := msg.FromWire(r, wn)
		if err != nil {
			t.Fatal(err)
		}
		content, err := geminiAssistant(back.Msg)
		if err != nil {
			t.Fatal(err)
		}
		if len(content.Parts) != 2 ||
			!bytes.Equal(content.Parts[0].ThoughtSignature, sigA) ||
			!bytes.Equal(content.Parts[1].ThoughtSignature, sigB) {
			t.Fatalf("replayed parts sigs mismatch: %+v", content.Parts)
		}
	})

	t.Run("same-frame image with incomplete call goes conservatively into Remnant", func(t *testing.T) {
		b64 := "iVBORw0KGgo="
		idx0, idx1 := 0, 1
		var st geminiSplitState
		st.observeChunk(geminiChunk{
			parts: []schema.MessageOutputPart{
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageOutputImage{
					MessagePartCommon: schema.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"},
				}},
			},
			partSigs: [][]byte{nil},
			calls: []schema.ToolCall{
				{Index: &idx0, ID: "c0", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
				{Index: &idx1, ID: "c1", Function: schema.FunctionCall{Name: "Write", Arguments: `{"x`}},
			},
			callSigList: [][]byte{nil, nil},
		})
		sp := st.buildSplit("MAX_TOKENS")
		if sp == nil || sp.Keep == nil || sp.Remnant == nil {
			t.Fatalf("want Keep+Remnant, got %+v", sp)
		}
		if len(sp.Keep.ToolCalls) != 1 || len(sp.Keep.AssistantGenMultiContent) != 0 {
			t.Fatalf("Keep should have [c0] and 0 same-frame images: %+v", sp.Keep)
		}
		if len(sp.Remnant.ToolCalls) != 1 || len(sp.Remnant.AssistantGenMultiContent) != 1 {
			t.Fatalf("Remnant should hold [c1] and the same-frame image: %+v", sp.Remnant)
		}
	})

	t.Run("filtered finish reasons block salvage and suppress trailing read error", func(t *testing.T) {
		for _, reason := range []string{"SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII"} {
			var emitted []*schema.Message
			s := &geminiStream{emit: func(m *schema.Message) { emitted = append(emitted, m) }}
			chunk := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"Write","args":{}}}]},"finishReason":"` + reason + `"}]}`
			if _, err := s.handle([]byte(chunk)); err != nil {
				t.Fatalf("%s: handle err: %v", reason, err)
			}
			if !s.onAbort() {
				t.Fatalf("%s: filtered onAbort must return true to suppress trailing read error", reason)
			}
			var gotFinish string
			for _, m := range emitted {
				if m.ResponseMeta != nil && m.ResponseMeta.FinishReason != "" {
					gotFinish = m.ResponseMeta.FinishReason
				}
				if _, hasSplit := m.Extra[app.StreamSplitKey]; hasSplit {
					t.Fatalf("%s: filtered finish must not emit split", reason)
				}
			}
			if gotFinish != reason {
				t.Fatalf("%s: got finish %q", reason, gotFinish)
			}
		}
	})
}

func TestGeminiSalvageReviewRegressions(t *testing.T) {
	t.Parallel()
	t.Run("gemini cross-frame calls assign monotonic Index and empty sig slot does not borrow legacy map", func(t *testing.T) {
		var emitted []*schema.Message
		gs := &geminiStream{emit: func(m *schema.Message) { emitted = append(emitted, m) }}
		for _, ev := range []string{
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"Read","args":{"p":"1"}},"thoughtSignature":"c2lnMA=="}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"Read","args":{"p":"2"}}}]}}]}`,
		} {
			if _, err := gs.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		// Inject a third chunk carrying invalid UTF-8 in args, then abort.
		rawBad := append(append([]byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"Write","args":{"p":"`), 0xff), []byte(`"}}}]}}]}`)...)
		if _, err := gs.handle(rawBad); err != nil {
			t.Fatal(err)
		}
		if len(emitted) != 3 {
			t.Fatalf("emitted %d frames, want 3", len(emitted))
		}
		if *emitted[0].ToolCalls[0].Index != 0 || *emitted[1].ToolCalls[0].Index != 1 || *emitted[2].ToolCalls[0].Index != 2 {
			t.Fatalf("live chunk indices = %d,%d,%d; want 0,1,2", *emitted[0].ToolCalls[0].Index, *emitted[1].ToolCalls[0].Index, *emitted[2].ToolCalls[0].Index)
		}
		if gs.onAbort() {
			t.Fatal("non-filtered abort must return false")
		}
		sp, _ := emitted[len(emitted)-1].Extra[app.StreamSplitKey].(*app.StreamSplit)
		if sp == nil || sp.Keep == nil || len(sp.Keep.ToolCalls) != 2 {
			t.Fatalf("want Keep=[0,1], got %+v", sp)
		}
		if *sp.Keep.ToolCalls[0].Index != 0 || *sp.Keep.ToolCalls[1].Index != 1 {
			t.Fatalf("Keep indices = %d,%d; want 0,1", *sp.Keep.ToolCalls[0].Index, *sp.Keep.ToolCalls[1].Index)
		}
		if sp.Remnant == nil || len(sp.Remnant.ToolCalls) != 1 || sp.Remnant.ToolCalls[0].Function.Name != "Write" {
			t.Fatalf("U+FFFD call 2 must go to Remnant: %+v", sp.Remnant)
		}
		// Even with duplicate IDs and a populated legacy map, slot 1 (nil in sigList) must NOT borrow sig0!
		dupKeep := *sp.Keep
		dupKeep.ToolCalls = []schema.ToolCall{
			{ID: "dup", Function: sp.Keep.ToolCalls[0].Function},
			{ID: "dup", Function: sp.Keep.ToolCalls[1].Function},
		}
		dupKeep.Extra = map[string]any{
			geminiCallSigList:    [][]byte{[]byte("sig0"), nil},
			geminiCallSignatures: map[string][]byte{"dup": []byte("sig0")},
		}
		content, err := geminiAssistant(&dupKeep)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(content.Parts[0].ThoughtSignature, []byte("sig0")) {
			t.Fatalf("call 0 missing sig0: %+v", content.Parts[0])
		}
		if len(content.Parts[1].ThoughtSignature) != 0 {
			t.Fatalf("empty sig slot 1 borrowed sig0: %+v", content.Parts[1])
		}
	})

}
