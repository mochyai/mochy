package data_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// commitFault is one way the first COMMIT of a Tx can fail, and whether the
// caller of a standalone command is told so.
type commitFault struct {
	name string
	// scope puts the fault on the Txs run under ctx.
	scope func(f *storetest.CommitFault, ctx context.Context) context.Context
	// surfaced: an Tx whose COMMIT outcome is unknown is not redone, so its
	// caller gets ErrCommitUnknown and decides.
	surfaced bool
}

var errUnknownCommit = fmt.Errorf("%w: connection lost at COMMIT", store.ErrCommitUnknown)

var commitFaults = []commitFault{
	{"redo after a rolled-back commit", func(f *storetest.CommitFault, ctx context.Context) context.Context { return f.Every(ctx) }, false},
	{"commit unknown, written", func(f *storetest.CommitFault, ctx context.Context) context.Context {
		return f.Once(ctx, errUnknownCommit, true, nil)
	}, true},
	{"commit unknown, lost", func(f *storetest.CommitFault, ctx context.Context) context.Context {
		return f.Once(ctx, errUnknownCommit, false, nil)
	}, true},
}

// A COMMIT that fails, whether it rolled back or reports an unknown outcome
// while the writes landed, leaves the receipt, the folded change and the
// tree's version once: each write moves the version one step and its effect
// shows once, however many times its Tx ran. After an unknown outcome the
// caller asks again, and the second ask finds what landed or writes it.
func TestWritesSurviveCommitUnknown(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	engines(t, func(t *testing.T, h *harness) {
		for i, cf := range commitFaults {
			t.Run(cf.name, func(t *testing.T) {
				b := kernel.BranchID(fmt.Sprintf("u%d", i))
				h.fork(b, "", 0, 0)
				h.say(b, "user", "hi", nil)
				h.project(domain.RunStarted{Branch: b, Run: "r", ClientRun: "c"}, domain.RunEnded{Branch: b, Run: "r", Outcome: domain.OutcomeCompleted})

				step := func(what string, write func(ctx context.Context) error, check func(it domain.ListItem) bool) {
					t.Helper()
					before, failed := h.treeVersion("t"), f.Failed()
					err := write(cf.scope(f, t.Context()))
					if cf.surfaced != errors.Is(err, store.ErrCommitUnknown) || (!cf.surfaced && err != nil) {
						t.Fatalf("%s: err = %v, surfaced %v", what, err, cf.surfaced)
					}
					if f.Failed() == failed {
						t.Fatalf("%s: no COMMIT was faulted", what)
					}
					if cf.surfaced {
						if err := write(t.Context()); err != nil {
							t.Fatalf("%s again: %v", what, err)
						}
					}
					if it := h.items()[b]; !check(it) || h.treeVersion("t") != before+1 {
						t.Fatalf("%s: item %+v, version %d, want its effect and one step from %d", what, it, h.treeVersion("t"), before)
					}
				}
				step("mark unread", func(ctx context.Context) error {
					return app.NewMarkUnread(h.db, h.s.Bind).Do(ctx, alice, b)
				}, func(it domain.ListItem) bool { return it.ManualUnread && len(it.UnreadRuns) == 1 })
				step("ack", func(ctx context.Context) error {
					return app.NewAckRuns(h.db, h.s.Bind).Do(ctx, alice, "t", []kernel.RunID{"r"})
				}, func(it domain.ListItem) bool { return it.ManualUnread && len(it.UnreadRuns) == 0 })
				step("fold a title", func(ctx context.Context) error {
					return h.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
						return app.NewApply().Do(ctx, h.s.Bind(tx), []domain.Fact{domain.TitleSet{Branch: b, Title: "renamed"}})
					})
				}, func(it domain.ListItem) bool { return it.Title == "renamed" })
			})
		}
	}, matrix.Fault(f))
}
