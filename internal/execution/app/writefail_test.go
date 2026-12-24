package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// Ports TestEventWriteFailureStreamsLiveAndEndsAtTheBarrier at execution's
// seam: while every write of the stream fails, a reader still gets each
// chunk live; the round's cut fails with the store's error and keeps the
// chunks, which the next committed Tx writes once, so the reader ends at
// the durable seal having seen every chunk once.
func TestWriteFailureStreamsLiveAndKeepsTheCut(t *testing.T) {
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
	for i, p := range []string{"doomed", "words"} {
		if err := h.Emit(a, 1, payloads(p)); err != nil {
			t.Fatal(err)
		}
		if s := next(); s.seq != int64(i+2) {
			t.Fatalf("live step %d = %v", i, s)
		}
	}
	h.db.fails = 1
	if err := h.cut(a); !errors.Is(err, errInjected) {
		t.Fatalf("cut = %v, want the store's error", err)
	}
	if n := len(h.chunks("root")); n != 1 {
		t.Fatalf("durable chunks after the failed cut %d, want 1", n)
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Failed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	var rest []int64
	for s := range got {
		rest = append(rest, s.seq)
	}
	if !slices.Equal(rest, []int64{4}) {
		t.Fatalf("reader after the live chunks got %v, want only the seal at 4", rest)
	}
	if ks := kinds(h.chunks("root")); !slices.Equal(ks, []domain.ChunkKind{domain.ChunkGenStart, domain.ChunkData, domain.ChunkData, domain.ChunkSeal}) {
		t.Fatalf("durable %v", ks)
	}
}
