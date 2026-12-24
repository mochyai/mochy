package loop_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/schema"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/tool"
)

// readCounter counts the history reads an attempt makes.
type readCounter struct {
	app.HistoryReader
	n atomic.Int64
}

func (c *readCounter) ReadMessages(ctx context.Context, b kernel.BranchID) (convapp.History, error) {
	c.n.Add(1)
	return c.HistoryReader.ReadMessages(ctx, b)
}

// An attempt reads the branch history once, when it starts, and folds what
// it commits itself from then on: rounds, tool results and a parked wait
// add no read, and an attempt that resumes an answer, or takes over a
// yielded one, reads once again for itself.
func TestAttemptReadsHistoryOnce(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		counted := func(h *harness) *readCounter {
			c := &readCounter{}
			h.ports = func(p *app.Ports) {
				c.HistoryReader, p.History = p.History, c
				p.Settlements = app.Settlements{Inbox: h.mem.d.Stores.Inbox, Exec: h.mem.d.Exec}
			}
			return c
		}
		t.Run("fresh attempt over several rounds", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t,
				turn{calls: []schema.ToolCall{call("a", "read", "{}")}},
				turn{calls: []schema.ToolCall{call("b", "read", "{}"), call("c", "read", "{}")}},
				turn{text: "done"})
			h.tool("read", idem, reply("file"))
			reads := counted(h)
			h.mustDrive(app.Ended)
			if got := reads.n.Load(); got != 1 {
				t.Fatalf("history reads = %d, want 1 for 3 rounds and 3 tool results", got)
			}
		})
		t.Run("answer wake and takeover", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, turn{calls: []schema.ToolCall{call("q", "ask", "{}")}}, turn{text: "answered"})
			h.tool("ask", asker, deferring(tool.DeferQuestion))
			reads := counted(h)
			h.mustDrive(app.Parked)
			if got := reads.n.Load(); got != 1 {
				t.Fatalf("history reads after the first attempt parked = %d, want 1", got)
			}
			drain := make(chan struct{})
			close(drain)
			spec := app.AttemptSpec{Run: "r1", Exec: "rx1", Owner: "o1", Tree: "t1", Branch: "b1", RootRun: "r1", Lease: h.mem.TakeLease()}
			if res, err := h.driver().Drive(t.Context(), app.DriveInput{Spec: spec, Drain: drain}); err != nil || res.Kind != app.Yielded {
				t.Fatalf("drain %+v, %v", res, err)
			}
			if got := reads.n.Load(); got != 2 {
				t.Fatalf("history reads after a taken-over attempt yielded = %d, want 2", got)
			}
			qs, err := h.mem.d.Stores.Questions().PendingUnder(t.Context(), principal, "r1")
			if err != nil || len(qs) != 1 {
				t.Fatalf("pending questions %v: %v", qs, err)
			}
			if _, err := h.mem.d.Stores.Questions().Answer(t.Context(), principal, qs[0].Question.ID(), inboxdomain.Answer{Selections: []inboxdomain.Selection{{Labels: []string{"a"}}}}); err != nil {
				t.Fatal(err)
			}
			h.mustDrive(app.Ended)
			if got := reads.n.Load(); got != 3 {
				t.Fatalf("history reads after the answer woke the run = %d, want 3 (one per attempt)", got)
			}
		})
	})
}
