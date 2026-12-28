package loop_test

import (
	"context"
	"strings"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
)

// A parked attempt resumes a question its question execution concluded
// with one result and one terminal ask_user_question event, and
// claims the result: the next attempt writes neither again.
func TestConcludedQuestionResumesOnce(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, c := range []struct {
			name   string
			o      inboxdomain.Outcome
			status string
		}{
			{"timed out", inboxdomain.TimedOut(), runevent.QuestionTimedOut},
			{"superseded", inboxdomain.Superseded(""), runevent.QuestionSuperseded},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{calls: []llm.ToolCall{call("q", "ask", `{"q":"color?"}`)}, stop: "tool_calls"})
				h.tool("ask", asker, deferring(tool.DeferQuestion))
				h.ports = func(p *app.Ports) { p.Settlements = app.Settlements{Inbox: h.mem.d.Stores.Inbox, Exec: h.mem.d.Exec} }
				h.mustDrive(app.Parked)
				key := domain.CallKey{Node: h.mem.Nodes()[1].ID}
				q := inboxdomain.QuestionIDFor("r1", domain.CallID(key))
				h.mem.tx(func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
					_, err := inboxapp.ConcludeIn(ctx, h.mem.d.Exec, l, q, "b1", c.o)
					return err
				})
				h.model.turns = []turn{{text: "fine", stop: "stop"}}
				h.mustDrive(app.Ended)
				terminal, results := 0, 0
				for _, ch := range h.mem.Chunks() {
					switch {
					case ch.Event.Type == runevent.ToolCallResult:
						results++
					case ch.Event.Name == runevent.AskUserQuestionName && string(ch.Event.Value) != "" &&
						!strings.Contains(string(ch.Event.Value), `"`+runevent.QuestionPending+`"`):
						terminal++
						if !strings.Contains(string(ch.Event.Value), `"`+c.status+`"`) {
							t.Fatalf("terminal event %s, want %s", ch.Event.Value, c.status)
						}
					}
				}
				if terminal != 1 || results != 1 {
					t.Fatalf("%d terminal events and %d results, want one each", terminal, results)
				}
				var e *execdomain.Execution
				h.mem.tx(func(ctx context.Context, tx store.Tx, _ *actapp.Listing) error {
					var err error
					e, _, err = h.mem.d.ExecStore.Bind(tx).Executions().Get(ctx, inboxapp.QuestionExec(q))
					return err
				})
				if e.State() != execdomain.StateDelivered || e.Route() != execdomain.ToParent {
					t.Fatalf("question execution %s %s, want delivered to the run", e.State(), e.Route())
				}
				text, _ := inboxapp.Text(questionOf(t, h, q), c.o)
				if got := h.roles(); len(got) != 4 || got[2] != "tool:"+text {
					t.Fatalf("history %v, want the question's result once", got)
				}
			})
		}
	})
}

func questionOf(t *testing.T, h *harness, id inboxdomain.QuestionID) inboxdomain.Question {
	t.Helper()
	q, err := h.mem.d.Inbox.Question(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return q
}
