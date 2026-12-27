package llm

import (
	"encoding/json"
	"reflect"
	"testing"
)

func strPtr(s string) *string { return &s }
func intPtr(n int) *int       { return &n }

func TestMessageJSONTagsAndOmitEmpty(t *testing.T) {
	bare := &Message{Role: User, Content: "hi"}
	b, err := json.Marshal(bare)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"role":"user","content":"hi"}`; string(b) != want {
		t.Fatalf("bare Message JSON = %s, want %s", b, want)
	}

	full := &Message{
		Role:    Assistant,
		Content: "",
		Name:    "helper",
		AssistantGenMultiContent: []MessageOutputPart{
			{
				Type:  ChatMessagePartTypeReasoning,
				Text:  "",
				Extra: map[string]any{"k": "v"},
				Reasoning: &MessageOutputReasoning{
					Text:      "plan",
					Signature: "sig1",
				},
				StreamingMeta: &MessageStreamingMeta{Index: 3},
			},
			{
				Type: ChatMessagePartTypeImageURL,
				Image: &MessageOutputImage{
					MessagePartCommon: MessagePartCommon{
						Base64Data: strPtr("aGk="),
						MIMEType:   "image/png",
					},
				},
			},
		},
		ToolCalls: []ToolCall{
			{
				Index: intPtr(0),
				ID:    "call_1",
				Type:  "function",
				Function: FunctionCall{
					Name:      "Read",
					Arguments: `{"path":"/a"}`,
				},
				Extra: map[string]any{"tk": 1},
			},
		},
		ResponseMeta: &ResponseMeta{
			FinishReason: "tool_calls",
			Usage: &TokenUsage{
				PromptTokens:            10,
				PromptTokenDetails:      PromptTokenDetails{CachedTokens: 4, CacheWriteTokens: 2},
				CompletionTokens:        5,
				TotalTokens:             15,
				CompletionTokensDetails: CompletionTokensDetails{ReasoningTokens: 3},
			},
		},
		ReasoningContent: "thought",
		Extra:            map[string]any{"origin": "ch"},
	}

	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["assistant_output_multi_content"]; !ok {
		t.Fatalf("missing assistant_output_multi_content key: %s", raw)
	}
	if _, ok := m["tool_call_id"]; ok {
		t.Fatalf("tool_call_id should be omitted: %s", raw)
	}
	if _, ok := m["multi_content"]; ok {
		t.Fatalf("multi_content should be omitted: %s", raw)
	}
	// StreamingMeta must not serialize (json:"-").
	parts := m["assistant_output_multi_content"].([]any)
	firstPart := parts[0].(map[string]any)
	if _, ok := firstPart["streaming_meta"]; ok {
		t.Fatalf("streaming_meta must not serialize: %s", raw)
	}
	// TokenUsage detail structs are always present (no omitempty on struct fields).
	rm := m["response_meta"].(map[string]any)
	u := rm["usage"].(map[string]any)
	for _, key := range []string{"prompt_tokens", "prompt_token_details", "completion_tokens", "total_tokens", "completion_token_details"} {
		if _, ok := u[key]; !ok {
			t.Fatalf("missing usage field %q: %s", key, raw)
		}
	}

	var decoded Message
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.AssistantGenMultiContent[0].StreamingMeta != nil {
		t.Fatalf("StreamingMeta unexpectedly decoded: %+v", decoded.AssistantGenMultiContent[0].StreamingMeta)
	}
	full.AssistantGenMultiContent[0].StreamingMeta = nil
	full.ToolCalls[0].Extra["tk"] = float64(1)
	if !reflect.DeepEqual(&decoded, full) {
		t.Fatalf("round-trip mismatch:\ngot  %+v\nwant %+v", &decoded, full)
	}
}

func TestMessageConstructors(t *testing.T) {
	if m := SystemMessage("sys"); m.Role != System || m.Content != "sys" {
		t.Fatalf("SystemMessage = %+v", m)
	}
	if m := UserMessage("u"); m.Role != User || m.Content != "u" {
		t.Fatalf("UserMessage = %+v", m)
	}
	if m := AssistantMessage("a", []ToolCall{{ID: "c1"}}); m.Role != Assistant || m.Content != "a" || len(m.ToolCalls) != 1 {
		t.Fatalf("AssistantMessage = %+v", m)
	}
	if m := ToolMessage("ok", "c1", WithToolName("Read")); m.Role != Tool || m.Content != "ok" || m.ToolCallID != "c1" || m.ToolName != "Read" {
		t.Fatalf("ToolMessage = %+v", m)
	}
}
