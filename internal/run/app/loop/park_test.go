package loop_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/runevent"

	"github.com/cloudwego/eino/schema"

	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

var (
	asker     = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.No, Defers: tool.DeferQuestion}
	delegator = tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Defers: tool.DeferDelegation}
)

// deferring defers the call as kind with its args as intent; a question
// asks the inbox one prompt, as the ask tool encodes it.
func deferring(kind tool.DeferKind) toolFunc {
	return func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		intent := []byte(inv.Args)
		if kind == tool.DeferQuestion {
			intent = []byte(`{"kind":"question","prompts":[{"text":"pick","options":[{"label":"a"},{"label":"b"}]}]}`)
		}
		return toolrt.Outcome{Deferred: &tool.Deferred{Kind: kind, Pos: inv.Pos, Intent: intent}}, nil
	}
}

func TestParkOnQuestionThenResume(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []schema.ToolCall{call("q", "ask", `{"q":"color?"}`)}, stop: "tool_calls"})
		h.tool("ask", asker, deferring(tool.DeferQuestion))
		res := h.mustDrive(app.Parked)
		key := domain.CallKey{Node: h.mem.Nodes()[1].ID}
		if res.Outcome.Kind != domain.OutcomeParked || !slices.Equal(res.Outcome.Waiting, []domain.CallKey{key}) {
			t.Fatalf("outcome = %+v", res.Outcome)
		}
		if h.mem.Asks(key) != 1 || h.model.calls() != 1 {
			t.Fatalf("asks %d, model calls %d", h.mem.Asks(key), h.model.calls())
		}

		// Woken without an answer: the ask is dispatched again, idempotently.
		h.mustDrive(app.Parked)
		if h.mem.Asks(key) != 1 || h.model.calls() != 1 {
			t.Fatalf("re-park asked %d times, called the model %d times", h.mem.Asks(key), h.model.calls())
		}

		h.mem.Answer(domain.Settlement{Key: key, Kind: domain.SettleAnswer, Intent: domain.IntentQuestion, Payload: "blue"})
		h.model.turns = []turn{{text: "blue it is", stop: "stop"}}
		h.mustDrive(app.Ended)
		want := []string{"user:hello", "assistant:", "tool:blue", "assistant:blue it is"}
		if got := h.roles(); !slices.Equal(got, want) {
			t.Fatalf("history = %v, want %v", got, want)
		}
	})
}

func TestParkOnDelegation(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []schema.ToolCall{call("d", "delegate", `{"task":"x"}`), call("r", "read", "{}")}, stop: "tool_calls"})
		h.tool("delegate", delegator, deferring(tool.DeferDelegation))
		h.tool("read", idem, reply("file"))
		res := h.mustDrive(app.Parked)
		if len(res.Outcome.Delegations) != 1 || string(res.Outcome.Delegations[0].Intent) != `{"task":"x"}` {
			t.Fatalf("delegations = %+v", res.Outcome.Delegations)
		}
		if got := h.roles(); !slices.Equal(got, []string{"user:hello", "assistant:", "tool:file"}) {
			t.Fatalf("history = %v: the finished sibling must be recorded", got)
		}
		key := domain.CallKey{Node: h.mem.Nodes()[1].ID}
		h.mem.SetResult(domain.ExecOf("r1", key), domain.Settlement{Kind: domain.SettleDelegation, Payload: "child said hi"})
		h.model.turns = []turn{{text: "ok", stop: "stop"}}
		h.mustDrive(app.Ended)
		if got := h.roles(); got[3] != "tool:child said hi" {
			t.Fatalf("history = %v", got)
		}
		// The sibling's result was shown after its commit, right before the park.
		if got := h.results(); !slices.Equal(got, []string{"file", "child said hi"}) {
			t.Fatalf("results on the stream = %v", got)
		}
		if h.execCount("read") != 1 {
			t.Fatalf("read ran %d times; committed results must not run again", h.execCount("read"))
		}
	})
}

// A delegation whose child went to the background resumes with the old
// system's receipt: the auto-background one when this attempt moved it on
// its window, the send-now one otherwise.
func TestParkedDelegationMovedToBackground(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		tests := []struct {
			name string
			auto bool
			want string
		}{
			{"send-now", false, "Task was moved to the background (ID: %s). You will be notified when it completes. Use TaskStop to cancel."},
			{"deadline", true, "Task was moved to the background after running for over 2 minutes (ID: %s). You will be notified when it completes. Use TaskStop to cancel."},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{calls: []schema.ToolCall{call("d", "delegate", `{"task":"x"}`)}, stop: "tool_calls"})
				h.tool("delegate", delegator, deferring(tool.DeferDelegation))
				h.mustDrive(app.Parked)
				exec := domain.ExecOf("r1", domain.CallKey{Node: h.mem.Nodes()[1].ID})
				h.mem.SetResult(exec, domain.Settlement{Kind: domain.SettleMoved})
				h.spec = func(s *app.AttemptSpec) {
					s.Config.FgWindow = 2 * time.Minute
					if tt.auto {
						s.AutoBackground = []kernel.ExecID{exec}
					}
				}
				h.model.turns = []turn{{text: "ok", stop: "stop"}}
				h.mustDrive(app.Ended)
				if got, want := h.roles()[2], "tool:"+fmt.Sprintf(tt.want, exec); got != want {
					t.Fatalf("receipt %q, want %q", got, want)
				}
				meta := customs(h, runevent.ToolResultMetadataName)
				if want := `{"tool_call_id":"d","background_task":{"task_id":"` + string(exec) + `","status":"running"}}`; len(meta) != 1 || string(meta[0]) != want {
					t.Fatalf("metadata %s, want %s", meta, want)
				}
			})
		}
	})
}

// Port of TestResumeRecordsTheAnswerAQuestionConsumed and the settled side
// of TestAGUIStreamEncoder_AskUserAndToolResultSameChunk: the resumed
// attempt writes the settler's text with its card, and streams the
// question's status right before the result; the timeout's text reaches
// the model as the inbox wrote it.
func TestResumeWritesTheSettledQuestion(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, c := range []struct {
			name   string
			kind   domain.SettleKind
			text   string
			status string
		}{
			{"answered", domain.SettleAnswer, `User has answered your questions: "color?"="blue".`, "answered"},
			{"timed out", domain.SettleTimeout, "No response: the user was away for 30s without answering.", "timed_out"},
			{"superseded", domain.SettleCancelled, "No answer: the user sent a new message instead of answering these questions.", "superseded"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{calls: []schema.ToolCall{call("q", "ask", `{"q":"color?"}`)}, stop: "tool_calls"})
				h.tool("ask", asker, deferring(tool.DeferQuestion))
				h.mustDrive(app.Parked)
				key := domain.CallKey{Node: h.mem.Nodes()[1].ID}
				display := `{"ask_user_question":{"status":"` + c.status + `"}}`
				status := `{"tool_call_id":"q","status":"` + c.status + `"}`
				h.mem.Answer(domain.Settlement{Key: key, Kind: c.kind, Intent: domain.IntentQuestion, Payload: c.text,
					Display: []byte(display), Status: []byte(status)})
				h.model.turns = []turn{{text: "ok", stop: "stop"}}
				h.mustDrive(app.Ended)
				resumed := h.mem.lease.Gen
				if got := h.roles()[2]; got != "tool:"+c.text {
					t.Fatalf("result %q", got)
				}
				if got := string(h.mem.Nodes()[2].Meta.Display); got != display {
					t.Fatalf("display %s", got)
				}
				var seq []string
				// What the resuming gen wrote; the parked gen showed the
				// question pending.
				for _, ch := range h.mem.Chunks() {
					if ch.Cursor.Gen == resumed && ch.Event.Name == "ask_user_question" || ch.Event.Name == "tool_result_metadata" || ch.Event.Type == "TOOL_CALL_RESULT" {
						seq = append(seq, string(ch.Event.Type)+ch.Event.Name+string(ch.Event.Value))
					}
				}
				metadata := `CUSTOMtool_result_metadata{"tool_call_id":"q","ask_user_question":{"status":"` + c.status + `"}}`
				if want := []string{"CUSTOMask_user_question" + status, "TOOL_CALL_RESULT", metadata}; !slices.Equal(seq, want) {
					t.Fatalf("events %v, want %v", seq, want)
				}
			})
		}
	})
}

// A tool's own events (the machine_mount of an approved mount) are shown
// on the run's stream right before its result, and are not history.
func TestToolEventsBeforeResult(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []schema.ToolCall{call("u", "use", "{}")}, stop: "tool_calls"}, turn{text: "ok", stop: "stop"})
		mount, err := runevent.NewCustom(runevent.MachineMountName, runevent.MachineMount{MachineID: "m1"})
		if err != nil {
			t.Fatal(err)
		}
		h.tool("use", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			o, err := reply("switched")(ctx, inv)
			o.Events = []runevent.Event{mount}
			return o, err
		})
		h.mustDrive(app.Ended)
		var seq []string
		for _, c := range h.mem.Chunks() {
			switch {
			case c.Event.Type == runevent.Custom && c.Event.Name == runevent.MachineMountName:
				seq = append(seq, "mount:"+string(c.Event.Value))
			case c.Event.Type == runevent.ToolCallResult:
				seq = append(seq, "result:"+c.Event.Content)
			}
		}
		if want := []string{`mount:{"machine_id":"m1"}`, "result:switched"}; !slices.Equal(seq, want) {
			t.Fatalf("stream %v, want %v", seq, want)
		}
		if got := h.roles(); got[2] != "tool:switched" {
			t.Fatalf("history = %v", got)
		}
	})
}
