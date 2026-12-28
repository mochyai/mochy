package loop

import (
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// A call of the history the model is shown with no result gets the old
// aborted text, as the result of that very call and tool; a call that has
// one keeps it. No writer in this server leaves a call open under a later node (append
// refuses it; a run's end, a stop and an import close every call), so the
// history is set on the attempt directly: this is the request the model
// would see were one ever there.
func TestUnansweredCallIsShownTheAbortedText(t *testing.T) {
	t.Parallel()
	call := func(id string) llm.ToolCall {
		return llm.ToolCall{ID: id, Function: llm.FunctionCall{Name: "read", Arguments: "{}"}}
	}
	ref := func(seq kernel.Seq) wire.NodeRef { return wire.NodeRef{Branch: "b", Seq: seq} }
	a := &attempt{entries: []wire.PathEntry{
		{Ref: ref(2), Entry: wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "go"}}}},
		{Ref: ref(3), Entry: wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{
			wire.ToolCall{CallID: "done", Name: "read", Args: "{}"},
			wire.ToolCall{CallID: "lost", Name: "read", Args: "{}"},
		}}},
		{Ref: ref(4), Entry: wire.Node{ID: "r1", Role: wire.RoleTool, Parts: wire.Parts{
			wire.ToolResult{CallID: "done", Name: "read", Status: wire.ToolOK, Content: "file"},
		}}},
		{Ref: ref(5), Entry: wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "next"}}}},
	}, entryMessages: []*llm.Message{
		llm.UserMessage("go"),
		llm.AssistantMessage("", []llm.ToolCall{call("done"), call("lost")}),
		llm.ToolMessage("file", "done", llm.WithToolName("read")),
		llm.UserMessage("next"),
	}}
	shown, _, err := a.materializeWith(&domain.CompiledPlan{Body: a.context(len(a.entries)).Body}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(shown) != 5 {
		t.Fatalf("%d messages shown, want the user turn, the round, two results and the next turn", len(shown))
	}
	if r := shown[2]; r.Role != llm.Tool || r.Content != "file" || r.ToolCallID != "done" {
		t.Fatalf("the answered call is shown as %+v", r)
	}
	if r := shown[3]; r.Role != llm.Tool || r.Content != domain.TextAborted || r.ToolCallID != "lost" || r.ToolName != "read" {
		t.Fatalf("the unanswered call is shown as %+v", r)
	}
}
