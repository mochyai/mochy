package app

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit"
)

func TestEmitEventFollowsTheCommit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, _, err := h.Start(ctx, rootCmd("root")); err != nil {
		t.Fatal(err)
	}
	lease := h.claim(t, kernel.WriterKey("b1"))
	errBoom := errors.New("round tx failed")
	err := h.db.Do(ctx, func(u Unit) error {
		if _, err := h.OpenAttemptIn(ctx, u, "root", lease, 1, false, nil, ""); err != nil {
			return err
		}
		if _, err := h.EmitEvent(lease, []byte("early")); !errors.Is(err, domain.ErrNoGenStart) {
			t.Errorf("EmitEvent before commit = %v, want ErrNoGenStart", err)
		}
		return errBoom
	})
	wantErr(t, err, errBoom)
	if _, ok := h.Live(lease); ok {
		t.Fatal("a rolled-back open must not be live")
	}

	a, err := h.OpenAttempt(ctx, "root", lease, 1, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := h.Live(lease); !ok || got != a {
		t.Fatalf("Live = %v, %v; want the opened attempt", got, ok)
	}
	var last kernel.Cursor
	for i, p := range []string{"a", "b", "c"} {
		c, err := h.EmitEvent(lease, []byte(p))
		if err != nil {
			t.Fatalf("EmitEvent %d: %v", i, err)
		}
		if c.Gen != lease.Gen || c.Compare(last) <= 0 || c.Offset != a.Head().Next-1 {
			t.Fatalf("cursor %d = %+v after %+v, head %+v", i, c, last, a.Head())
		}
		last = c
	}
	h.batch.flush()
	cs := h.chunks("root")
	if got := cs[len(cs)-1]; got.Seq != last.Offset || got.Round != 1 || string(got.Payload) != "c" {
		t.Fatalf("last chunk = %+v, cursor %+v", got, last)
	}

	if err := h.End(ctx, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.Live(lease); ok {
		t.Fatal("an ended attempt must not be live")
	}
	if _, err := h.EmitEvent(lease, []byte("late")); !errors.Is(err, domain.ErrNoGenStart) {
		t.Fatalf("EmitEvent after End = %v", err)
	}
}

// TestExecKeyHeldWhileItsAttemptRuns: the exec key a Start takes in the Tx
// that opens its stream stays Held while that stream runs, so the store's
// reconciliation keeps it; once the stream stops the Hold ends, and a key
// left unreleased is let go at the next renewal (D-r2-1). A Start no
// attempt keeps ends its Hold at commit.
func TestExecKeyHeldWhileItsAttemptRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.startRoot(t, "root")
	var tool *Attempt
	err := h.db.Do(ctx, func(u Unit) error {
		_, l, err := h.StartIn(ctx, u, toolCmd("t1", "root"))
		if err != nil {
			return err
		}
		tool, err = h.OpenAttemptIn(ctx, u, "t1", *l, 0, false, nil, "")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	key := kernel.ExecFenceKey("t1")
	if n := h.holds.count(key); n != 1 {
		t.Fatalf("%d Holds while the stream runs, want 1", n)
	}
	if err := h.End(ctx, tool, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
	if n := h.holds.count(key); n != 0 {
		t.Fatalf("%d Holds after the stream ended, want 0", n)
	}
	if _, _, err := h.Start(ctx, toolCmd("t2", "root")); err != nil {
		t.Fatal(err)
	}
	if n := h.holds.count(kernel.ExecFenceKey("t2")); n != 0 {
		t.Fatalf("%d Holds after a Start no attempt keeps, want 0", n)
	}
}

// TestExecKeyHoldEndsWithTheIdentity: a self-stop ends the exec key's Hold
// even though its attempt is still open, so the store can register a new
// identity once the stopped one's attempts and tools are gone.
func TestExecKeyHoldEndsWithTheIdentity(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.startRoot(t, "root")
	err := h.db.Do(ctx, func(u Unit) error {
		_, l, err := h.StartIn(ctx, u, toolCmd("t1", "root"))
		if err != nil {
			return err
		}
		_, err = h.OpenAttemptIn(ctx, u, "t1", *l, 0, false, nil, "")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	key := kernel.ExecFenceKey("t1")
	if n := h.holds.count(key); n != 1 {
		t.Fatalf("%d Holds while the stream runs, want 1", n)
	}
	h.holds.stop()
	testkit.Eventually(t, "the identity's Holds to be released", testkit.Patience, func() bool { return h.holds.count(key) == 0 })
}

func TestLiveDropsStoppedAttempts(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	root := h.startRoot(t, "root")
	_, l, err := h.Start(ctx, toolCmd("t1", "root"))
	if err != nil || l == nil {
		t.Fatalf("Start tool: %v %v", err, l)
	}
	tool, err := h.OpenToolStream(ctx, "t1", *l)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := h.Live(*l); !ok || got != tool {
		t.Fatalf("OpenToolStream: live %v", ok)
	}
	// A lease lost at flush stops the root and deregisters it.
	h.Emit(root, 1, payloads("a"))
	h.db.expire(kernel.WriterKey("b1"))
	h.claim(t, kernel.WriterKey("b1"))
	h.batch.flush()
	<-root.Done()
	if _, ok := h.Live(root.Lease()); ok {
		t.Fatal("a stopped attempt must not be live")
	}
	if _, ok := h.Live(*l); !ok {
		t.Fatal("an unadopted tool stream does not stop with the root")
	}
}

// TestExecKeyHoldEndsWithoutCommit: the Hold an Acquire took ends when its
// Tx does not commit: rolled back, outcome unknown (the key then falls to
// the store's reconciliation), or the Acquire itself refused.
func TestExecKeyHoldEndsWithoutCommit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		fault func(h *harness)
	}{
		{"rolled back", func(h *harness) { h.db.fails = 1 }},
		{"commit unknown", func(h *harness) { h.db.lost = 1 }},
		{"lease held", func(h *harness) {
			h.db.view(func(st *fakeState) { st.leases[kernel.ExecFenceKey("t1")] = leaseRow{gen: 1, held: true} })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.startRoot(t, "root")
			tc.fault(h)
			if _, _, err := h.Start(ctx, toolCmd("t1", "root")); err == nil {
				t.Fatal("Start committed despite the fault")
			}
			key := kernel.ExecFenceKey("t1")
			testkit.Eventually(t, "the Holds of a Tx that did not commit to be released", testkit.Patience,
				func() bool { return h.holds.count(key) == 0 })
		})
	}
}
