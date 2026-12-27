package protocol

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/model/data/protocol/anthropic"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/data/protocol/responses"
)

type echo struct {
	got []*llm.Message
}

func (e *echo) Generate(_ context.Context, in []*llm.Message, _ ...llm.ModelOption) (*llm.Message, error) {
	e.got = in
	return &llm.Message{Role: llm.Assistant, Content: "x"}, nil
}

func (e *echo) Stream(_ context.Context, in []*llm.Message, _ ...llm.ModelOption) (*llm.StreamReader[*llm.Message], error) {
	e.got = in
	return llm.StreamReaderFromArray([]*llm.Message(nil)), nil
}

func (e *echo) WithTools([]*llm.ToolInfo) (llm.ToolCallingChatModel, error) {
	return &echo{}, nil
}

func TestStripForeignPreservesPublicSkeletons(t *testing.T) {
	t.Parallel()
	callIdx := 0
	foreignResp := &llm.Message{
		Role:    llm.Assistant,
		Content: "checking\n\nfinal",
		Extra: map[string]any{
			codec.OriginKey:   "ch-2/m",
			codec.EndpointKey: "p2",
			"sig":             "s2",
			responses.ItemsKey: responses.Items{Items: []responses.Item{
				{Type: responses.ItemReasoning, ID: "rs_1", Summary: []string{"plan"}, Encrypted: "ENC1"},
				{Type: responses.ItemMessage, ID: "msg_empty", Status: "completed", Content: []responses.Content{{Type: responses.ContentText, Text: ""}}},
				{Type: responses.ItemMessage, ID: "msg_1", Status: "completed", Phase: "commentary", Content: []responses.Content{{Type: responses.ContentText, Text: "checking"}}},
				{Type: responses.ItemFunctionCall, ID: "fc_1", Call: &callIdx},
				{Type: responses.ItemMessage, ID: "msg_2", Status: "completed", Phase: "final_answer", Content: []responses.Content{{Type: responses.ContentText, Text: "final"}}},
			}},
		},
	}
	reasoningOnly := &llm.Message{
		Role: llm.Assistant,
		Extra: map[string]any{
			codec.OriginKey:    "ch-2/m",
			responses.ItemsKey: responses.Items{Items: []responses.Item{{Type: responses.ItemReasoning, ID: "rs_only", Encrypted: "ENC2"}}},
		},
	}
	foreignClaude := &llm.Message{
		Role:    llm.Assistant,
		Content: "step 1\n\nstep 2",
		Extra: map[string]any{
			codec.OriginKey:     "ch-2/claude",
			anthropic.PrefixKey: "pref-1",
			anthropic.BlocksKey: anthropic.Blocks{Blocks: []anthropic.Block{
				{Type: anthropic.KindThinking, Text: "secret", Signature: "sig-1"},
				{Type: anthropic.KindRedacted, Data: "redacted"},
				{Type: anthropic.KindText, Text: "step 1"},
				{Type: anthropic.KindToolUse, Call: &callIdx, CallID: "orig_id"},
				{Type: anthropic.KindText, Text: "step 2"},
			}},
		},
	}
	lostClaude := &llm.Message{
		Role: llm.Assistant,
		Extra: map[string]any{
			codec.OriginKey:     "ch-2/claude",
			anthropic.BlocksKey: anthropic.Blocks{Lost: true},
		},
	}

	e := &echo{}
	m := codec.NewOriginModel(e, "ch-1/m", "p1", publicExtraScrubbers, redundantExtras)
	if _, err := m.Generate(context.Background(), []*llm.Message{foreignResp, reasoningOnly, foreignClaude, lostClaude}); err != nil {
		t.Fatal(err)
	}

	gotItems, ok := e.got[0].Extra[responses.ItemsKey].(responses.Items)
	if !ok || len(gotItems.Items) != 3 {
		t.Fatalf("got[0] responsesItems = %#v", e.got[0].Extra)
	}
	if _, hasOrigin := e.got[0].Extra[codec.OriginKey]; hasOrigin {
		t.Fatalf("foreign origin survived: %v", e.got[0].Extra)
	}
	if _, hasEP := e.got[0].Extra[codec.EndpointKey]; hasEP {
		t.Fatalf("foreign endpoint survived: %v", e.got[0].Extra)
	}
	if gotItems.Items[0].Type != responses.ItemMessage || gotItems.Items[0].ID != "" || gotItems.Items[0].Status != "" || gotItems.Items[0].Phase != "commentary" {
		t.Fatalf("item[0] = %+v, want ID/Status cleared and Phase commentary kept", gotItems.Items[0])
	}
	if gotItems.Items[1].Type != responses.ItemFunctionCall || gotItems.Items[1].ID != "" || gotItems.Items[1].Call == nil || *gotItems.Items[1].Call != 0 {
		t.Fatalf("item[1] = %+v, want call index preserved and ID cleared", gotItems.Items[1])
	}
	if gotItems.Items[2].Type != responses.ItemMessage || gotItems.Items[2].Phase != "final_answer" || gotItems.Items[2].ID != "" {
		t.Fatalf("item[2] = %+v, want final_answer preserved and ID cleared", gotItems.Items[2])
	}
	gotRespOrder, ok := e.got[0].Extra[codec.InterleavedOrderKey].([]codec.AssistantPart)
	if !ok || len(gotRespOrder) != 3 ||
		gotRespOrder[0] != (codec.AssistantPart{Text: "checking", Call: -1}) ||
		gotRespOrder[1] != (codec.AssistantPart{Call: 0}) ||
		gotRespOrder[2] != (codec.AssistantPart{Text: "final", Call: -1}) {
		t.Fatalf("got[0] scrubbed order = %+v", gotRespOrder)
	}
	if e.got[1].Extra != nil {
		t.Fatalf("reasoning-only foreign Extra = %v, want nil", e.got[1].Extra)
	}
	gotOrder, ok := e.got[2].Extra[codec.InterleavedOrderKey].([]codec.AssistantPart)
	if !ok || len(gotOrder) != 3 || e.got[2].Extra[anthropic.BlocksKey] != nil {
		t.Fatalf("got[2] Extra = %#v", e.got[2].Extra)
	}
	if gotOrder[0] != (codec.AssistantPart{Text: "step 1", Call: -1}) ||
		gotOrder[1] != (codec.AssistantPart{Call: 0}) ||
		gotOrder[2] != (codec.AssistantPart{Text: "step 2", Call: -1}) {
		t.Fatalf("got[2] scrubbed order = %+v", gotOrder)
	}
	if e.got[3].Extra != nil {
		t.Fatalf("lostClaude foreign Extra = %v, want nil", e.got[3].Extra)
	}
}
