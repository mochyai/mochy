package app

import (
	"runtime"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func liveChunks(gen int64, from, to int64) []domain.Chunk {
	var cs []domain.Chunk
	for s := from; s <= to; s++ {
		cs = append(cs, domain.Chunk{Seq: s, Gen: gen})
	}
	return cs
}

// TestLiveHubKeepsUnflushed: the window never drops a chunk that is not
// durable yet, so a reader anywhere after the durable tail reads on from
// the LiveHub; once chunks are durable it shrinks to its size again but
// keeps the durable tail's own chunk, where a reader at that tail anchors.
func TestLiveHubKeepsUnflushed(t *testing.T) {
	t.Parallel()
	hub := NewLiveHub(4)
	hub.Publish("x", liveChunks(1, 1, 1))
	hub.Durable("x", 1)
	hub.Publish("x", liveChunks(1, 2, 10))
	if cs := hub.After("x", kernel.Cursor{Gen: 1, Offset: 1}); len(cs) != 9 || cs[0].Seq != 2 {
		t.Fatalf("after the durable tail = %v, want seqs 2..10", cs)
	}
	if cs := hub.After("x", kernel.Cursor{Gen: 1, Offset: 5}); len(cs) != 5 {
		t.Fatalf("after 5 = %v, want seqs 6..10", cs)
	}
	hub.Durable("x", 3)
	if cs := hub.After("x", kernel.Cursor{Gen: 1, Offset: 3}); len(cs) != 7 {
		t.Fatalf("after the new durable tail 3 = %v, want seqs 4..10", cs)
	}
	if cs := hub.After("x", kernel.Cursor{Gen: 1, Offset: 2}); cs != nil {
		t.Fatalf("seq 2 is durable and past the window size: %v", cs)
	}
	hub.Durable("x", 10)
	if cs := hub.After("x", kernel.Cursor{Gen: 1, Offset: 7}); len(cs) != 3 {
		t.Fatalf("after 7 = %v, want the last window of 4 to hold 7..10", cs)
	}
	if cs := hub.After("x", kernel.Cursor{Gen: 1, Offset: 6}); cs != nil {
		t.Fatalf("the window is back to 4 chunks: %v", cs)
	}
	hub.Durable("x", 2) // an older mark arriving late changes nothing
	if cs := hub.After("x", kernel.Cursor{Gen: 1, Offset: 7}); len(cs) != 3 {
		t.Fatalf("a late lower mark moved the window: %v", cs)
	}
	hub.Durable("gone", 5) // a stream not held here stays absent
	if cs, held := hub.Within("gone", kernel.Cursor{}); cs != nil || held {
		t.Fatal("Durable created a stream")
	}
}

// TestEmitWatchersBounded: chunks the batcher has not written yet (a run
// stream waits for its cut) do not each hold a goroutine; the attempt
// still learns they are durable once they are.
func TestEmitWatchersBounded(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.hub = NewLiveHub(4)
	a := h.startRoot(t, "root")
	h.batch.flush()
	before := runtime.NumGoroutine()
	const n = 300
	for range n {
		if err := h.Emit(a, 1, payloads("x")); err != nil {
			t.Fatal(err)
		}
	}
	if grew := runtime.NumGoroutine() - before; grew > 10 {
		t.Fatalf("%d goroutines for %d pending writes", grew, n)
	}
	h.batch.flush()
	waitFor(t, "the window trimmed to its size", func() bool {
		// seqs 2..n+1 follow the GenStart; the window keeps the last 4
		cs := h.hub.After("root", kernel.Cursor{Gen: a.Lease().Gen, Offset: n - 2})
		old := h.hub.After("root", kernel.Cursor{Gen: a.Lease().Gen, Offset: 2})
		return len(cs) == 3 && old == nil
	})
}

// TestLiveHubWatchBeforeHeld: a watch on a stream not held yet wakes on
// its first Publish and on its Drop; once stopped it leaves nothing
// behind and later Publishes do not reach it.
func TestLiveHubWatchBeforeHeld(t *testing.T) {
	t.Parallel()
	hub := NewLiveHub(4)
	wake, unwatch := hub.Watch("x")
	select {
	case <-wake:
		t.Fatal("woken before any Publish")
	default:
	}
	hub.Publish("x", liveChunks(1, 1, 1))
	select {
	case <-wake:
	default:
		t.Fatal("first Publish of a stream not held at Watch did not wake")
	}
	hub.Drop("x")
	select {
	case <-wake:
	default:
		t.Fatal("Drop did not wake")
	}
	unwatch()
	hub.Publish("x", liveChunks(1, 2, 2))
	select {
	case <-wake:
		t.Fatal("a stopped watch was woken")
	default:
	}
	if len(hub.readers) != 0 {
		t.Fatalf("readers left after unwatch: %v", hub.readers)
	}
}
