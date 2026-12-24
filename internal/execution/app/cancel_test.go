package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// TestCancelEndedIsIdempotent: cancelling an execution that has ended
// answers its outcome and touches no work item. data's
// testServiceCancelIdempotent has the other half: the stop, the released
// exec key and its refused writes.
func TestCancelEndedIsIdempotent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	o := domain.Outcome{Status: domain.Completed}
	if err := h.End(ctx, a, o, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		res, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "root", Reason: domain.UserStop})
		if err != nil || res.State != domain.StateDelivered || res.Outcome != o || res.Early {
			t.Fatalf("Cancel = %+v, %v", res, err)
		}
	}
	h.db.view(func(st *fakeState) {
		if len(st.voided)+len(st.woken) != 0 {
			t.Errorf("work stopped for an ended execution: %v %v", st.voided, st.woken)
		}
	})
}

func TestCancelPaths(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	h.startTool(t, "fg", root)
	h.startTool(t, "bg", root)
	h.db.view(func(st *fakeState) {
		r := st.execs["bg"]
		r.snap.Delivery, r.snap.Work = domain.Background, "w-bg"
		st.execs["bg"] = r
	})

	_, err := h.Cancel(ctx, CancelCmd{Owner: "o2", ID: "root", Reason: domain.UserStop})
	wantErr(t, err, ErrNotFound)
	if h.exec(t, "root").State() != domain.StateLive {
		t.Fatal("another owner's cancel changed the execution")
	}

	watch, release := h.StopWatch().Watch(ctx, "fg", "o1")
	defer release()
	res, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "root", Reason: domain.UserStop})
	if err != nil || res.State != domain.StateStopping {
		t.Fatalf("Cancel = %+v, %v", res, err)
	}
	h.db.view(func(st *fakeState) {
		if !slices.Equal(st.voided, []workdomain.ItemID{"w-root"}) || len(st.woken) != 0 {
			t.Errorf("work voided %v woken %v, want only the root's item voided", st.voided, st.woken)
		}
	})
	// The stop marks the target only: its foreground children end with it,
	// in the Tx that ends it (EndTree), not one by one here.
	if h.exec(t, "fg").State() != domain.StateLive {
		t.Fatal("a stop wrote the foreground child")
	}
	if h.exec(t, "bg").State() != domain.StateLive {
		t.Fatal("background child must survive its parent's cancel")
	}
	select {
	case <-watch.Done():
		t.Fatalf("foreground child stopped on its own: %v", context.Cause(watch))
	default:
	}
}

// Cancel is the one stop path for every reason: the target's attempt
// here stops on commit with the target's own reason, and only the target
// is written; a started work item is woken, not voided.
// A failed record and an unknown reason stop nothing.
func TestCancelPathsPerReason(t *testing.T) {
	t.Parallel()
	for _, r := range []domain.CancelReason{domain.UserStop, domain.ParentCascade, domain.Deleted, domain.Superseded} {
		t.Run(string(r), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.startTool(t, "fg", h.startRoot(t, "root"))
				h.db.view(func(st *fakeState) { st.started = map[workdomain.ItemID]bool{"w-root": true} })
				actx, release := h.StopWatch().Watch(ctx, "root", "o1")
				defer release()
				if _, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "root", Reason: r}); err != nil {
					t.Fatal(err)
				}
				if err := stopsOf(t, actx); err.Error() != r.Stop().Error() || !errors.Is(err, domain.ErrStopped) {
					t.Fatalf("attempt stopped with %v, want %v", err, r.Stop())
				}
				if got := h.exec(t, "root").CancelReason(); got != r {
					t.Fatalf("root reason %q, want %q", got, r)
				}
				if got := h.exec(t, "fg").State(); got != domain.StateLive {
					t.Fatalf("child %s, want live until its parent ends", got)
				}
				h.db.view(func(st *fakeState) {
					if len(st.voided) != 0 || !slices.Equal(st.woken, []workdomain.ItemID{"w-root"}) {
						t.Errorf("started item voided %v woken %v, want woken", st.voided, st.woken)
					}
				})
			})
		})
	}
	t.Run("unknown reason", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t)
			h.startRoot(t, "root")
			actx, release := h.StopWatch().Watch(ctx, "root", "o1")
			defer release()
			if _, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "root", Reason: "bogus"}); !errors.Is(err, domain.ErrInvalidExecution) {
				t.Fatalf("Cancel = %v", err)
			}
			stillRunning(t, actx)
		})
	})
}

func TestCancelBeforeStart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	res, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "late", Reason: domain.UserStop})
	if err != nil || !res.Early {
		t.Fatalf("Cancel = %+v, %v", res, err)
	}
	// Another owner's stop for the same ID is not consumed by o1's Start.
	h.Cancel(ctx, CancelCmd{Owner: "o2", ID: "other", Reason: domain.UserStop})
	e, _, err := h.Start(ctx, rootCmd("late"))
	if err != nil || e.State() != domain.StateStopping {
		t.Fatalf("Start after stop = %v, %v", e.State(), err)
	}
	h.db.view(func(st *fakeState) {
		if !slices.Contains(st.voided, "w-late") {
			t.Errorf("work item not voided with the start: %v", st.voided)
		}
	})
	e, _, _ = h.Start(ctx, rootCmd("other"))
	if e.State() != domain.StateLive {
		t.Fatalf("o2's stop leaked into o1's start: %s", e.State())
	}
	// Opening the stopping root writes GenStart and flags CancelRequested
	// without closing it ahead of its owner's EndTree.
	a, err := h.OpenAttempt(ctx, "late", h.claim(t, kernel.WriterKey("b1")), 1, false, nil)
	if err != nil || a.Err() != nil || !a.CancelRequested || h.exec(t, "late").IsEnded() {
		t.Fatalf("attempt = %v (err=%v cancel=%v ended=%v), %v", a, a.Err(), a.CancelRequested, h.exec(t, "late").IsEnded(), err)
	}
	if got := kinds(h.chunks("late")); !slices.Equal(got, []domain.ChunkKind{domain.ChunkGenStart}) {
		t.Fatalf("chunks = %v", got)
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Cancelled, Reason: string(domain.UserStop)}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	if got := kinds(h.chunks("late")); !slices.Equal(got, []domain.ChunkKind{domain.ChunkGenStart, domain.ChunkSeal}) {
		t.Fatalf("chunks after End = %v", got)
	}
}

func TestStartUnderCancellingParent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "root", Reason: domain.UserStop})
	_, l, err := h.Start(ctx, toolCmd("t1", "root"))
	if err != nil || l == nil {
		t.Fatal(err)
	}
	if h.exec(t, "t1").State() != domain.StateStopping {
		t.Fatal("foreground child under a cancelling parent must start cancelling")
	}
	a, err := h.OpenAttempt(ctx, "t1", *l, 0, false, root)
	if err != nil || a.Err() != nil || h.exec(t, "t1").IsEnded() || !a.CancelRequested {
		t.Fatalf("attempt on a cancelling child: %v (ended=%v cancel=%v)", err, h.exec(t, "t1").IsEnded(), a.CancelRequested)
	}
}
