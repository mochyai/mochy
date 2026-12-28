package loop_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/toolrt"
)

// A tool that panics ends its own call with an error result; the calls
// dispatched beside it and the run go on (old TestToolDetachRecoversPanic).
func TestToolPanicIsTheCallsErrorResult(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "broken", "{}"), call("c2", "read", "{}")}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		h.tool("broken", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			panic("broken tool")
		})
		h.tool("read", idem, reply("file"))
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v", res.Outcome)
		}
		if h.model.calls() != 2 {
			t.Fatalf("model called %d times, want 2", h.model.calls())
		}
		var broken, read bool
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role != llm.Tool {
				continue
			}
			switch n.Msg.ToolCallID {
			case "c1":
				broken = n.Msg.Content == `{"error":"tool broken panicked: broken tool"}`
			case "c2":
				read = n.Msg.Content == "file"
			}
		}
		if got := h.results(); len(got) != 2 || !slices.Contains(got, `{"error":"tool broken panicked: broken tool"}`) || !slices.Contains(got, "file") {
			t.Fatalf("stream results %q", got)
		}
		if !broken || !read {
			t.Fatalf("results: panicking call carries the panic %v, its sibling ran %v; history %v", broken, read, h.roles())
		}
	})
}

// A call re-dispatched at the attempt's boundary (an idempotent call the
// previous attempt left without a result) runs in a goroutine the loop
// starts itself; its panic is that call's error result too, not the
// process's end.
func TestRedispatchedToolPanicIsTheCallsErrorResult(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("r", "read", "{}")}, stop: "tool_calls"})
		first := true
		h.tool("read", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			if first {
				first = false
				return toolrt.Outcome{}, errInfra
			}
			panic("broken tool")
		})
		if _, err := h.drive(context.Background(), false); !errors.Is(err, errInfra) {
			t.Fatalf("first attempt err = %v", err)
		}
		h.model.turns = []turn{{text: "done", stop: "stop"}}
		h.mustDrive(app.Ended)
		if got := h.roles(); len(got) < 3 || !strings.Contains(got[2], "broken tool") {
			t.Fatalf("history = %v, want the panic as the call's result", got)
		}
	})
}
