package msg

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Model and tool output may carry NUL; the stored node holds U+FFFD in its
// place, so the commit cannot fail on it, and FromWire returns that text. The
// replacement in every stored text field is wire's TestSanitizedStoresNoNUL;
// this is what only msg shows: a message's in-memory fields (text, reasoning,
// the thought extra, tool call arguments, tool result parts) reach those
// fields, and the node read back holds the replacement.
func TestToWireReplacesNUL(t *testing.T) {
	const nul, rep = "a\x00b", "a�b"
	cases := []struct{ in, want Node }{
		{
			in: Node{ID: "a", Msg: &llm.Message{Role: llm.Assistant, ReasoningContent: nul, Content: nul,
				Extra:     map[string]any{"thought": thought{nul}},
				ToolCalls: []llm.ToolCall{call("c1", "Bash", `{"cmd":"`+nul+`"}`)}}},
			want: Node{ID: "a", Meta: NodeMeta{Kind: wire.RoleAssistant}, Msg: &llm.Message{Role: llm.Assistant,
				ReasoningContent: rep, Content: rep, Extra: map[string]any{"thought": thought{rep}},
				ToolCalls: []llm.ToolCall{call("c1", "Bash", `{"cmd":"`+rep+`"}`)}}},
		},
		{
			in: Node{ID: "t", Msg: &llm.Message{Role: llm.Tool, ToolCallID: "c1", ToolName: "Bash", Content: nul,
				UserInputMultiContent: []llm.MessageInputPart{{Type: llm.ChatMessagePartTypeText, Text: nul}}}},
			want: Node{ID: "t", Meta: NodeMeta{Kind: wire.RoleTool}, Msg: &llm.Message{Role: llm.Tool, ToolCallID: "c1",
				ToolName: "Bash", Content: rep,
				UserInputMultiContent: []llm.MessageInputPart{{Type: llm.ChatMessagePartTypeText, Text: rep}}}},
		},
	}
	r := newRegistry(t)
	for _, c := range cases {
		w, err := ToWire(r, c.in)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `\u0000`) || strings.IndexByte(string(b), 0) >= 0 {
			t.Fatalf("stored node holds NUL: %s", b)
		}
		got, err := FromWire(r, w)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Fatalf("FromWire = %+v\nwant %+v", got.Msg, c.want.Msg)
		}
	}
}
