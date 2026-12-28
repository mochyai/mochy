package loop_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Old persistRound commits a finished round's calls as the model sent
// them and the tool judges the arguments: arguments that are not JSON
// reach the tool verbatim, its error is the call's result, and the run
// goes on to the next model call (old biz/registry.go toolErrorHandler).
func TestNonJSONArgumentsAreTheToolsError(t *testing.T) {
	t.Parallel()
	const bad = `{"command":`
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "bash", bad)}, stop: "tool_calls"},
			turn{text: "fixed it", stop: "stop"})
		var got string
		h.tool("bash", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			got = inv.Args
			return toolrt.ErrorOutcome(errors.New("invalid arguments")), nil
		})
		h.mustDrive(app.Ended)
		if got != bad {
			t.Fatalf("tool input %q, want %q", got, bad)
		}
		if n := h.assistant(1); n.Meta.Incomplete || n.Msg.ToolCalls[0].Function.Arguments != bad {
			t.Fatalf("committed %+v (incomplete %v)", n.Msg.ToolCalls, n.Meta.Incomplete)
		}
		var result string
		for _, m := range h.model.input(1) {
			if m.Role == llm.Tool && m.ToolCallID == "c1" {
				result = m.Content
			}
		}
		if result != `{"error":"invalid arguments"}` {
			t.Fatalf("next model call got result %q", result)
		}
	})
}
