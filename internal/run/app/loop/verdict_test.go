package loop_test

import (
	"context"
	"slices"
	"testing"

	"github.com/cloudwego/eino/schema"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/toolrt"
)

// A stop is authoritative even when the tool returns a late successful result.
func TestStopRefusesLateToolResult(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		for _, trigger := range []string{"mid-call", "record and cancel", "record elsewhere"} {
			t.Run(trigger, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				h := newHarness(t, turn{text: "working", calls: []schema.ToolCall{call("s", "sleep", "{}")}, stop: "tool_calls"}, turn{text: "never"})
				h.tool("sleep", unsafe, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
					if trigger != "mid-call" {
						h.mem.stopRoot()
					}
					if trigger != "record elsewhere" {
						cancel(execdomain.ErrStopped)
						<-ctx.Done()
					}
					if trigger == "mid-call" {
						return toolrt.Outcome{}, ctx.Err()
					}
					return reply("Stopped by the user. Output so far:\npartial")(ctx, inv)
				})
				res, err := h.drive(ctx, false)
				if err != nil || res.Kind != app.Stopped || res.Outcome.Kind != domain.OutcomeCancelled {
					t.Fatalf("drive = %+v, %v", res, err)
				}
				want := []string{"user:hello", "assistant:working", "tool:" + domain.TextCancelled}
				if got := h.roles(); !slices.Equal(got, want) {
					t.Fatalf("history = %v, want %v", got, want)
				}
				if h.model.calls() != 1 {
					t.Fatalf("model called %d times after stop", h.model.calls())
				}
			})
		}
	})
}

// A stop recorded while the model streams: the round's text commits, no
// call of it is dispatched, and the attempt ends Stopped.
func TestStopMidStreamCommitsTextAndDispatchesNothing(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		h.model.turns = []turn{{text: "partial answer", calls: []schema.ToolCall{call("d", "deploy", "{}")}, stop: "tool_calls",
			hook: h.mem.stopRoot}}
		h.tool("deploy", unsafe, reply("deployed"))
		res, err := h.drive(context.Background(), false)
		if err != nil || res.Kind != app.Stopped {
			t.Fatalf("drive = %+v, %v", res, err)
		}
		if h.execCount("deploy") != 0 {
			t.Fatalf("deploy dispatched %d times after the stop", h.execCount("deploy"))
		}
		got := h.roles()
		if len(got) < 2 || got[1] != "assistant:partial answer" {
			t.Fatalf("history = %v, want the round's text committed", got)
		}
		if h.model.calls() != 1 {
			t.Fatalf("model called %d times", h.model.calls())
		}
	})
}
