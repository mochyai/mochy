package app

import (
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// in runs f in one fake Tx.
func (h *harness) in(f func(u Unit) error) error { return h.db.Do(ctx, f) }

func (h *harness) closeIn(exec kernel.ExecID, lease kernel.LeaseRef) error {
	return h.in(func(u Unit) error {
		return h.EndTree(ctx, u, exec, lease, domain.InterruptedOutcome("closed"), domain.ResultRef{})
	})
}

func (h *harness) leaseHeld(key string) bool {
	var held bool
	h.db.view(func(st *fakeState) { held = st.leases[key].held })
	return held
}

func wantKinds(t *testing.T, h *harness, id kernel.ExecID, want ...domain.ChunkKind) {
	t.Helper()
	if got := kinds(h.chunks(id)); !slices.Equal(got, want) {
		t.Fatalf("%s chunks = %v, want %v", id, got, want)
	}
}

func wantInterrupted(t *testing.T, h *harness, id kernel.ExecID, reason string) {
	t.Helper()
	e := h.exec(t, id)
	if !e.IsEnded() || e.Outcome().Status != domain.Interrupted || e.Outcome().Reason != reason {
		t.Fatalf("%s = %s %+v, want interrupted %q", id, e.State(), e.Outcome(), reason)
	}
}

func TestCloseInLiveAttemptFlushesUncutChunks(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.Emit(a, 1, payloads("queued"))
	if err := h.closeIn("root", a.Lease()); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, h, "root", domain.ChunkGenStart, domain.ChunkData, domain.ChunkSeal)
	wantInterrupted(t, h, "root", "closed")
	wantErr(t, a.Err(), ErrAttemptClosed)
	if _, ok := h.Live(a.Lease()); ok {
		t.Fatal("closed attempt still live")
	}
}

func TestCloseInWithoutAttemptWritesGenStartAndSeal(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	_, l, err := h.Start(ctx, toolCmd("t1", root.Exec()))
	if err != nil || l == nil {
		t.Fatalf("Start tool: %v lease %v", err, l)
	}
	if err := h.closeIn("t1", *l); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, h, "t1", domain.ChunkGenStart, domain.ChunkSeal)
	if cs := h.chunks("t1"); cs[0].Gen != l.Gen || cs[1].Gen != l.Gen {
		t.Fatalf("chunks not under the given lease: %+v", cs)
	}
	wantInterrupted(t, h, "t1", "closed")
	if h.leaseHeld(l.Key) {
		t.Fatal("exec-key lease not released")
	}

	// Ended: a second close, and one of an unknown exec, are no-ops.
	if err := h.closeIn("t1", *l); err != nil {
		t.Fatalf("second CloseIn: %v", err)
	}
	if err := h.closeIn("nope", *l); err != nil {
		t.Fatalf("CloseIn unknown: %v", err)
	}
	wantKinds(t, h, "t1", domain.ChunkGenStart, domain.ChunkSeal)
}

func TestCloseInTwiceOnLiveAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	if err := h.closeIn("root", a.Lease()); err != nil {
		t.Fatal(err)
	}
	if err := h.closeIn("root", a.Lease()); err != nil {
		t.Fatalf("second CloseIn: %v", err)
	}
	wantKinds(t, h, "root", domain.ChunkGenStart, domain.ChunkSeal)
}

func TestCloseInRollbackKeepsAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.Emit(a, 1, payloads("a"))
	h.db.fails = 1
	wantErr(t, h.closeIn("root", a.Lease()), errInjected)
	if a.Err() != nil || h.exec(t, "root").IsEnded() {
		t.Fatalf("after rollback: attempt err %v", a.Err())
	}
	if err := h.closeIn("root", a.Lease()); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, h, "root", domain.ChunkGenStart, domain.ChunkData, domain.ChunkSeal)
}

func (h *harness) endRoot(root *Attempt) error {
	return h.in(func(u Unit) error {
		return h.EndIn(ctx, u, root, domain.Outcome{Status: domain.Completed}, domain.ResultRef{})
	})
}

// A child attempt this process holds ends under its own lease in the
// root's end Tx, its uncut chunks flushed.
func TestEndTreeLiveChildAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	tool := h.startTool(t, "t1", root)
	if err := h.Emit(tool, 1, payloads("out")); err != nil {
		t.Fatal(err)
	}
	if err := h.endRoot(root); err != nil {
		t.Fatal(err)
	}
	wantKinds(t, h, "t1", domain.ChunkGenStart, domain.ChunkData, domain.ChunkSeal)
	wantInterrupted(t, h, "t1", "parent ended")
	wantErr(t, tool.Err(), ErrAttemptClosed)
	wantErr(t, root.Err(), ErrAttemptClosed)
}

// The walk follows foreground edges only, and under a work-driven child
// it stops: that child takes the stop path (a never-started item is
// voided), a background child is left alone, a grandchild under an ended
// tool ends with it.
func TestEndTreeStopsAtWorkAndBackground(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	tool := h.startTool(t, "t1", root)
	h.startTool(t, "t2", tool)
	h.startTool(t, "bg", root)
	if _, _, err := h.Start(ctx, StartCmd{ID: "sub", Kind: domain.KindRun, Parent: "root", Delivery: domain.Foreground,
		Work: "w-sub", Owner: "o1", Branch: "b2", RootRun: "r1"}); err != nil {
		t.Fatal(err)
	}
	h.db.view(func(st *fakeState) {
		r := st.execs["bg"]
		r.snap.Delivery, r.snap.Work = domain.Background, "w-bg"
		st.execs["bg"] = r
	})
	if err := h.endRoot(root); err != nil {
		t.Fatal(err)
	}
	wantInterrupted(t, h, "t1", "parent ended")
	wantInterrupted(t, h, "t2", "parent ended")
	if e := h.exec(t, "sub"); e.State() != domain.StateStopping || e.CancelReason() != domain.ParentCascade {
		t.Fatalf("sub = %s %s, want stopping as a parent cascade", e.State(), e.CancelReason())
	}
	if h.exec(t, "bg").State() != domain.StateLive {
		t.Fatal("background child stopped with its parent")
	}
	h.db.view(func(st *fakeState) {
		if !slices.Equal(st.voided, []workdomain.ItemID{"w-sub"}) {
			t.Errorf("voided %v, want the child run's item", st.voided)
		}
	})
}

// closeFound closes a's execution as EndTree does once Live has found a,
// after a stopped: a back in the registry holds open the window between
// Live and a's lock, in which another Tx's OnCommit stops it.
func (h *harness) closeFound(a *Attempt) error {
	h.reg.add(a)
	return h.closeIn(a.Exec(), a.Lease())
}

// A replay of an end that committed is a no-op even when it finds the
// attempt before that end's OnCommit stops it.
func TestEndTreeReplayFindsAttemptStoppedByItsEnd(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	if err := h.closeIn("root", a.Lease()); err != nil {
		t.Fatal(err)
	}
	if err := h.closeFound(a); err != nil {
		t.Fatalf("replay: %v", err)
	}
	wantKinds(t, h, "root", domain.ChunkGenStart, domain.ChunkSeal)
	wantInterrupted(t, h, "root", "closed")
}

// An attempt that stopped for another reason still fails the end of its
// execution, which stays open and unwritten.
func TestEndTreeFindsAttemptStoppedOpen(t *testing.T) {
	t.Parallel()
	t.Run("handed over", func(t *testing.T) {
		h := newHarness(t)
		root := h.startRoot(t, "root")
		tool := h.startTool(t, "t1", root)
		err := h.SetDelivery(ctx, SetDeliveryCmd{ID: "t1", D: domain.Background, Item: "w-await", Attempt: tool})
		if err != nil {
			t.Fatal(err)
		}
		<-tool.Done()
		before := kinds(h.chunks("t1"))
		wantErr(t, h.closeFound(tool), ErrAttemptClosed)
		if h.exec(t, "t1").IsEnded() {
			t.Fatal("handed-over execution ended")
		}
		wantKinds(t, h, "t1", before...)
	})
	t.Run("lease lost", func(t *testing.T) {
		h := newHarness(t)
		a := h.startRoot(t, "root")
		if err := h.Emit(a, 1, payloads("a")); err != nil {
			t.Fatal(err)
		}
		// Another process takes the branch over.
		h.db.expire(kernel.WriterKey("b1"))
		h.claim(t, kernel.WriterKey("b1"))
		h.batch.flush()
		<-a.Done()
		wantErr(t, h.closeFound(a), ErrLeaseLost)
		if h.exec(t, "root").IsEnded() {
			t.Fatal("execution ended under a lost lease")
		}
		wantKinds(t, h, "root", domain.ChunkGenStart)
	})
}
