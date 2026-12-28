package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit"
)

// takenOver builds: gen 1 GenStart(r1) a(r1) b(r2) | gen 2 GenStart(r2) c Seal.
func takenOver(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.Emit(a, 1, payloads("a"))
	h.Emit(a, 2, payloads("b"))
	h.batch.flush()
	h.db.expire(kernel.WriterKey("b1"))
	b, err := h.OpenAttempt(ctx, "root", h.claim(t, kernel.WriterKey("b1")), 2, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Emit(b, 2, payloads("c"))
	if err := h.End(ctx, b, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	return h
}

type step struct {
	reset bool
	seq   int64 // 0 for a reset without a chunk
}

func follow(t *testing.T, h *harness, p kernel.Principal, cur kernel.Cursor) ([]step, error) {
	t.Helper()
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var out []step
	for it, err := range h.Follow(c, p, "root", cur) {
		if err != nil {
			return out, err
		}
		st := step{reset: it.Reset}
		if it.Chunk != nil {
			st.seq = it.Chunk.Seq
		}
		out = append(out, st)
	}
	return out, nil
}

func TestFollowReplays(t *testing.T) {
	t.Parallel()
	h := takenOver(t)
	tests := []struct {
		name string
		cur  kernel.Cursor
		want []step
	}{
		{"from zero", kernel.Cursor{}, []step{{true, 1}, {false, 2}, {false, 3}, {true, 4}, {false, 5}, {false, 6}}},
		// The reader saw seqs 4 and 5 of gen 1 live before it died; the
		// durable seq 4 is gen 2's GenStart, so it resets, then replays.
		{"zombie gen past the takeover", kernel.Cursor{Gen: 1, Offset: 5}, []step{{true, 4}, {false, 5}, {false, 6}}},
		{"same gen resumes", kernel.Cursor{Gen: 2, Offset: 4}, []step{{false, 5}, {false, 6}}},
		{"invalid cursor restarts from zero", kernel.Cursor{Gen: 2, Offset: 2},
			[]step{{true, 0}, {true, 1}, {false, 2}, {false, 3}, {true, 4}, {false, 5}, {false, 6}}},
		{"after the seal", kernel.Cursor{Gen: 2, Offset: 6}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := follow(t, h, owner, tc.cur)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("steps = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("steps = %v, want %v", got, tc.want)
				}
			}
		})
	}
	_, err := follow(t, h, kernel.Principal{Owner: "o2"}, kernel.Cursor{})
	wantErr(t, err, ErrNotFound)
}

func TestFollowReadsLiveChunksBeforeFlush(t *testing.T) {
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
	if s := <-got; s != (step{true, 1}) {
		t.Fatalf("first = %v", s)
	}
	h.Emit(a, 1, payloads("live"))
	select {
	case s := <-got:
		if s.seq != 2 || len(h.chunks("root")) != 1 {
			t.Fatalf("live step %v, durable %d", s, len(h.chunks("root")))
		}
	case <-time.After(time.Second):
		t.Fatal("live chunk not delivered before flush")
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	var last step
	for s := range got {
		last = s
	}
	if last.seq != 3 {
		t.Fatalf("follow ended at %v, want the seal at 3", last)
	}
}

// Head names the chunks a follow reaches now: an unflushed Round mark and
// data count, so a reader's plan does not depend on the batch period; a
// stranger sees nothing.
func TestHeadIncludesUnflushedChunks(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.batch.flush()
	if _, err := h.OpenRound(a.Lease(), 2, "n1"); err != nil {
		t.Fatal(err)
	}
	if err := h.Emit(a, 2, payloads("x", "y")); err != nil {
		t.Fatal(err)
	}
	head, err := h.Head(ctx, owner, "root")
	if err != nil {
		t.Fatal(err)
	}
	if head.Tail != 4 || head.LastRound.Seq != 2 || head.LastRound.After != "n1" || len(h.chunks("root")) != 1 {
		t.Fatalf("head %+v with %d durable chunks, want tail 4 and the round at 2", head, len(h.chunks("root")))
	}
	h.batch.flush()
	if again, err := h.Head(ctx, owner, "root"); err != nil || again.Tail != 4 || again.LastRound != head.LastRound {
		t.Fatalf("flushed head %+v, %v, want the same", again, err)
	}
	_, err = h.Head(ctx, kernel.Principal{Owner: "o2"}, "root")
	wantErr(t, err, ErrNotFound)
}

// moreSteps follows root from zero and sends each item; next waits for
// one, at most testkit.Patience, with nothing written meanwhile by the
// caller.
func moreSteps(t *testing.T, h *harness) func() FollowItem {
	t.Helper()
	got := make(chan FollowItem, 16)
	go func() {
		defer close(got)
		for it, err := range h.Follow(ctx, owner, "root", kernel.Cursor{}) {
			if err != nil {
				return
			}
			got <- it
		}
	}()
	return func() FollowItem {
		t.Helper()
		select {
		case it := <-got:
			return it
		case <-time.After(testkit.Patience):
			t.Fatal("no item")
			return FollowItem{}
		}
	}
}

// Chunks written together reach a live reader in one LiveHub batch: each
// but the last says More, and the next one comes without another write.
func TestFollowMoreWithinALiveBatch(t *testing.T) {
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.batch.flush()
	base := parkedFollowers()
	next := moreSteps(t, h)
	if it := next(); it.Chunk.Seq != 1 || it.More {
		t.Fatalf("first = seq %d more %v, want the GenStart alone", it.Chunk.Seq, it.More)
	}
	waitFor(t, "the reader to wait for a write", func() bool { return parkedFollowers() > base })
	if err := h.Emit(a, 1, payloads("x", "y", "z")); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, true, false} {
		it := next()
		if it.Chunk.Seq != int64(i+2) || !it.Live || it.More != want || it.MoreInBatch != want {
			t.Fatalf("live item %d = seq %d live %v more %v inBatch %v, want %v", i, it.Chunk.Seq, it.Live, it.More, it.MoreInBatch, want)
		}
	}
	if err := h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	if it := next(); it.Chunk.Kind != domain.ChunkSeal {
		t.Fatalf("after the batch: %+v, want the seal", it.Chunk)
	}
}

// A durable read says More up to the tail it read, across its read
// batches: five durable chunks read two at a time say More on the first
// four, and finding that out costs no read: one head and one range per
// batch, as before.
func TestFollowMoreAcrossDurableBatches(t *testing.T) {
	t.Parallel()
	h := newHarnessReading(t, 2)
	a := h.startRoot(t, "root")
	if err := h.Emit(a, 1, payloads("a", "b", "c", "d")); err != nil {
		t.Fatal(err)
	}
	h.batch.flush()
	heads, ranges := h.db.heads.Load(), h.db.ranges.Load()
	var more, inBatch []bool
	for it, err := range h.Follow(ctx, owner, "root", kernel.Cursor{}) {
		if err != nil {
			t.Fatal(err)
		}
		if it.Live || it.Chunk.Seq != int64(len(more)+1) {
			t.Fatalf("item %d = %+v live %v, want durable seq %d", len(more), it.Chunk, it.Live, len(more)+1)
		}
		more = append(more, it.More)
		inBatch = append(inBatch, it.MoreInBatch)
		if len(more) == 5 {
			break
		}
	}
	if want := []bool{true, true, true, true, false}; !slices.Equal(more, want) {
		t.Fatalf("more = %v, want %v", more, want)
	}
	// ReadBatch=2 yields [1,2], [3,4], [5]: MoreInBatch is false at every batch end.
	if wantInBatch := []bool{true, false, true, false, false}; !slices.Equal(inBatch, wantInBatch) {
		t.Fatalf("moreInBatch = %v, want %v", inBatch, wantInBatch)
	}
	if hs, rs := h.db.heads.Load()-heads, h.db.ranges.Load()-ranges; hs != 3 || rs != 3 {
		t.Fatalf("%d head and %d range reads for 3 batches, want 3 and 3", hs, rs)
	}
}
