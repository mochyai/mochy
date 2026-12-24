package app

import (
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit"
)

// followSteps starts Follow on id from zero, buffering up to buf steps;
// next waits for one.
func followSteps(t *testing.T, h *harness, id kernel.ExecID, buf int) (<-chan step, func() step) {
	t.Helper()
	got := make(chan step, buf)
	go func() {
		defer close(got)
		for it, err := range h.Follow(ctx, owner, id, kernel.Cursor{}) {
			if err != nil {
				return
			}
			got <- step{it.Reset, it.Chunk.Seq}
		}
	}()
	return got, func() step {
		t.Helper()
		select {
		case s := <-got:
			return s
		case <-time.After(testkit.Patience):
			t.Fatal("no step")
			return step{}
		}
	}
}

// waitFor polls cond until it holds or testkit.Patience has passed.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	testkit.Eventually(t, what, testkit.Patience, cond)
}

// TestFollowOwnFlushReadsNoHead: this process's batcher flushing chunks a
// reader already took from the LiveHub costs that reader no durable read,
// and it still takes the next live chunks and ends at the Seal.
func TestFollowOwnFlushReadsNoHead(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.batch.flush()
	got, next := followSteps(t, h, "root", 64)
	if s := next(); s != (step{true, 1}) {
		t.Fatalf("first = %v", s)
	}
	seq := int64(1)
	for range 3 {
		if err := h.Emit(a, 1, payloads("x")); err != nil {
			t.Fatal(err)
		}
		if seq++; next().seq != seq {
			t.Fatalf("live step %d missing", seq)
		}
		base := h.db.heads.Load()
		h.batch.flush()
		// The reader takes the own wake before it can block for the next
		// live chunk, so any read it costs lands before that chunk does.
		waitFor(t, "the own wake taken", func() bool { return h.db.tail.ownPending() == 0 })
		if err := h.Emit(a, 1, payloads("y")); err != nil {
			t.Fatal(err)
		}
		if seq++; next().seq != seq {
			t.Fatalf("step %d after a flush missing", seq)
		}
		if n := h.db.heads.Load() - base; n != 0 {
			t.Fatalf("%d durable head reads around an own flush, want 0", n)
		}
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	var last step
	for s := range got {
		last = s
	}
	if last.seq != seq+1 {
		t.Fatalf("follow ended at %v, want the seal at %d", last, seq+1)
	}
}

// TestFollowForeignWakeReadsHead: a wake that is not this process's own
// flush (another writer's commit, a Resync) reads the head again even
// while the LiveHub holds the reader's cursor, so a takeover elsewhere is
// seen without waiting for this writer to drop the stream.
func TestFollowForeignWakeReadsHead(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.batch.flush()
	_, next := followSteps(t, h, "root", 64)
	next()
	if err := h.Emit(a, 1, payloads("x")); err != nil {
		t.Fatal(err)
	}
	next()
	base := h.db.heads.Load()
	h.db.tail.wakeAll()
	waitFor(t, "a durable head read", func() bool { return h.db.heads.Load() > base })
}

// TestFollowLagsPastLiveWindow: a reader the LiveHub's window has moved
// past, woken by an own flush, reads the rest from the durable log and
// misses nothing.
func TestFollowLagsPastLiveWindow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.hub = NewLiveHub(4)
	a := h.startRoot(t, "root")
	h.batch.flush()
	// One step of buffer: the reader blocks on its second step while the
	// writer moves the window past it.
	got, next := followSteps(t, h, "root", 1)
	if s := next(); s != (step{true, 1}) {
		t.Fatalf("first = %v", s)
	}
	const n = 12
	for range n {
		if err := h.Emit(a, 1, payloads("x")); err != nil {
			t.Fatal(err)
		}
	}
	h.batch.flush()
	for want := int64(2); want <= n+1; want++ {
		if s := next(); s.seq != want {
			t.Fatalf("step %v, want seq %d", s, want)
		}
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	var last step
	for s := range got {
		last = s
	}
	if last.seq != n+2 {
		t.Fatalf("follow ended at %v, want the seal at %d", last, n+2)
	}
}

// TestFollowLagsUnflushedReadsNoHead: a reader that falls more than the
// LiveHub's window behind while nothing is flushed (a run stream that is
// only written at its cut) still reads on from the LiveHub, one chunk at a
// time, without a durable head read per chunk; the cut then ends it.
func TestFollowLagsUnflushedReadsNoHead(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.hub = NewLiveHub(4)
	a := h.startRoot(t, "root")
	got, next := followSteps(t, h, "root", 1)
	if s := next(); s != (step{true, 1}) {
		t.Fatalf("first = %v", s)
	}
	const n = 12
	for range n {
		if err := h.Emit(a, 1, payloads("x")); err != nil {
			t.Fatal(err)
		}
	}
	base := h.db.heads.Load()
	for want := int64(2); want <= n+1; want++ {
		if s := next(); s.seq != want {
			t.Fatalf("step %v, want seq %d", s, want)
		}
	}
	if d := h.db.heads.Load() - base; d > 1 {
		t.Fatalf("%d durable head reads while the reader caught up, want at most 1", d)
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	var last step
	for s := range got {
		last = s
	}
	if last.seq != n+2 {
		t.Fatalf("follow ended at %v, want the seal at %d", last, n+2)
	}
}
