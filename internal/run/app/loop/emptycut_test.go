package loop_test

import (
	"slices"
	"testing"

	"github.com/cloudwego/eino/schema"

	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// Port of persistRound (main 910e189 internal/biz/chat_usecase.go:682-701):
// the finish reason is judged before the message, so an empty response cut
// short by it fails the run with its fixed text; nothing is committed for
// it. An empty response that ended normally still ends the turn.
func TestEmptyCutResponseFailsTheRun(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		tests := []struct {
			finish  string
			failure runevent.FailureKind // empty: the run ends done
			reason  string
		}{
			{"stop", "", ""},
			{"", "", ""},
			{"length", runevent.FailureOutputTruncated, domain.TextOutputTruncated},
			{"MAX_TOKENS", runevent.FailureOutputTruncated, domain.TextOutputTruncated},
			{"model_context_window_exceeded", runevent.FailureOutputTruncated, domain.TextWindowTruncated},
			{"content_filter", runevent.FailureContentFiltered, "输出被提前终止（content_filter）"},
			{"SAFETY", runevent.FailureContentFiltered, "输出被提前终止（SAFETY）"},
			{"recitation", runevent.FailureContentFiltered, "输出被提前终止（recitation）"},
			{"refusal", runevent.FailureContentFiltered, "输出被提前终止（refusal）"},
		}
		for _, tt := range tests {
			t.Run("finish "+tt.finish, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{stop: tt.finish}, turn{text: "never", stop: "stop"})
				res := h.mustDrive(app.Ended)
				if got, want := h.roles(), []string{"user:hello"}; !slices.Equal(got, want) {
					t.Fatalf("history = %v, want %v", got, want)
				}
				if h.model.calls() != 1 {
					t.Fatalf("model called %d times", h.model.calls())
				}
				o := res.Outcome
				if tt.failure == "" {
					if o.Kind != domain.OutcomeDone {
						t.Fatalf("outcome = %+v, want done", o)
					}
					return
				}
				if o.Kind != domain.OutcomeFailed || o.Failure != tt.failure || o.Reason != tt.reason ||
					o.Finish != tt.finish || o.Anchor != "u0" {
					t.Fatalf("outcome = %+v, want %s %q after u0", o, tt.failure, tt.reason)
				}
			})
		}
	})
}

// After a tool round, an empty response cut short anchors the failure on
// the last committed node, the tool result.
func TestEmptyCutResponseAfterToolsFails(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []schema.ToolCall{call("c1", "read", "{}")}, stop: "tool_calls"},
			turn{stop: "length"})
		h.tool("read", idem, reply("file"))
		res := h.mustDrive(app.Ended)
		nodes := h.mem.Nodes()
		last := nodes[len(nodes)-1]
		if res.Outcome.Kind != domain.OutcomeFailed || res.Outcome.Failure != runevent.FailureOutputTruncated ||
			res.Outcome.Anchor != last.ID || last.Msg.Role != schema.Tool {
			t.Fatalf("outcome = %+v, last node %s (%s)", res.Outcome, last.ID, last.Msg.Role)
		}
		if res.Outcome.Reason != domain.TextOutputTruncated {
			t.Fatalf("reason = %q", res.Outcome.Reason)
		}
	})
}
