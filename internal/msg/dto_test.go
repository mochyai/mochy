package msg

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/llm"
)

// importMessageMirror mirrors conversation/httpapi.importMessage to lock the
// JSON tags, omitempty rules, and nil-vs-empty semantics of the msg aliases.
type importMessageMirror struct {
	Role                     RoleType            `json:"role"`
	Content                  string              `json:"content"`
	Name                     string              `json:"name,omitempty"`
	ToolCalls                []ToolCall          `json:"tool_calls,omitempty"`
	ToolCallID               string              `json:"tool_call_id,omitempty"`
	ToolName                 string              `json:"tool_name,omitempty"`
	ReasoningContent         string              `json:"reasoning_content,omitempty"`
	UserInputMultiContent    []MessageInputPart  `json:"user_input_multi_content,omitempty"`
	AssistantGenMultiContent []MessageOutputPart `json:"assistant_output_multi_content,omitempty"`
	Extra                    map[string]any      `json:"extra,omitempty"`
	Model                    string              `json:"model,omitempty"`
	AgentID                  string              `json:"agent_id,omitempty"`
	CreatedAt                *time.Time          `json:"created_at,omitempty"`
}

func TestImportDTOJSONTagsAndNilVsEmpty(t *testing.T) {
	// Empty strings and nil slices/maps are omitted except required role and content.
	bare, err := json.Marshal(importMessageMirror{Role: llm.User})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"role":"user","content":""}`; string(bare) != want {
		t.Fatalf("bare DTO = %s, want %s", bare, want)
	}

	// Non-nil empty slices/maps are still omitted by Go's encoding/json omitempty,
	// matching the previous schema alias behavior.
	emptyNonNil, err := json.Marshal(importMessageMirror{
		Role:                     llm.Assistant,
		ToolCalls:                []ToolCall{},
		UserInputMultiContent:    []MessageInputPart{},
		AssistantGenMultiContent: []MessageOutputPart{},
		Extra:                    map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"role":"assistant","content":""}`; string(emptyNonNil) != want {
		t.Fatalf("empty non-nil DTO = %s, want %s", emptyNonNil, want)
	}

	// Populated nested fields preserve exact JSON tags and omitempty behavior.
	b64 := "aGk="
	idx := 0
	full := importMessageMirror{
		Role: llm.Assistant,
		ToolCalls: []ToolCall{{
			Index:    &idx,
			ID:       "call_1",
			Type:     "function",
			Function: FunctionCall{Name: "Read", Arguments: `{"p":"/a"}`},
		}},
		UserInputMultiContent: []MessageInputPart{{
			Type: llm.ChatMessagePartTypeImageURL,
			Image: &MessageInputImage{
				MessagePartCommon: MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"},
				Detail:            llm.ImageURLDetailHigh,
			},
		}},
		AssistantGenMultiContent: []MessageOutputPart{{
			Type:          llm.ChatMessagePartTypeReasoning,
			Reasoning:     &llm.MessageOutputReasoning{Text: "plan", Signature: "sig"},
			StreamingMeta: &llm.MessageStreamingMeta{Index: 2},
		}},
		Extra: map[string]any{"k": "v"},
	}
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["assistant_output_multi_content"]; !ok {
		t.Fatalf("missing assistant_output_multi_content: %s", raw)
	}
	if _, ok := got["user_input_multi_content"]; !ok {
		t.Fatalf("missing user_input_multi_content: %s", raw)
	}
	tc := got["tool_calls"].([]any)[0].(map[string]any)
	if _, ok := tc["index"]; !ok || tc["index"].(float64) != 0 {
		t.Fatalf("index=0 must be serialized: %s", raw)
	}
	if _, ok := tc["extra"]; ok {
		t.Fatalf("nil tool call extra must be omitted: %s", raw)
	}
	outPart := got["assistant_output_multi_content"].([]any)[0].(map[string]any)
	if _, ok := outPart["streaming_meta"]; ok {
		t.Fatalf("streaming_meta must be omitted: %s", raw)
	}
	inPart := got["user_input_multi_content"].([]any)[0].(map[string]any)
	img := inPart["image"].(map[string]any)
	if img["base64data"] != "aGk=" || img["mime_type"] != "image/png" || img["detail"] != "high" {
		t.Fatalf("unexpected image JSON: %s", raw)
	}
	if _, ok := img["url"]; ok {
		t.Fatalf("nil url must be omitted: %s", raw)
	}

	// Nil ToolCall.Index is omitted; decoding preserves nil vs 0 distinction.
	var decoded importMessageMirror
	if err := json.Unmarshal([]byte(`{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"N"}}]}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.ToolCalls) != 1 || decoded.ToolCalls[0].Index != nil {
		t.Fatalf("nil index not preserved: %+v", decoded.ToolCalls)
	}
}
