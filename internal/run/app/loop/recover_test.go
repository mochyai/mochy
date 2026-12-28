package loop_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/toolrt"
)

func TestLeaseLostStopsCommitting(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("c", "write", "{}")}, stop: "tool_calls"}, turn{text: "never", stop: "stop"})
		h.tool("write", unsafe, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			h.mem.TakeLease() // another process claims the branch mid-call
			return reply("written")(ctx, inv)
		})
		h.mustDrive(app.LeaseLost)
		if got := h.roles(); !slices.Equal(got, []string{"user:hello", "assistant:"}) {
			t.Fatalf("history = %v: nothing may be committed after the fence moved", got)
		}
		if h.model.calls() != 1 {
			t.Fatalf("model called %d times after the lease was lost", h.model.calls())
		}
	})
}

var errInfra = errors.New("transport broke")

func TestCrashRecoveryDoesNotRerunCommittedTools(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("w", "write", "{}")}, stop: "tool_calls"},
			turn{calls: []llm.ToolCall{call("b", "deploy", "{}")}, stop: "tool_calls"},
		)
		h.tool("write", unsafe, reply("written"))
		h.tool("deploy", unsafe, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return toolrt.Outcome{}, errInfra // the process dies inside the call
		})
		if _, err := h.drive(context.Background(), false); !errors.Is(err, errInfra) {
			t.Fatalf("first attempt err = %v, want the infrastructure error", err)
		}
		h.model.turns = []turn{{text: "recovered", stop: "stop"}}
		h.mustDrive(app.Ended)
		want := []string{"user:hello", "assistant:", "tool:written", "assistant:", "tool:" + domain.TextInterrupted, "assistant:recovered"}
		if got := h.roles(); !slices.Equal(got, want) {
			t.Fatalf("history = %v, want %v", got, want)
		}
		if h.execCount("write") != 1 || h.execCount("deploy") != 1 {
			t.Fatalf("write ran %d, deploy %d times; committed or unsafe calls ran again", h.execCount("write"), h.execCount("deploy"))
		}
	})
}

func TestCrashRecoveryRerunsIdempotentCall(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("r", "read", "{}")}, stop: "tool_calls"})
		failed := false
		h.tool("read", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			if !failed {
				failed = true
				return toolrt.Outcome{}, errInfra
			}
			return reply("file")(ctx, inv)
		})
		if _, err := h.drive(context.Background(), false); !errors.Is(err, errInfra) {
			t.Fatalf("err = %v", err)
		}
		h.model.turns = []turn{{text: "done", stop: "stop"}}
		h.mustDrive(app.Ended)
		if h.execCount("read") != 2 || h.roles()[2] != "tool:file" {
			t.Fatalf("read ran %d times; history %v", h.execCount("read"), h.roles())
		}
		if h.model.calls() != 2 {
			t.Fatalf("model called %d times; the committed round must not be asked again", h.model.calls())
		}
	})
}

func TestCanceledReclaimClosesParkedQuestion(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("q", "ask", "{}")}, stop: "tool_calls"})
		h.tool("ask", asker, deferring("question"))
		h.mustDrive(app.Parked)
		res, err := h.drive(context.Background(), true)
		if err != nil || res.Kind != app.Stopped {
			t.Fatalf("drive = %+v, %v", res, err)
		}
		key := domain.CallKey{Node: h.mem.Nodes()[1].ID}
		if !h.mem.Cancelled(key) || h.roles()[2] != "tool:"+domain.TextQuestionStopped {
			t.Fatalf("question not settled as cancelled; history %v", h.roles())
		}
		// The closed question's card is on its result, and its cancelled
		// status is streamed right before the result (old chat order).
		if d := string(h.mem.Nodes()[2].Meta.Display); d != `{"ask_user_question":{"status":"cancelled"}}` {
			t.Fatalf("display %s", d)
		}
		cs := h.mem.Chunks()
		var names []string
		for _, c := range cs[len(cs)-3:] {
			names = append(names, string(c.Event.Type)+":"+c.Event.Name+string(c.Event.Value))
		}
		qid := inboxdomain.QuestionIDFor(h.mem.Nodes()[1].Meta.Origin.Run, domain.CallID(key))
		if want := []string{`CUSTOM:ask_user_question{"question_id":"` + string(qid) + `","tool_call_id":"q","status":"cancelled"}`, "TOOL_CALL_RESULT:",
			`CUSTOM:tool_result_metadata{"tool_call_id":"q","ask_user_question":{"status":"cancelled"}}`}; !slices.Equal(names, want) {
			t.Fatalf("last events %v, want %v", names, want)
		}
	})
}

func TestCanceledReclaimEndsEarlierGenExec(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("d", "deploy", "{}")}, stop: "tool_calls"})
		h.tool("deploy", unsafe, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return toolrt.Outcome{}, errInfra
		})
		if _, err := h.drive(context.Background(), false); !errors.Is(err, errInfra) {
			t.Fatalf("err = %v", err)
		}
		res, err := h.drive(context.Background(), true)
		if err != nil || res.Kind != app.Stopped || h.roles()[2] != "tool:"+domain.TextCancelled {
			t.Fatalf("drive = %+v, %v; history %v", res, err, h.roles())
		}
		if h.execCount("deploy") != 1 {
			t.Fatalf("deploy ran %d times", h.execCount("deploy"))
		}
	})
}

// TestStopAfterFailedRoundCommit: the stop commits the sealed round under
// its own node, incomplete, and closes its call as cancelled.
func TestStopAfterFailedRoundCommit(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		ctx, cancel := context.WithCancelCause(context.Background())
		h := newHarness(t, turn{text: "working", calls: []llm.ToolCall{call("d", "deploy", "{}")}, stop: "tool_calls"})
		// The first round commit (after OpenStream and the initial Epoch
		// boundary commit) fails after the round sealed, as its Tx does when
		// the stop cancels the attempt's ctx under it.
		var failed atomic.Bool
		h.db = hookTx(func(n int) error {
			if n == 3 && failed.CompareAndSwap(false, true) {
				cancel(execdomain.ErrStopped)
				return context.Canceled
			}
			return nil
		})
		h.tool("deploy", unsafe, reply("deployed"))
		res, err := h.drive(ctx, false)
		if err != nil || res.Kind != app.Stopped {
			t.Fatalf("drive = %+v, %v", res, err)
		}
		if h.execCount("deploy") != 0 {
			t.Fatalf("deploy dispatched %d times", h.execCount("deploy"))
		}
		nodes := h.mem.Nodes()
		if len(nodes) < 2 {
			t.Fatalf("history = %v", h.roles())
		}
		n := nodes[1]
		if n.ID == "" || !n.Meta.Incomplete || n.Msg.Content != "working" || len(n.Msg.ToolCalls) != 1 {
			t.Fatalf("round node = %+v", n)
		}
	})
}
