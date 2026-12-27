package llm

import (
	"reflect"
	"strings"
	"testing"
)

func TestConcatMessagesToolCallsAndOrder(t *testing.T) {
	i0, i1 := 0, 1
	msg, err := ConcatMessages([]*Message{
		{
			Role:             Assistant,
			ReasoningContent: "th",
			Content:          "he",
			ToolCalls: []ToolCall{
				{Index: &i1, ID: "c2", Type: "function", Function: FunctionCall{Name: "B", Arguments: `{"b":`}},
				{Index: &i0, Function: FunctionCall{Arguments: `{"a":`}},
			},
			ResponseMeta: &ResponseMeta{FinishReason: "partial"},
		},
		{
			Role:             Assistant,
			ReasoningContent: "ink",
			Content:          "llo",
			ToolCalls: []ToolCall{
				{ID: "c0", Type: "function", Function: FunctionCall{Name: "Z", Arguments: "{}"}},
				{Index: &i0, ID: "c1", Type: "function", Function: FunctionCall{Name: "A", Arguments: `1}`}},
				{Index: &i1, Function: FunctionCall{Arguments: `2}`}},
			},
			ResponseMeta: &ResponseMeta{FinishReason: "tool_calls"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Role != Assistant || msg.Content != "hello" || msg.ReasoningContent != "think" {
		t.Fatalf("merged text = %+v", msg)
	}
	if msg.ResponseMeta.FinishReason != "tool_calls" {
		t.Fatalf("FinishReason = %q, want tool_calls", msg.ResponseMeta.FinishReason)
	}
	if len(msg.ToolCalls) != 3 {
		t.Fatalf("tool calls len = %d, want 3", len(msg.ToolCalls))
	}
	// Nil index comes first, then ascending numeric index.
	if msg.ToolCalls[0].ID != "c0" || msg.ToolCalls[1].ID != "c1" || msg.ToolCalls[2].ID != "c2" {
		t.Fatalf("tool call order = %+v", msg.ToolCalls)
	}
	if msg.ToolCalls[1].Function.Arguments != `{"a":1}` || msg.ToolCalls[2].Function.Arguments != `{"b":2}` {
		t.Fatalf("tool call args = %+v", msg.ToolCalls)
	}

	// Extra attached on later chunks of the same tool call index is merged cleanly.
	mergedExtra, err := ConcatMessages([]*Message{
		{Role: Assistant, ToolCalls: []ToolCall{{Index: &i0, ID: "c1", Type: "function", Function: FunctionCall{Name: "A"}, Extra: map[string]any{"part": "p1"}}}},
		{Role: Assistant, ToolCalls: []ToolCall{{Index: &i0, Function: FunctionCall{Arguments: `{}`}, Extra: map[string]any{"part": "p2", "sig": "s1"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantTCExtra := map[string]any{"part": "p1p2", "sig": "s1"}
	if len(mergedExtra.ToolCalls) != 1 || !reflect.DeepEqual(mergedExtra.ToolCalls[0].Extra, wantTCExtra) {
		t.Fatalf("tool call Extra = %#v, want %#v", mergedExtra.ToolCalls[0].Extra, wantTCExtra)
	}

	// Conflicting tool call IDs fail.
	if _, err := ConcatMessages([]*Message{
		{Role: Assistant, ToolCalls: []ToolCall{{Index: &i0, ID: "c1"}}},
		{Role: Assistant, ToolCalls: []ToolCall{{Index: &i0, ID: "c2"}}},
	}); err == nil {
		t.Fatal("expected error for conflicting tool call IDs")
	}

	// Conflicting tool names on Tool messages report tool names (not IDs).
	_, err = ConcatMessages([]*Message{
		{Role: Tool, ToolCallID: "id1", ToolName: "Read"},
		{Role: Tool, ToolCallID: "id1", ToolName: "Edit"},
	})
	if err == nil || !strings.Contains(err.Error(), "Read") || !strings.Contains(err.Error(), "Edit") {
		t.Fatalf("toolName mismatch err = %v, want Read and Edit", err)
	}
}

func TestConcatMessagesMultiContentAndExtra(t *testing.T) {
	firstExtra := map[string]any{
		"origin": "ch1",
		"nested": map[string]any{"s": "a", "list": []string{"x"}},
		"flag":   false,
	}
	secondExtra := map[string]any{
		"origin": "ch2",
		"nested": map[string]any{"s": "b", "list": []string{"y", "z"}, "only": 1},
		"flag":   true,
	}
	msg, err := ConcatMessages([]*Message{
		{
			Role: Assistant,
			AssistantGenMultiContent: []MessageOutputPart{
				{Type: ChatMessagePartTypeReasoning, Reasoning: &MessageOutputReasoning{Text: "r1"}, StreamingMeta: &MessageStreamingMeta{Index: 0}},
				{Type: ChatMessagePartTypeReasoning, Reasoning: &MessageOutputReasoning{Text: "r2", Signature: "sig"}, StreamingMeta: &MessageStreamingMeta{Index: 0}},
				{Type: ChatMessagePartTypeReasoning, Reasoning: &MessageOutputReasoning{Text: "r3"}, StreamingMeta: &MessageStreamingMeta{Index: 1}},
				{Type: ChatMessagePartTypeText, Text: "a"},
				{Type: ChatMessagePartTypeText, Text: "b"},
				{Type: ChatMessagePartTypeImageURL, Image: &MessageOutputImage{MessagePartCommon: MessagePartCommon{MIMEType: "image/png"}}},
			},
			UserInputMultiContent: []MessageInputPart{
				{Type: ChatMessagePartTypeText, Text: "u1"},
				{Type: ChatMessagePartTypeText, Text: "u2"},
				{Type: ChatMessagePartTypeImageURL, Image: &MessageInputImage{MessagePartCommon: MessagePartCommon{MIMEType: "image/png"}}},
				{Type: ChatMessagePartTypeText, Text: "u3"},
			},
			Extra: firstExtra,
		},
		{
			Role:  Assistant,
			Extra: secondExtra,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.AssistantGenMultiContent) != 4 {
		t.Fatalf("assistant parts = %+v", msg.AssistantGenMultiContent)
	}
	if msg.AssistantGenMultiContent[0].Reasoning.Text != "r1r2" || msg.AssistantGenMultiContent[0].Reasoning.Signature != "sig" {
		t.Fatalf("merged reasoning = %+v", msg.AssistantGenMultiContent[0].Reasoning)
	}
	if msg.AssistantGenMultiContent[1].Reasoning.Text != "r3" {
		t.Fatalf("separate index reasoning = %+v", msg.AssistantGenMultiContent[1].Reasoning)
	}
	if msg.AssistantGenMultiContent[2].Text != "ab" {
		t.Fatalf("merged text = %+v", msg.AssistantGenMultiContent[2])
	}
	if len(msg.UserInputMultiContent) != 3 || msg.UserInputMultiContent[0].Text != "u1u2" || msg.UserInputMultiContent[2].Text != "u3" {
		t.Fatalf("user parts = %+v", msg.UserInputMultiContent)
	}
	wantExtra := map[string]any{
		"origin": "ch1ch2",
		"nested": map[string]any{"s": "ab", "list": []string{"x", "y", "z"}, "only": 1},
		"flag":   true,
	}
	if !reflect.DeepEqual(msg.Extra, wantExtra) {
		t.Fatalf("Extra = %#v, want %#v", msg.Extra, wantExtra)
	}

	// Single Extra map is cloned rather than aliased.
	single := map[string]any{"k": "v"}
	out, err := ConcatMessages([]*Message{{Role: Assistant, Extra: single}})
	if err != nil {
		t.Fatal(err)
	}
	out.Extra["k"] = "changed"
	if single["k"] != "v" {
		t.Fatal("single Extra map was aliased")
	}
}

func TestConcatMessagesUsageSnapshotReplacement(t *testing.T) {
	cases := []struct {
		name   string
		frames []*TokenUsage
		want   TokenUsage
	}{
		{
			name: "downward revision on prompt and output",
			frames: []*TokenUsage{
				{PromptTokens: 100, CompletionTokens: 1947, TotalTokens: 2047, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 1626}},
				{PromptTokens: 80, CompletionTokens: 768, TotalTokens: 848, PromptTokenDetails: PromptTokenDetails{CachedTokens: 60}, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 447}},
			},
			want: TokenUsage{PromptTokens: 80, CompletionTokens: 768, TotalTokens: 848, PromptTokenDetails: PromptTokenDetails{CachedTokens: 60}, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 447}},
		},
		{
			name: "output-only downward revision drops stale total",
			frames: []*TokenUsage{
				{PromptTokens: 100, CompletionTokens: 1000, TotalTokens: 1100, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 800}},
				{CompletionTokens: 400, TotalTokens: 1100, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 200}},
			},
			want: TokenUsage{PromptTokens: 100, CompletionTokens: 400, TotalTokens: 500, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 200}},
		},
		{
			name: "prompt-only frame preserves output side",
			frames: []*TokenUsage{
				{PromptTokens: 100, CompletionTokens: 25, TotalTokens: 125, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 10}},
				{PromptTokens: 100, TotalTokens: 100, PromptTokenDetails: PromptTokenDetails{CachedTokens: 80}},
			},
			want: TokenUsage{PromptTokens: 100, CompletionTokens: 25, TotalTokens: 125, PromptTokenDetails: PromptTokenDetails{CachedTokens: 80}, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 10}},
		},
		{
			name: "negative prompt is ignored",
			frames: []*TokenUsage{
				{PromptTokens: 40, CompletionTokens: 2, TotalTokens: 42},
				{PromptTokens: -5, CompletionTokens: 3, TotalTokens: 3},
			},
			want: TokenUsage{PromptTokens: 40, CompletionTokens: 3, TotalTokens: 43},
		},
		{
			name: "clears reasoning to zero when output replaces",
			frames: []*TokenUsage{
				{PromptTokens: 8, CompletionTokens: 1120, TotalTokens: 1128, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 1120}},
				{PromptTokens: 8, CompletionTokens: 321, TotalTokens: 329},
			},
			want: TokenUsage{PromptTokens: 8, CompletionTokens: 321, TotalTokens: 329},
		},
		{
			name: "zero-prompt complete report preserves reasoning total",
			frames: []*TokenUsage{
				{PromptTokens: 0, CompletionTokens: 10, TotalTokens: 14, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 4}},
			},
			want: TokenUsage{PromptTokens: 0, CompletionTokens: 10, TotalTokens: 14, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 4}},
		},
		{
			name: "zero-prompt downward revision adopts new lower total",
			frames: []*TokenUsage{
				{PromptTokens: 0, CompletionTokens: 20, TotalTokens: 28, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 8}},
				{PromptTokens: 0, CompletionTokens: 10, TotalTokens: 14, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 4}},
			},
			want: TokenUsage{PromptTokens: 0, CompletionTokens: 10, TotalTokens: 14, CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 4}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var msgs []*Message
			for _, u := range tc.frames {
				msgs = append(msgs, &Message{Role: Assistant, ResponseMeta: &ResponseMeta{Usage: u}})
			}
			got, err := ConcatMessages(msgs)
			if err != nil {
				t.Fatal(err)
			}
			if got.ResponseMeta == nil || got.ResponseMeta.Usage == nil || *got.ResponseMeta.Usage != tc.want {
				t.Fatalf("usage = %+v, want %+v", got.ResponseMeta, tc.want)
			}
		})
	}
}
