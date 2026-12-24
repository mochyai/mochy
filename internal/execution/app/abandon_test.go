package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func (h *harness) abandon(t *testing.T, end AttemptEnd) {
	t.Helper()
	if err := h.db.Do(ctx, func(u Unit) error { return h.Abandon(ctx, u, end) }); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
}

// A background command's process dies: work ends its item finally and the hook ends
// the root with its foreground subtree in the same Tx. The orphaned tool's
// exec key is still held, which fails that Tx, so work retries; once the
// lease expires the retry ends both.
func TestCrashRecoveryEndsTree(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startCommand(t, "root")
	tool := h.startTool(t, "t1", root)
	h.Emit(root, 1, payloads("lost"))
	tool.stop(errTestRollback) // its process is gone; the key stays held

	h.abandon(t, AttemptEnd{Item: "w-root", Lease: root.Lease(), Final: false})
	if h.exec(t, "root").IsEnded() {
		t.Fatal("a non-final attempt end must not close the execution")
	}
	err := h.db.Do(ctx, func(u Unit) error {
		return h.Abandon(ctx, u, AttemptEnd{Item: "w-root", Lease: root.Lease(), Final: true})
	})
	wantErr(t, err, ErrLeaseHeld)
	if h.exec(t, "root").IsEnded() || h.exec(t, "t1").IsEnded() {
		t.Fatal("a failed end Tx ended something")
	}
	h.db.expire(kernel.ExecFenceKey("t1"))
	h.abandon(t, AttemptEnd{Item: "w-root", Lease: root.Lease(), Final: true})
	r := h.exec(t, "root")
	if r.Outcome().Status != domain.Interrupted || r.Outcome().FailureKind == "" {
		t.Fatalf("root outcome = %+v", r.Outcome())
	}
	t1 := h.exec(t, "t1")
	if t1.State() != domain.StateDelivered || t1.Outcome().Status != domain.Interrupted {
		t.Fatalf("t1 = %s %+v, want delivered nowhere as interrupted", t1.State(), t1.Outcome())
	}
	h.abandon(t, AttemptEnd{Item: "w-root", Lease: root.Lease(), Final: true}) // already ended: no-op
}

// The subtree ends in the end Tx or not at all: a rolled-back end leaves
// the child live.
func TestEndTreeRollsBackWithTheEnd(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startCommand(t, "root")
	h.startTool(t, "t1", root)
	err := h.db.Do(ctx, func(u Unit) error {
		if err := h.Abandon(ctx, u, AttemptEnd{Item: "w-root", Lease: root.Lease(), Final: true}); err != nil {
			return err
		}
		return errTestRollback
	})
	wantErr(t, err, errTestRollback)
	if h.exec(t, "t1").IsEnded() || h.exec(t, "root").IsEnded() {
		t.Fatal("a rolled-back end ended the tree")
	}
}

var errTestRollback = errors.New("test rollback")

func TestAbandonUnopenedAttempt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.Start(ctx, cmdCmd("root"))
	lease := h.claim(t, kernel.ExecFenceKey("root"))
	h.abandon(t, AttemptEnd{Item: "w-root", Lease: lease, Final: true})
	want := []domain.ChunkKind{domain.ChunkGenStart, domain.ChunkSeal}
	if got := kinds(h.chunks("root")); !slices.Equal(got, want) {
		t.Fatalf("chunks = %v, want %v", got, want)
	}
}

func TestQueries(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	tool := h.startTool(t, "t1", root)
	if v, err := h.GetStatus(ctx, owner, "t1"); err != nil || v.Parent != "root" || v.State != domain.StateLive {
		t.Fatalf("GetStatus = %+v, %v", v, err)
	}
	_, err := h.GetStatus(ctx, kernel.Principal{Owner: "o2"}, "t1")
	wantErr(t, err, ErrNotFound)
	rows, err := h.Lineage(ctx, owner, "root")
	if err != nil || len(rows) != 2 || rows[0].Child != "root" || rows[1].Child != "t1" {
		t.Fatalf("Lineage = %+v, %v", rows, err)
	}
	_, err = h.Lineage(ctx, kernel.Principal{Owner: "o2"}, "root")
	wantErr(t, err, ErrNotFound)

	done := make(chan kernel.ExecID, 2)
	go func() {
		for e, err := range h.Await(ctx, []kernel.ExecID{"t1", "root"}) {
			if err != nil {
				return
			}
			done <- e.ID()
		}
		close(done)
	}()
	h.End(ctx, tool, domain.Outcome{Status: domain.Completed}, domain.ResultRef{})
	h.End(ctx, root, domain.Outcome{Status: domain.Completed}, domain.ResultRef{})
	var got []kernel.ExecID
	for id := range done {
		got = append(got, id)
	}
	slices.Sort(got)
	if !slices.Equal(got, []kernel.ExecID{"root", "t1"}) {
		t.Fatalf("Await = %v", got)
	}
}

func TestLiveHub(t *testing.T) {
	t.Parallel()
	hub := NewLiveHub(3)
	c := func(seq, gen int64) domain.Chunk { return domain.Chunk{Seq: seq, Gen: gen} }
	hub.Publish("x", []domain.Chunk{c(1, 1), c(2, 1), c(3, 1)})
	if cs := hub.After("x", kernel.Cursor{}); len(cs) != 3 {
		t.Fatalf("from zero = %v", cs)
	}
	hub.Publish("x", []domain.Chunk{c(3, 2), c(4, 2)}) // a new gen restarts at 3
	if cs := hub.After("x", kernel.Cursor{Gen: 1, Offset: 3}); cs != nil {
		t.Fatalf("a replaced chunk must not anchor a reader: %v", cs)
	}
	if cs := hub.After("x", kernel.Cursor{Gen: 2, Offset: 3}); len(cs) != 1 || cs[0].Seq != 4 {
		t.Fatalf("after 2.3 = %v", cs)
	}
	hub.Durable("x", 2)
	if cs := hub.After("x", kernel.Cursor{}); cs != nil {
		t.Fatalf("seq 1 left the window, a zero cursor must read durably: %v", cs)
	}
	wake, unwatch := hub.Watch("x")
	defer unwatch()
	hub.Drop("x")
	<-wake
	if cs, held := hub.Within("x", kernel.Cursor{}); cs != nil || held {
		t.Fatal("dropped stream still held")
	}
}

// cmdCmd is a background command root driven by work item w-<id>: the
// kind of execution Abandon closes; a run's root is left to the run.
func cmdCmd(id kernel.ExecID) StartCmd {
	return StartCmd{ID: id, Kind: domain.KindCommand, Delivery: domain.Background,
		Work: workdomain.ItemID("w-" + id), Owner: "o1", Branch: "b1", RootRun: "r1"}
}

// startCommand starts cmdCmd(id) under its exec key and opens it.
func (h *harness) startCommand(t *testing.T, id kernel.ExecID) *Attempt {
	t.Helper()
	if _, _, err := h.Start(ctx, cmdCmd(id)); err != nil {
		t.Fatalf("Start command: %v", err)
	}
	a, err := h.OpenAttempt(ctx, id, h.claim(t, kernel.ExecFenceKey(id)), 1, false, nil)
	if err != nil {
		t.Fatalf("OpenAttempt command: %v", err)
	}
	return a
}

// A run's root is the run's to end (its give-up): Abandon leaves
// it live.
func TestAbandonLeavesRunRoot(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	h.abandon(t, AttemptEnd{Item: "w-root", Lease: root.Lease(), Final: true, TimedOut: true})
	if e := h.exec(t, "root"); e.IsEnded() {
		t.Fatalf("Abandon ended a run root: %+v", e.Outcome())
	}
}
