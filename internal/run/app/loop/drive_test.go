package loop_test

import (
	"context"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

var (
	idem   = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes}
	unsafe = tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No}
)

func TestCommittedBeforeVisible(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("c1", "read", "{}")}, stop: "tool_calls"}, turn{text: "done", stop: "stop"})
		h.tool("read", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			ns := h.mem.Nodes()
			if len(ns) != 2 || len(ns[1].Msg.ToolCalls) != 1 || ns[1].Msg.ToolCalls[0].ID != "c1" {
				t.Errorf("tool ran before its round was committed: %d nodes", len(ns))
			}
			if inv.Exec != domain.ExecOf("r1", domain.CallKey{Node: ns[1].ID}) || inv.Lease == nil {
				t.Errorf("scope exec %s lease %v", inv.Exec, inv.Lease)
			}
			return reply("file")(ctx, inv)
		})
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v", res.Outcome)
		}
		want := []string{"user:hello", "assistant:", "tool:file", "assistant:done"}
		if got := h.roles(); !slices.Equal(got, want) {
			t.Fatalf("history = %v, want %v", got, want)
		}
		committed := h.mem.Nodes()
		second := h.model.input(1)
		if len(second) != 4 || second[0].Content != baseEpochText() {
			t.Fatalf("second request has %d messages, want the Epoch head plus 3 committed", len(second))
		}
		for i, m := range second[1:] {
			if m != committed[i].Msg && m.Content != committed[i].Msg.Content {
				t.Fatalf("request message %d is not the committed node", i)
			}
		}
		var text []string
		results := 0
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.TextMessageContent {
				text = append(text, c.Event.Delta)
			}
			if c.Event.Type == runevent.ToolCallResult {
				results++
			}
		}
		if !slices.Equal(text, []string{"do", "ne"}) || results != 1 {
			t.Fatalf("stream text %v, %d results", text, results)
		}
		// Four entries after the seeded history: initial ContextEpoch + 3 round/result nodes.
		if want := h.mem.seeded + 4; res.Head != want || res.Outcome.HeadSeq != want {
			t.Fatalf("head = %d / %d, want %d", res.Head, res.Outcome.HeadSeq, want)
		}
	})
}
