package msg

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
)

func TestToWireRejects(t *testing.T) {
	foreign := "https://example.com/a.png"
	cases := []struct {
		name string
		n    Node
	}{
		{"system", Node{Msg: &llm.Message{Role: llm.System, Content: "x"}}},
		{"unknown role", Node{Msg: &llm.Message{Role: "critic"}}},
		{"kind contradicts role", Node{Meta: NodeMeta{Kind: wire.RoleTool}, Msg: &llm.Message{Role: llm.User}}},
		{"injection from assistant", Node{Meta: NodeMeta{Kind: wire.RoleInjection}, Msg: &llm.Message{Role: llm.Assistant}}},
		{"is error on user", Node{Meta: NodeMeta{IsError: true}, Msg: &llm.Message{Role: llm.User}}},
		{"status on user", Node{Meta: NodeMeta{Status: wire.ToolCancelled, IsError: true}, Msg: &llm.Message{Role: llm.User}}},
		{"interrupted without is error", Node{Meta: NodeMeta{Status: wire.ToolInterrupted},
			Msg: &llm.Message{Role: llm.Tool, ToolCallID: "c"}}},
		{"status ok spelled out", Node{Meta: NodeMeta{Status: wire.ToolOK}, Msg: &llm.Message{Role: llm.Tool, ToolCallID: "c"}}},
		{"spill on assistant", Node{Meta: NodeMeta{Spill: &tool.SpillRef{}}, Msg: &llm.Message{Role: llm.Assistant}}},
		{"foreign url", Node{Msg: &llm.Message{Role: llm.User, UserInputMultiContent: []llm.MessageInputPart{
			{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{
				MessagePartCommon: llm.MessagePartCommon{URL: &foreign}}}}}}},
		{"audio", Node{Msg: &llm.Message{Role: llm.User, UserInputMultiContent: []llm.MessageInputPart{
			{Type: llm.ChatMessagePartTypeAudioURL}}}}},
		{"content and multi", Node{Msg: &llm.Message{Role: llm.User, Content: "x",
			UserInputMultiContent: []llm.MessageInputPart{{Type: llm.ChatMessagePartTypeText, Text: "y"}}}}},
		{"tool calls on user", Node{Msg: &llm.Message{Role: llm.User, ToolCalls: []llm.ToolCall{{ID: "c"}}}}},
		{"assistant both forms", Node{Msg: &llm.Message{Role: llm.Assistant, Content: "x",
			AssistantGenMultiContent: []llm.MessageOutputPart{{Type: llm.ChatMessagePartTypeText, Text: "y"}}}}},
		{"assistant input content", Node{Msg: &llm.Message{Role: llm.Assistant,
			UserInputMultiContent: []llm.MessageInputPart{{Type: llm.ChatMessagePartTypeText}}}}},
		{"assistant audio", Node{Msg: &llm.Message{Role: llm.Assistant,
			AssistantGenMultiContent: []llm.MessageOutputPart{{Type: llm.ChatMessagePartTypeAudioURL}}}}},
		{"tool without call id", Node{Msg: &llm.Message{Role: llm.Tool, Content: "x"}}},
		{"tool with reasoning", Node{Msg: &llm.Message{Role: llm.Tool, ToolCallID: "c", ReasoningContent: "r"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.n.ID = "n"
			if _, err := ToWire(newRegistry(t), c.n); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("err = %v, want ErrUnsupported", err)
			}
		})
	}
}

func TestFromWireRejects(t *testing.T) {
	cases := []struct {
		name string
		n    wire.Node
	}{
		{"unknown role", wire.Node{Role: "system"}},
		{"tool without result", wire.Node{Role: wire.RoleTool}},
		{"tool starting with text", wire.Node{Role: wire.RoleTool, Parts: wire.Parts{wire.Text{Text: "x"}}}},
		{"result in user content", wire.Node{Role: wire.RoleUser,
			Parts: wire.Parts{wire.Text{Text: "a"}, wire.ToolResult{CallID: "c"}}}},
		{"reasoning in user content", wire.Node{Role: wire.RoleUser, Parts: wire.Parts{wire.Reasoning{Text: "r"}}}},
		{"file in assistant content", wire.Node{Role: wire.RoleAssistant, Parts: wire.Parts{wire.File{Key: "k"}}}},
		{"result in assistant content", wire.Node{Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolResult{}}}},
		{"two results", wire.Node{Role: wire.RoleTool, Parts: wire.Parts{
			wire.ToolResult{CallID: "c1"}, wire.ToolResult{CallID: "c2"}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.n.ID = "n"
			if _, err := FromWire(newRegistry(t), c.n); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("err = %v, want ErrUnsupported", err)
			}
		})
	}
}

func TestExtraCodecFailure(t *testing.T) {
	r := newRegistry(t)
	_, err := ToWire(r, Node{ID: "n", Msg: &llm.Message{Role: llm.Assistant, Extra: map[string]any{"thought": 1}}})
	if err == nil {
		t.Fatal("wrongly typed registered Extra was stored")
	}
}
