package loop_test

import (
	"context"
	"slices"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Ports TestConsumeStreaming_PreservesCompletedNoArgumentToolCall: Claude
// streams a call with no arguments as an empty string; it runs, stays in
// history as a complete call, and the next request carries it as {}.
func TestNoArgCallRunsAndStays(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("toolu_empty", "query", ""), call("toolu_bash", "bash", `{"command":"pwd"}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		h.tool("query", idem, reply(`{"count":0}`))
		h.tool("bash", idem, reply("/workspace"))
		h.mustDrive(app.Ended)
		if h.execCount("query") != 1 || h.execCount("bash") != 1 {
			t.Fatalf("query ran %d, bash ran %d", h.execCount("query"), h.execCount("bash"))
		}
		n := h.assistant(1)
		if n.Meta.Incomplete || len(n.Msg.ToolCalls) != 2 || n.Msg.ToolCalls[0].Function.Arguments != "{}" {
			t.Fatalf("committed %+v (incomplete %v)", n.Msg.ToolCalls, n.Meta.Incomplete)
		}
		next := h.model.input(1)
		var sent []string
		for _, m := range next {
			for _, c := range m.ToolCalls {
				sent = append(sent, c.ID+"="+c.Function.Arguments)
			}
		}
		if !slices.Equal(sent, []string{"toolu_empty={}", `toolu_bash={"command":"pwd"}`}) {
			t.Fatalf("next request calls %v", sent)
		}
	})
}

// Stop as soon as the read result is visible, whether or not the serial
// shell call has started. Only the unfinished call is cancelled.
func TestStoppedRunKeepsFinishedSiblingResult(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		ctx, cancel := context.WithCancelCause(context.Background())
		h := newHarness(t, turn{calls: []llm.ToolCall{call("r", "read", "{}"), call("s", "shell", "{}")}, stop: "tool_calls"})
		h.tool("read", idem, reply("file body"))
		h.tool("shell", unsafe, func(ctx context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
			<-ctx.Done()
			return toolrt.Outcome{}, ctx.Err()
		})
		defer cancel(nil)
		wait := h.driveAsync(ctx)
		testkit.Eventually(t, "the finished sibling result", 10*time.Second, func() bool { return slices.Contains(h.roles(), "tool:file body") })
		cancel(execdomain.ErrStopped)
		res, err := wait()
		if err != nil || res.Kind != app.Stopped {
			t.Fatalf("drive = %+v, %v", res, err)
		}
		results := map[string]string{}
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role == llm.Tool {
				results[n.Msg.ToolCallID] = n.Msg.Content
			}
		}
		if results["r"] != "file body" || results["s"] != domain.TextCancelled || len(results) != 2 {
			t.Fatalf("results %v", results)
		}
	})
}

// Ports TestConsumeStreaming_KeepsNoArgCallWhenToolPhaseFails: a no-argument
// call whose tool phase is stopped stays in history as a complete call, its
// result closed as cancelled.
func TestNoArgCallKeptWhenToolPhaseStops(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		ctx, cancel := context.WithCancelCause(context.Background())
		h := newHarness(t, turn{calls: []llm.ToolCall{call("toolu_1", "query", "")}, stop: "tool_use"})
		h.tool("query", unsafe, func(ctx context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
			cancel(execdomain.ErrStopped)
			<-ctx.Done()
			return toolrt.Outcome{}, ctx.Err()
		})
		res, err := h.drive(ctx, false)
		if err != nil || res.Kind != app.Stopped {
			t.Fatalf("drive = %+v, %v", res, err)
		}
		n := h.assistant(1)
		if n.Meta.Incomplete || len(n.Msg.ToolCalls) != 1 || n.Msg.ToolCalls[0].Function.Arguments != "{}" {
			t.Fatalf("committed %+v (incomplete %v)", n.Msg.ToolCalls, n.Meta.Incomplete)
		}
		want := []string{"user:hello", "assistant:", "tool:" + domain.TextCancelled}
		if got := h.roles(); !slices.Equal(got, want) {
			t.Fatalf("history = %v, want %v", got, want)
		}
	})
}
