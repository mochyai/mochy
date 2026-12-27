package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// dataOf is the payloads of cs's Data chunks, in order.
func dataOf(cs []domain.Chunk) []string {
	var out []string
	for _, c := range cs {
		if c.Kind == domain.ChunkData {
			out = append(out, string(c.Payload))
		}
	}
	return out
}

func (h *harness) live(id kernel.ExecID) []string {
	cs := h.Hub().After(id, kernel.Cursor{})
	return dataOf(cs)
}

func (h *harness) cut(a *Attempt) error {
	return h.in(func(u Unit) error { return h.CutRoundIn(ctx, u, a) })
}

// A held frame, and a plain chunk numbered after it, are neither flushed
// nor live until the cut that writes them commits; a rolled-back cut keeps
// them for the next one, which writes them once.
func TestEmitHeldShowsOnCommit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		rollbacks int
	}{
		{"committed cut", 0},
		{"rolled-back cut, then committed", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			a := h.startRoot(t, "root")
			h.Emit(a, 1, payloads("text"))
			if _, err := h.EmitHeld(a.Lease(), []byte("ask")); err != nil {
				t.Fatal(err)
			}
			cur, err := h.EmitEvent(a.Lease(), []byte("after"))
			if err != nil || cur.Offset != 4 {
				t.Fatalf("EmitEvent after a held chunk = %+v, %v; want offset 4", cur, err)
			}
			h.batch.flush()
			if got := dataOf(h.chunks("root")); !slices.Equal(got, []string{"text"}) {
				t.Fatalf("durable before the cut %v, want only text", got)
			}
			if got := h.live("root"); !slices.Equal(got, []string{"text"}) {
				t.Fatalf("live before the cut %v, want only text", got)
			}
			for range c.rollbacks {
				h.db.fails = 1
				if err := h.cut(a); err == nil {
					t.Fatal("cut committed, want the injected failure")
				}
				if got := h.live("root"); !slices.Equal(got, []string{"text"}) {
					t.Fatalf("live after a rollback %v, want only text", got)
				}
			}
			if err := h.cut(a); err != nil {
				t.Fatal(err)
			}
			want := []string{"text", "ask", "after"}
			if got := dataOf(h.chunks("root")); !slices.Equal(got, want) {
				t.Fatalf("durable %v, want %v", got, want)
			}
			if got := h.live("root"); !slices.Equal(got, want) {
				t.Fatalf("live %v, want %v", got, want)
			}
			if _, err := h.EmitEvent(a.Lease(), []byte("next")); err != nil {
				t.Fatal(err)
			}
			if got := h.live("root"); !slices.Equal(got, append(want, "next")) {
				t.Fatalf("live after release %v, want next shown at once", got)
			}
		})
	}
}

// EndIn writes held chunks before the Seal in the ending Tx.
func TestEndInWritesHeld(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	if _, err := h.EmitHeld(a.Lease(), []byte("ask")); err != nil {
		t.Fatal(err)
	}
	err := h.in(func(u Unit) error {
		return h.EndIn(ctx, u, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}, []byte("withdrawn"))
	})
	if err != nil {
		t.Fatal(err)
	}
	cs := h.chunks("root")
	if got := dataOf(cs); !slices.Equal(got, []string{"ask", "withdrawn"}) {
		t.Fatalf("durable %v", got)
	}
	if cs[len(cs)-1].Kind != domain.ChunkSeal {
		t.Fatalf("last chunk %s, want the seal", cs[len(cs)-1].Kind)
	}
}

// Two cuts in one Tx write the held chunks once.
func TestHeldWrittenOncePerTx(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	if _, err := h.EmitHeld(a.Lease(), []byte("ask")); err != nil {
		t.Fatal(err)
	}
	err := h.in(func(u Unit) error {
		if err := h.CutRoundIn(ctx, u, a); err != nil {
			return err
		}
		return h.CutRoundIn(ctx, u, a)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := dataOf(h.chunks("root")); !slices.Equal(got, []string{"ask"}) {
		t.Fatalf("durable %v", got)
	}
	if got := h.live("root"); !slices.Equal(got, []string{"ask"}) {
		t.Fatalf("live %v", got)
	}
}

// Unhold after a commit that failed for good: a rollback drops the held
// frame and renumbers the chunk after it, which then flushes and shows at
// once; a commit whose ack was lost shows what it wrote. Either way the
// next cut writes nothing twice.
func TestUnholdSettlesFailedCommit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		lost bool
		want []string
	}{
		{"rolled back", false, []string{"text", "after", "next"}},
		{"ack lost", true, []string{"text", "ask", "after", "next"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			a := h.startRoot(t, "root")
			h.Emit(a, 1, payloads("text"))
			if _, err := h.EmitHeld(a.Lease(), []byte("ask")); err != nil {
				t.Fatal(err)
			}
			if _, err := h.EmitEvent(a.Lease(), []byte("after")); err != nil {
				t.Fatal(err)
			}
			h.batch.flush()
			if c.lost {
				h.db.lost = 1
			} else {
				h.db.fails = 1
			}
			if err := h.cut(a); err == nil {
				t.Fatal("cut reported a commit, want the injected failure")
			}
			h.Unhold(ctx, a.Lease())
			if _, err := h.EmitEvent(a.Lease(), []byte("next")); err != nil {
				t.Fatal(err)
			}
			if got := h.live("root"); !slices.Equal(got, c.want) {
				t.Fatalf("live %v, want %v", got, c.want)
			}
			h.batch.flush()
			if err := h.cut(a); err != nil {
				t.Fatal(err)
			}
			cs := h.chunks("root")
			if got := dataOf(cs); !slices.Equal(got, c.want) {
				t.Fatalf("durable %v, want %v", got, c.want)
			}
			for i, ch := range cs {
				if ch.Seq != int64(i+1) {
					t.Fatalf("chunk %d has seq %d: the stream has a gap", i, ch.Seq)
				}
			}
			if a.Head().Tail != cs[len(cs)-1].Seq {
				t.Fatalf("head at %d, durable tail %d", a.Head().Tail, cs[len(cs)-1].Seq)
			}
		})
	}
}

// EndIn after a rolled-back commit and Unhold seals without the frame.
func TestEndInAfterUnholdOmitsFrame(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	if _, err := h.EmitHeld(a.Lease(), []byte("ask")); err != nil {
		t.Fatal(err)
	}
	h.db.fails = 1
	if err := h.cut(a); err == nil {
		t.Fatal("cut committed, want the injected failure")
	}
	h.Unhold(ctx, a.Lease())
	err := h.in(func(u Unit) error {
		return h.EndIn(ctx, u, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{})
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := dataOf(h.chunks("root")); len(got) != 0 {
		t.Fatalf("durable %v, want no data", got)
	}
	if got := h.live("root"); len(got) != 0 {
		t.Fatalf("live %v, want no data", got)
	}
}

// EmitHeldIn scopes held frames to the Tx that staged them: a rolled-back
// try's frames are dropped before the next try numbers its own (or before a
// fresh Tx cuts without staging any), while plain events queued meanwhile
// keep their order without gaps.
func TestEmitHeldInReplacesRolledBackTx(t *testing.T) {
	t.Parallel()
	t.Run("rerun stages fresh holds", func(t *testing.T) {
		for _, cutFirst := range []bool{false, true} {
			h := newHarness(t)
			a := h.startRoot(t, "root")
			h.Emit(a, 1, payloads("text"))
			err := h.in(func(u Unit) error {
				if _, err := h.EmitHeldIn(u, a.Lease(), []byte("stale-1")); err != nil {
					return err
				}
				if _, err := h.EmitHeldIn(u, a.Lease(), []byte("stale-2")); err != nil {
					return err
				}
				if _, err := h.EmitEvent(a.Lease(), []byte("between")); err != nil {
					return err
				}
				if cutFirst {
					if err := h.CutRoundIn(ctx, u, a); err != nil {
						return err
					}
				}
				return errInjected
			})
			if err == nil {
				t.Fatal("first try committed, want rollback")
			}
			err = h.in(func(u Unit) error {
				if _, err := h.EmitHeldIn(u, a.Lease(), []byte("fresh")); err != nil {
					return err
				}
				return h.CutRoundIn(ctx, u, a)
			})
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"text", "between", "fresh"}
			cs := h.chunks("root")
			if got := dataOf(cs); !slices.Equal(got, want) {
				t.Fatalf("cutFirst=%v: durable %v, want %v", cutFirst, got, want)
			}
			if got := h.live("root"); !slices.Equal(got, want) {
				t.Fatalf("cutFirst=%v: live %v, want %v", cutFirst, got, want)
			}
			for i, ch := range cs {
				if ch.Seq != int64(i+1) {
					t.Fatalf("chunk %d seq = %d, want %d", i, ch.Seq, i+1)
				}
			}
		}
	})
	t.Run("fresh cut drops holds a rolled-back Tx had cut", func(t *testing.T) {
		h := newHarness(t)
		a := h.startRoot(t, "root")
		h.Emit(a, 1, payloads("text"))
		_ = h.in(func(u Unit) error {
			if _, err := h.EmitHeldIn(u, a.Lease(), []byte("stale")); err != nil {
				return err
			}
			if err := h.CutRoundIn(ctx, u, a); err != nil {
				return err
			}
			return errInjected
		})
		if err := h.cut(a); err != nil {
			t.Fatal(err)
		}
		if got := dataOf(h.chunks("root")); !slices.Equal(got, []string{"text"}) {
			t.Fatalf("durable %v, want the rolled-back Tx's held frame gone", got)
		}
	})
	t.Run("fresh cut drops uncut holds of rolled-back Tx", func(t *testing.T) {
		h := newHarness(t)
		a := h.startRoot(t, "root")
		h.Emit(a, 1, payloads("text"))
		_ = h.in(func(u Unit) error {
			if _, err := h.EmitHeldIn(u, a.Lease(), []byte("stale")); err != nil {
				return err
			}
			if _, err := h.EmitEvent(a.Lease(), []byte("after")); err != nil {
				return err
			}
			return errInjected
		})
		if err := h.cut(a); err != nil {
			t.Fatal(err)
		}
		want := []string{"text", "after"}
		if got := dataOf(h.chunks("root")); !slices.Equal(got, want) {
			t.Fatalf("durable %v, want %v", got, want)
		}
	})
}

// Unhold stops gen 1 with ErrLeaseLost when another generation has taken over
// the stream, without publishing gen 1's held chunks as durable or re-enqueuing
// them to the batcher.
func TestUnholdStopsAttemptWhenGenerationAdvanced(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a1 := h.startRoot(t, "root")
	h.Emit(a1, 1, payloads("text"))
	if _, err := h.EmitHeld(a1.Lease(), []byte("gen1-ask")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.EmitEvent(a1.Lease(), []byte("gen1-after")); err != nil {
		t.Fatal(err)
	}
	h.batch.flush()
	h.db.fails = 1
	if err := h.cut(a1); err == nil {
		t.Fatal("cut committed, want injected failure")
	}

	// Gen 2 takes over the writer lease and opens its attempt, advancing stream
	// Gen beyond a1.lease.Gen and Tail past a1.held[0].Seq.
	h.db.expire(kernel.WriterKey("b1"))
	l2 := h.claim(t, kernel.WriterKey("b1"))
	a2, err := h.OpenAttempt(ctx, "root", l2, 2, false, nil)
	if err != nil {
		t.Fatalf("OpenAttempt gen 2: %v", err)
	}
	h.Emit(a2, 2, payloads("gen2-a", "gen2-b"))
	h.batch.flush()

	h.Unhold(ctx, a1.Lease())

	if !errors.Is(a1.Err(), ErrLeaseLost) {
		t.Fatalf("gen 1 attempt err = %v, want ErrLeaseLost", a1.Err())
	}
	if a1.holding() {
		t.Fatal("gen 1 attempt still holding chunks after generation mismatch")
	}
	for _, got := range h.live("root") {
		if got == "gen1-ask" || got == "gen1-after" {
			t.Fatalf("gen 1 held chunk %q leaked to live hub after gen 2 takeover", got)
		}
	}
	for _, got := range dataOf(h.chunks("root")) {
		if got == "gen1-ask" || got == "gen1-after" {
			t.Fatalf("gen 1 held chunk %q leaked to durable stream after gen 2 takeover", got)
		}
	}
}

// Neither CutRoundIn nor EndIn may hold Attempt.mu across Stream.Append DB I/O.
func TestCutAndEndDoNotHoldAttemptMutexAcrossDB(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.startRoot(t, "root")
	h.Emit(a, 1, payloads("c1"))
	if _, err := h.EmitHeld(a.Lease(), []byte("held-1")); err != nil {
		t.Fatal(err)
	}
	appendCalls := 0
	h.db.onAppend = func(id kernel.ExecID) {
		if id != "root" {
			return
		}
		appendCalls++
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = a.Head()
			_ = a.holding()
		}()
		<-done
	}
	if err := h.cut(a); err != nil {
		t.Fatalf("CutRoundIn: %v", err)
	}
	if _, err := h.EmitHeld(a.Lease(), []byte("held-2")); err != nil {
		t.Fatal(err)
	}
	err := h.in(func(u Unit) error {
		return h.EndIn(ctx, u, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}, []byte("pre-seal"))
	})
	if err != nil {
		t.Fatalf("EndIn: %v", err)
	}
	if appendCalls < 2 {
		t.Fatalf("expected Stream.Append hook to fire for both cut and end, got %d", appendCalls)
	}
}
