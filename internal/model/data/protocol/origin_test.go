package protocol

import (
	"context"
	"maps"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// echo records the input it is given and replies with fixed chunks.
type echo struct {
	got    []*schema.Message
	chunks []*schema.Message
	tools  []*schema.ToolInfo
}

func (e *echo) Generate(_ context.Context, in []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	e.got = in
	return &schema.Message{Role: schema.Assistant, Content: "x"}, nil
}

func (e *echo) Stream(_ context.Context, in []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	e.got = in
	return schema.StreamReaderFromArray(e.chunks), nil
}

func (e *echo) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return &echo{chunks: e.chunks, tools: tools}, nil
}

func TestStripForeignExtras(t *testing.T) {
	t.Parallel()
	own := &schema.Message{Role: schema.Assistant, Content: "a", Extra: map[string]any{originKey: "ch-1/m", "sig": "s1"}}
	foreign := &schema.Message{Role: schema.Assistant, Content: "b", Extra: map[string]any{originKey: "ch-2/m", "sig": "s2"}}
	unmarked := &schema.Message{Role: schema.User, Content: "c", Extra: map[string]any{"sig": "s3"}}
	plain := schema.UserMessage("d")
	input := []*schema.Message{own, foreign, unmarked, plain}
	before := maps.Clone(foreign.Extra)

	e := &echo{}
	m := &originModel{inner: e, origin: "ch-1/m"}
	if _, err := m.Generate(context.Background(), input); err != nil {
		t.Fatal(err)
	}
	if e.got[0] != own || e.got[3] != plain {
		t.Fatal("messages without foreign Extras were copied")
	}
	if e.got[1].Extra != nil || e.got[2].Extra != nil || e.got[1].Content != "b" {
		t.Fatalf("foreign Extras reached the client: %v %v", e.got[1].Extra, e.got[2].Extra)
	}
	if input[1] != foreign || !maps.Equal(foreign.Extra, before) {
		t.Fatal("caller's input was modified")
	}
	clean := []*schema.Message{own, plain}
	if _, err := m.Generate(context.Background(), clean); err != nil || &e.got[0] != &clean[0] {
		t.Fatal("input without foreign Extras was not passed through as is")
	}
}

func TestOriginOnFirstChunk(t *testing.T) {
	t.Parallel()
	e := &echo{chunks: []*schema.Message{{Role: schema.Assistant, Content: "a"},
		{Role: schema.Assistant, Content: "b", Extra: map[string]any{"k": "v"}}}}
	m, err := (&originModel{inner: e, origin: "ch-1/m"}).WithTools([]*schema.ToolInfo{{Name: "t"}})
	if err != nil || len(m.(*originModel).inner.(*echo).tools) != 1 {
		t.Fatalf("WithTools: %v", err)
	}
	sr, err := m.Stream(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var chunks []*schema.Message
	for {
		c, err := sr.Recv()
		if err != nil {
			break
		}
		chunks = append(chunks, c)
	}
	if chunks[0].Extra[originKey] != "ch-1/m" || chunks[1].Extra[originKey] != nil {
		t.Fatalf("origins %v %v", chunks[0].Extra, chunks[1].Extra)
	}
	full, err := schema.ConcatMessages(chunks)
	if err != nil || full.Extra[originKey] != "ch-1/m" || full.Extra["k"] != "v" {
		t.Fatalf("concat = %+v, %v", full, err)
	}
}

// Replies record the endpoint print beside the origin, once per stream;
// an input of this origin that records another print loses its Extras,
// and one written before prints existed is judged by origin alone.
func TestEndpointPrintGuardsReplay(t *testing.T) {
	t.Parallel()
	e := &echo{chunks: []*schema.Message{{Role: schema.Assistant, Content: "a"}, {Role: schema.Assistant, Content: "b"}}}
	m := &originModel{inner: e, origin: "ch-1/m", endpoint: "p1"}
	out, err := m.Generate(context.Background(), nil)
	if err != nil || out.Extra[endpointKey] != "p1" || out.Extra[originKey] != "ch-1/m" {
		t.Fatalf("Generate extras = %v, %v", out.Extra, err)
	}
	sr, err := m.Stream(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var marked int
	for {
		c, err := sr.Recv()
		if err != nil {
			break
		}
		if _, ok := c.Extra[endpointKey]; ok {
			marked++
		}
	}
	if marked != 1 {
		t.Fatalf("stream marked the print on %d chunks, want 1", marked)
	}

	same := &schema.Message{Role: schema.Assistant, Extra: map[string]any{originKey: "ch-1/m", endpointKey: "p1", "sig": "s1"}}
	moved := &schema.Message{Role: schema.Assistant, Extra: map[string]any{originKey: "ch-1/m", endpointKey: "p0", "sig": "s2"}}
	older := &schema.Message{Role: schema.Assistant, Extra: map[string]any{originKey: "ch-1/m", "sig": "s3"}}
	if _, err := m.Generate(context.Background(), []*schema.Message{same, moved, older}); err != nil {
		t.Fatal(err)
	}
	if e.got[0] != same || e.got[2] != older {
		t.Fatal("Extras of this origin and endpoint, or of no recorded endpoint, were removed")
	}
	if e.got[1].Extra != nil {
		t.Fatalf("Extras recorded at another endpoint reached the client: %v", e.got[1].Extra)
	}
}

func TestEndpointPrintFollowsConfiguration(t *testing.T) {
	t.Parallel()
	base := endpointPrint("openairesponses", "https://a.example/v1", "")
	cases := map[string]string{
		"other base":     endpointPrint("openairesponses", "https://b.example/v1", ""),
		"other format":   endpointPrint("openai", "https://a.example/v1", ""),
		"full endpoint":  endpointPrint("openairesponses", "https://a.example/v1", "https://a.example/v1/{model}:{method}"),
		"default (none)": endpointPrint("openairesponses", "", ""),
	}
	for name, p := range cases {
		if p == base {
			t.Errorf("%s: print equals the base print", name)
		}
	}
	if endpointPrint("openairesponses", "https://a.example/v1", "") != base {
		t.Error("the same configuration printed differently")
	}
	if endpointPrint("google", "https://x", "https://e/{model}:{method}") != endpointPrint("google", "https://y", "https://e/{model}:{method}") {
		t.Error("a full endpoint does not replace the base")
	}
	if strings.Contains(base, "example") || len(base) != 24 {
		t.Errorf("print %q is not a fixed-size digest", base)
	}
}

func TestStripForeignPreservesPublicSkeletons(t *testing.T) {
	t.Parallel()
	callIdx := 0
	foreignResp := &schema.Message{
		Role:    schema.Assistant,
		Content: "checking\n\nfinal",
		Extra: map[string]any{
			originKey:   "ch-2/m",
			endpointKey: "p2",
			"sig":       "s2",
			responsesItemsKey: responsesItems{Items: []responsesItem{
				{Type: itemReasoning, ID: "rs_1", Summary: []string{"plan"}, Encrypted: "ENC1"},
				{Type: itemMessage, ID: "msg_empty", Status: "completed", Content: []responsesContent{{Type: contentText, Text: ""}}},
				{Type: itemMessage, ID: "msg_1", Status: "completed", Phase: "commentary", Content: []responsesContent{{Type: contentText, Text: "checking"}}},
				{Type: itemFunctionCall, ID: "fc_1", Call: &callIdx},
				{Type: itemMessage, ID: "msg_2", Status: "completed", Phase: "final_answer", Content: []responsesContent{{Type: contentText, Text: "final"}}},
			}},
		},
	}
	reasoningOnly := &schema.Message{
		Role: schema.Assistant,
		Extra: map[string]any{
			originKey:         "ch-2/m",
			responsesItemsKey: responsesItems{Items: []responsesItem{{Type: itemReasoning, ID: "rs_only", Encrypted: "ENC2"}}},
		},
	}
	foreignClaude := &schema.Message{
		Role:    schema.Assistant,
		Content: "step 1\n\nstep 2",
		Extra: map[string]any{
			originKey:       "ch-2/claude",
			claudePrefixKey: "pref-1",
			claudeBlocksKey: claudeBlocks{Blocks: []claudeBlock{
				{Type: claudeKindThinking, Text: "secret", Signature: "sig-1"},
				{Type: claudeKindRedacted, Data: "redacted"},
				{Type: claudeKindText, Text: "step 1"},
				{Type: claudeKindToolUse, Call: &callIdx, CallID: "orig_id"},
				{Type: claudeKindText, Text: "step 2"},
			}},
		},
	}
	lostClaude := &schema.Message{
		Role: schema.Assistant,
		Extra: map[string]any{
			originKey:       "ch-2/claude",
			claudeBlocksKey: claudeBlocks{Lost: true},
		},
	}

	e := &echo{}
	m := &originModel{inner: e, origin: "ch-1/m", endpoint: "p1"}
	if _, err := m.Generate(context.Background(), []*schema.Message{foreignResp, reasoningOnly, foreignClaude, lostClaude}); err != nil {
		t.Fatal(err)
	}

	gotItems, ok := e.got[0].Extra[responsesItemsKey].(responsesItems)
	if !ok || len(gotItems.Items) != 3 {
		t.Fatalf("got[0] responsesItems = %#v", e.got[0].Extra)
	}
	if _, hasOrigin := e.got[0].Extra[originKey]; hasOrigin {
		t.Fatalf("foreign origin survived: %v", e.got[0].Extra)
	}
	if _, hasEP := e.got[0].Extra[endpointKey]; hasEP {
		t.Fatalf("foreign endpoint survived: %v", e.got[0].Extra)
	}
	if gotItems.Items[0].Type != itemMessage || gotItems.Items[0].ID != "" || gotItems.Items[0].Status != "" || gotItems.Items[0].Phase != "commentary" {
		t.Fatalf("item[0] = %+v, want ID/Status cleared and Phase commentary kept", gotItems.Items[0])
	}
	if gotItems.Items[1].Type != itemFunctionCall || gotItems.Items[1].ID != "" || gotItems.Items[1].Call == nil || *gotItems.Items[1].Call != 0 {
		t.Fatalf("item[1] = %+v, want call index preserved and ID cleared", gotItems.Items[1])
	}
	if gotItems.Items[2].Type != itemMessage || gotItems.Items[2].Phase != "final_answer" || gotItems.Items[2].ID != "" {
		t.Fatalf("item[2] = %+v, want final_answer preserved and ID cleared", gotItems.Items[2])
	}
	if e.got[1].Extra != nil {
		t.Fatalf("reasoning-only foreign Extra = %v, want nil", e.got[1].Extra)
	}
	gotOrder, ok := e.got[2].Extra[interleavedOrderKey].([]assistantPart)
	if !ok || len(gotOrder) != 3 || e.got[2].Extra[claudeBlocksKey] != nil {
		t.Fatalf("got[2] Extra = %#v", e.got[2].Extra)
	}
	if gotOrder[0] != (assistantPart{text: "step 1", call: -1}) ||
		gotOrder[1] != (assistantPart{call: 0}) ||
		gotOrder[2] != (assistantPart{text: "step 2", call: -1}) {
		t.Fatalf("got[2] scrubbed order = %+v", gotOrder)
	}
	if e.got[3].Extra != nil {
		t.Fatalf("lostClaude foreign Extra = %v, want nil", e.got[3].Extra)
	}
}
