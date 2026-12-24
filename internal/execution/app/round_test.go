package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func TestOpenRoundNumbersEmitEvent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	if _, err := h.EmitEvent(a.Lease(), []byte("r1")); err != nil {
		t.Fatal(err)
	}
	cur, err := h.OpenRound(a.Lease(), 2, "n1")
	if err != nil {
		t.Fatal(err)
	}
	if cur != (kernel.Cursor{Gen: a.Lease().Gen, Offset: 3}) {
		t.Fatalf("OpenRound cursor = %+v", cur)
	}
	if _, err := h.EmitEvent(a.Lease(), []byte("r2")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.OpenRound(a.Lease(), 1, "n0"); !errors.Is(err, domain.ErrRoundRegress) {
		t.Fatalf("OpenRound(1) = %v, want ErrRoundRegress", err)
	}
	if _, err := h.OpenRound(kernel.LeaseRef{Key: "nope", Gen: 1}, 3, "n2"); !errors.Is(err, domain.ErrNoGenStart) {
		t.Fatalf("OpenRound(unknown lease) = %v, want ErrNoGenStart", err)
	}
	h.batch.flush()
	cs := h.chunks("root")
	got := make([]string, len(cs))
	for i, c := range cs {
		got[i] = string(c.Kind) + ":" + string(rune('0'+c.Round)) + ":" + string(c.After)
	}
	want := []string{"gen_start:1:", "data:1:", "round:2:n1", "data:2:"}
	if !slices.Equal(got, want) {
		t.Fatalf("chunks = %v, want %v", got, want)
	}
}

// Data passed to CloseIn or EndIn commits right before the Seal, in the
// ending Tx, on both the live-attempt and the sealUnder path.
func TestCloseInWritesDataBeforeSeal(t *testing.T) {
	t.Parallel()
	t.Run("live attempt", func(t *testing.T) {
		h := newHarness(t)
		a := h.startRoot(t, "root")
		h.Emit(a, 1, payloads("x"))
		err := h.in(func(u Unit) error {
			return h.EndTree(ctx, u, "root", a.Lease(), domain.Outcome{Status: domain.Completed}, domain.ResultRef{},
				[]byte("withdrawn"))
		})
		if err != nil {
			t.Fatal(err)
		}
		wantTail(t, h, "x", "withdrawn")
	})
	t.Run("seal under lease", func(t *testing.T) {
		h := newHarness(t)
		a := h.startRoot(t, "root")
		h.Emit(a, 1, payloads("x"))
		h.batch.flush()
		a.stop(ErrAttemptClosed)
		err := h.in(func(u Unit) error {
			return h.EndTree(ctx, u, "root", a.Lease(), domain.Outcome{Status: domain.Completed}, domain.ResultRef{},
				[]byte("q1"), []byte("q2"))
		})
		if err != nil {
			t.Fatal(err)
		}
		wantTail(t, h, "x", "q1", "q2")
	})
}

// wantTail checks the data payloads of id's stream and that it ends sealed.
func wantTail(t *testing.T, h *harness, want ...string) {
	t.Helper()
	cs := h.chunks("root")
	var got []string
	for _, c := range cs {
		if c.Kind == domain.ChunkData {
			got = append(got, string(c.Payload))
		}
	}
	if !slices.Equal(got, want) || cs[len(cs)-1].Kind != domain.ChunkSeal {
		t.Fatalf("chunks = %v data %v, want data %v then a seal", kinds(cs), got, want)
	}
}

func TestFollowMarksLiveChunks(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.batch.flush()
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var live []bool
	for it, err := range h.Follow(c, owner, "root", kernel.Cursor{}) {
		if err != nil {
			t.Fatal(err)
		}
		live = append(live, it.Live)
		if it.Chunk.Kind == domain.ChunkGenStart {
			h.Emit(a, 1, payloads("unflushed"))
		}
		if len(live) == 2 {
			break
		}
	}
	if !slices.Equal(live, []bool{false, true}) {
		t.Fatalf("Live = %v, want durable GenStart then a live chunk", live)
	}
}
