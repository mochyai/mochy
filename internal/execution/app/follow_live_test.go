package app

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// TestFollowLiveSkipsDurableReads: while this process writes the stream
// and only the LiveHub wakes the reader, live chunks cost no durable head
// read; a durable wake (here the flush and the Seal's commit) reads it
// again, so the reader still ends at the durable Seal.
func TestFollowLiveSkipsDurableReads(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.batch.flush()
	got := make(chan step, 16)
	go func() {
		defer close(got)
		for it, err := range h.Follow(ctx, owner, "root", kernel.Cursor{}) {
			if err != nil {
				return
			}
			got <- step{it.Reset, it.Chunk.Seq}
		}
	}()
	next := func() step {
		t.Helper()
		select {
		case s := <-got:
			return s
		case <-time.After(time.Second):
			t.Fatal("no step")
			return step{}
		}
	}
	if s := next(); s != (step{true, 1}) {
		t.Fatalf("first = %v", s)
	}
	base := h.db.heads.Load()
	const live = 5
	for i := range live {
		if err := h.Emit(a, 1, payloads("x")); err != nil {
			t.Fatal(err)
		}
		if s := next(); s.seq != int64(i+2) {
			t.Fatalf("live step %d = %v", i, s)
		}
	}
	// The first live chunk may arrive while the reader waits in a durable
	// plan, which reads the head once more; later ones read none.
	if n := h.db.heads.Load() - base; n > 1 {
		t.Fatalf("%d durable head reads for %d live chunks, want at most 1", n, live)
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	var last step
	for s := range got {
		last = s
	}
	if last.seq != live+2 {
		t.Fatalf("follow ended at %v, want the seal at %d", last, live+2)
	}
}

// TestFollowWakesWhenHeldAfterGenStartHint: the store sends a commit's
// Hints before its OnCommit callbacks, so a reader can read the GenStart
// before the attempt's commit makes the LiveHub hold the stream. It waits
// then, and the next chunk, which only the LiveHub has until the cut,
// still reaches it.
func TestFollowWakesWhenHeldAfterGenStartHint(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, _, err := h.Start(ctx, rootCmd("root")); err != nil {
		t.Fatal(err)
	}
	lease := h.claim(t, kernel.WriterKey("b1"))
	base := parkedFollowers()
	got, next := followSteps(t, h, "root", 16)
	waitFor(t, "the reader to wait for the GenStart", func() bool { return parkedFollowers() > base })
	// Between the GenStart's Hint and its OnCommit: the reader reads the
	// GenStart and waits again before the LiveHub holds the stream.
	h.db.hinted = func() {
		if s := next(); s != (step{true, 1}) {
			t.Errorf("first = %v", s)
		}
		waitFor(t, "the reader to wait past the GenStart", func() bool { return parkedFollowers() > base })
	}
	a, err := h.OpenAttempt(ctx, "root", lease, 1, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Emit(a, 1, payloads("x")); err != nil {
		t.Fatal(err)
	}
	if s := next(); s.seq != 2 {
		t.Fatalf("live chunk = %v, want seq 2", s)
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	for range got {
	}
}

// parkedFollowers counts the goroutines waiting in Follow's waitFrom.
func parkedFollowers() int {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	return strings.Count(string(buf), ").waitFrom(")
}
