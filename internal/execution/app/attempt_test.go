package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func TestEmitWithoutCommittedGenStart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, _, err := h.Start(ctx, rootCmd("root")); err != nil {
		t.Fatal(err)
	}
	lease := h.claim(t, kernel.WriterKey("b1"))
	// The GenStart is written but its Tx rolls back, so the gen is never
	// registered with the batcher.
	var a *Attempt
	errBoom := errors.New("round tx failed")
	err := h.db.Do(ctx, func(u Unit) error {
		var err error
		if a, err = h.OpenAttemptIn(ctx, u, "root", lease, 1, false, nil, ""); err != nil {
			return err
		}
		return errBoom
	})
	wantErr(t, err, errBoom)
	wantErr(t, h.Emit(a, 1, payloads("x")), domain.ErrNoGenStart)
	if len(h.chunks("root")) != 0 {
		t.Fatalf("chunks = %v, want none", kinds(h.chunks("root")))
	}
	if a.Err() != nil || a.Head().Next != 2 {
		t.Fatalf("a refused write must not stop the attempt or move its head: %v %+v", a.Err(), a.Head())
	}
}

func TestEmitFlushesInOrder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	if err := h.Emit(a, 1, payloads("a", "b")); err != nil {
		t.Fatal(err)
	}
	if err := h.Emit(a, 2, payloads("c")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, h.Emit(a, 1, payloads("late")), domain.ErrRoundRegress)
	h.batch.flush()
	cs := h.chunks("root")
	want := []domain.ChunkKind{domain.ChunkGenStart, domain.ChunkData, domain.ChunkData, domain.ChunkData}
	if !slices.Equal(kinds(cs), want) || cs[3].Round != 2 || string(cs[3].Payload) != "c" {
		t.Fatalf("chunks = %+v", cs)
	}
}

func TestLeaseLossStopsAttemptAndChildren(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	tool := h.startTool(t, "t1", root)
	if err := h.Emit(root, 1, payloads("a")); err != nil {
		t.Fatal(err)
	}
	// Another process takes the branch over.
	h.db.expire(kernel.WriterKey("b1"))
	h.claim(t, kernel.WriterKey("b1"))
	h.batch.flush()
	select {
	case <-root.Done():
	case <-time.After(time.Second):
		t.Fatal("attempt not stopped after a lost flush")
	}
	<-tool.Done()
	wantErr(t, root.Err(), ErrLeaseLost)
	wantErr(t, tool.Err(), ErrLeaseLost)
	wantErr(t, h.Emit(tool, 1, payloads("x")), ErrLeaseLost)
}

func TestTakeoverVoidsUncommittedRound(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.Emit(a, 1, payloads("r1"))
	h.Emit(a, 2, payloads("r2"))
	h.batch.flush()
	h.db.expire(kernel.WriterKey("b1"))
	// The new attempt only proved round 1 committed.
	b, err := h.OpenAttempt(ctx, "root", h.claim(t, kernel.WriterKey("b1")), 2, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	head := b.Head()
	cs := h.chunks("root")
	if !domain.Voided(cs[2], head) || domain.Voided(cs[1], head) {
		t.Fatal("round 2 of the old gen must be void, round 1 kept")
	}
	_, err = h.OpenAttempt(ctx, "root", b.Lease(), 0, false, nil)
	wantErr(t, err, domain.ErrStaleGen)
}
