package loop_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/testkit"
)

// assistant is the committed assistant node at i of the path.
func (h *harness) assistant(i int) msg.Node {
	h.t.Helper()
	ns := h.mem.Nodes()
	if i >= len(ns) || ns[i].Msg.Role != schema.Assistant {
		h.t.Fatalf("node %d is not an assistant; history %v", i, h.roles())
	}
	return ns[i]
}

// Port of TestFinishReasonDecidesMarker and TestLengthTruncationSkipsTools
// (chat rows 24, 31, 34): only known cut-short reasons, in any case, mark
// the round; its complete call is not executed and the run fails.
func TestFinishReasonDecidesMarker(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		tests := []struct {
			finish  string
			failure runevent.FailureKind // empty: the round is complete
		}{
			{"stop", ""},
			{"STOP", ""},
			{"", ""},
			{"tool_calls", ""},
			{"pause_turn", ""},
			{"length", runevent.FailureOutputTruncated},
			{"LENGTH", runevent.FailureOutputTruncated},
			{"max_tokens", runevent.FailureOutputTruncated},
			{"MAX_TOKENS", runevent.FailureOutputTruncated},
			{"model_context_window_exceeded", runevent.FailureOutputTruncated},
			{"content_filter", runevent.FailureContentFiltered},
			{"Content_Filter", runevent.FailureContentFiltered},
			{"safety", runevent.FailureContentFiltered},
			{"recitation", runevent.FailureContentFiltered},
			{"Refusal", runevent.FailureContentFiltered},
		}
		for _, tt := range tests {
			t.Run("finish "+tt.finish, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{text: "x", calls: []schema.ToolCall{call("c1", "read", "{}")}, stop: tt.finish},
					turn{text: "done", stop: "stop"})
				h.tool("read", idem, reply("file"))
				res := h.mustDrive(app.Ended)
				a := h.assistant(1)
				if tt.failure == "" {
					if a.Meta.Incomplete || h.execCount("read") != 1 || res.Outcome.Kind != domain.OutcomeDone {
						t.Fatalf("incomplete %v, read ran %d, outcome %+v", a.Meta.Incomplete, h.execCount("read"), res.Outcome)
					}
					return
				}
				if !a.Meta.Incomplete || len(a.Msg.ToolCalls) != 1 || h.execCount("read") != 0 || h.model.calls() != 1 {
					t.Fatalf("incomplete %v, calls %d, read ran %d, model calls %d", a.Meta.Incomplete, len(a.Msg.ToolCalls), h.execCount("read"), h.model.calls())
				}
				if res.Outcome.Kind != domain.OutcomeFailed || res.Outcome.Failure != tt.failure || res.Outcome.Anchor != a.ID || res.Outcome.Finish != tt.finish {
					t.Fatalf("outcome = %+v", res.Outcome)
				}
			})
			if tt.failure == runevent.FailureOutputTruncated {
				t.Run("finish "+tt.finish+" with salvage split", func(t *testing.T) {
					t.Parallel()
					idx0 := 0
					keepCall := call("c1", "read", "{}")
					keepCall.Index = &idx0
					sal := &modelapp.Salvage{
						Split: &modelapp.StreamSplit{
							Keep: &schema.Message{
								Role:      schema.Assistant,
								Content:   "x",
								ToolCalls: []schema.ToolCall{keepCall},
							},
						},
					}
					h := newHarness(t,
						turn{text: "x", calls: []schema.ToolCall{call("c1", "read", "{}")}, stop: tt.finish, salvage: sal},
						turn{text: "done", stop: "stop"})
					h.tool("read", idem, reply("file"))
					res := h.mustDrive(app.Ended)
					a := h.assistant(1)
					if a.Meta.Incomplete || h.execCount("read") != 1 || res.Outcome.Kind != domain.OutcomeDone || h.model.calls() != 2 {
						t.Fatalf("salvaged length: incomplete %v, read ran %d, model calls %d, outcome %+v",
							a.Meta.Incomplete, h.execCount("read"), h.model.calls(), res.Outcome)
					}
				})
			}
		}
	})
}

// A truncated call with incomplete arguments is kept in the node too, and
// nothing is dispatched.
func TestLengthKeepsIncompleteCalls(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "long", calls: []schema.ToolCall{call("c", "read", `{"pa`)}, stop: "length"})
		h.tool("read", idem, reply("file"))
		res := h.mustDrive(app.Ended)
		n := h.assistant(1)
		if res.Outcome.Failure != runevent.FailureOutputTruncated || h.execCount("read") != 0 {
			t.Fatalf("outcome %+v, read ran %d", res.Outcome, h.execCount("read"))
		}
		if !n.Meta.Incomplete || len(n.Msg.ToolCalls) != 1 || n.Msg.ToolCalls[0].Function.Arguments != `{"pa` || n.Msg.Content != "long" {
			t.Fatalf("committed %+v (incomplete %v)", n.Msg, n.Meta.Incomplete)
		}
	})
}

// Port of TestStreamErrorMarksIncompleteAndSkipsTools (chat row 18, code:
// chat#85): what was shown before the stream failed commits as one
// incomplete node under the live message id, its cut call included, and
// no tool runs.
func TestStreamErrorMarksIncompleteAndSkipsTools(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		cut := call("c1", "read", `{"pa`)
		h := newHarness(t, turn{text: "hello world", calls: []schema.ToolCall{cut},
			streamErr: modelFailure{kind: runevent.FailureUnavailable}})
		h.tool("read", idem, reply("file"))
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeFailed || res.Outcome.Failure != runevent.FailureUnavailable {
			t.Fatalf("outcome = %+v", res.Outcome)
		}
		n := h.assistant(1)
		if !n.Meta.Incomplete || n.Msg.Content != "hello world" || len(n.Msg.ToolCalls) != 1 || h.execCount("read") != 0 {
			t.Fatalf("committed %+v (incomplete %v), read ran %d", n.Msg, n.Meta.Incomplete, h.execCount("read"))
		}
		if live := liveMessageID(h); live != string(n.ID) || res.Outcome.Anchor != n.ID {
			t.Fatalf("live id %q, node %q, anchor %q", live, n.ID, res.Outcome.Anchor)
		}
	})
}

// liveMessageID is the message id the stream showed text under.
func liveMessageID(h *harness) string {
	for _, c := range h.mem.Chunks() {
		if c.Event.Type == runevent.TextMessageStart {
			return c.Event.MessageID
		}
	}
	return ""
}

// Nothing shown before the failure, nothing committed.
func TestStreamErrorBeforeFirstChunkCommitsNothing(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{streamErr: modelFailure{kind: runevent.FailureUnavailable}})
		res := h.mustDrive(app.Ended)
		if res.Outcome.Failure != runevent.FailureUnavailable || len(h.mem.Nodes()) != 1 {
			t.Fatalf("outcome %+v, history %v", res.Outcome, h.roles())
		}
	})
}

// Port of TestStopMidStreamMarksIncomplete: a user stop commits the shown
// text, and the call it cut, as an incomplete node; the call is closed as
// cancelled.
func TestStopMidStreamMarksIncomplete(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		ctx, cancel := context.WithCancelCause(context.Background())
		h := newHarness(t, turn{text: "partial", block: true})
		defer cancel(nil)
		wait := h.driveAsync(ctx)
		testkit.Eventually(t, "the partial stream chunk", 10*time.Second, func() bool {
			return slices.ContainsFunc(h.mem.Chunks(), func(c chunk) bool { return strings.Contains(c.Event.Delta, "partial") })
		})
		cancel(execdomain.ErrStopped)
		res, err := wait()
		if err != nil || res.Kind != app.Stopped {
			t.Fatalf("drive = %+v, %v", res, err)
		}
		if got := h.roles(); !slices.Equal(got, []string{"user:hello", "assistant:partial"}) {
			t.Fatalf("history = %v", got)
		}
		n := h.assistant(1)
		if !n.Meta.Incomplete || n.Msg.Content != "partial" || string(n.ID) != liveMessageID(h) {
			t.Fatalf("committed %+v (incomplete %v)", n.Msg, n.Meta.Incomplete)
		}
	})
}

// A cut round rebuilt after a crash is not dispatched by the next gen: the
// run fails interrupted, without a model call.
func TestTakeoverOfCutRoundDispatchesNothing(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		h.tool("read", idem, reply("file"))
		h.mem.Seed(msg.Node{ID: "a1", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r1"}, Incomplete: true},
			Msg: schema.AssistantMessage("x", []schema.ToolCall{call("c1", "read", "{}")})})
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeFailed || res.Outcome.Failure != runevent.FailureInterrupted || res.Outcome.Anchor != "a1" {
			t.Fatalf("outcome = %+v", res.Outcome)
		}
		if h.execCount("read") != 0 || h.model.calls() != 0 || len(h.mem.Nodes()) != 2 {
			t.Fatalf("read ran %d, model calls %d, history %v", h.execCount("read"), h.model.calls(), h.roles())
		}
	})
}
