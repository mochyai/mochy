package data_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// deliveryRaces is how many four-way races TestSetDeliveryRacesCancelAndEnds
// runs; each is a fresh tree.
const deliveryRaces = 200

// raceOutcomes are the ways a race over one foreground tool may end.
const (
	handedOver = "handed over" // background, its continuation bound
	toolEnded  = "ended"       // the tool's own end or its parent's
	stopped    = "stopped"     // stopping, not handed over
)

// TestSetDeliveryRacesCancelAndEnds: a foreground tool's
// SetDelivery to background races a Cancel from another process, the
// tool's own End and its parent run's End, on one PG. Whatever order they
// commit in, the tool ends in one state only: handed over, with the
// continuation bound and voided by the stop that followed; or ended, with
// no continuation bound; or stopping with none bound. The continuation is
// never bound to a tool that did not hand over, the old gen cannot write
// once the key is released or the tool ended, and the stream is one
// unbroken sequence with at most one Seal. Each operation is one Tx that
// locks the tree's root first, as the run layer's writes do. Two DB handles are two
// processes with their own liveness rows; this needs PG's row locks and
// CAS, so it has no SQLite leg.
func TestSetDeliveryRacesCancelAndEnds(t *testing.T) {
	t.Parallel()
	t.Run("pg", func(t *testing.T) {
		migs := []store.Migrations{executiondata.Migrations()}
		dsn := matrix.Storage(t, store.EnginePG, migs)
		open := func() *env {
			db, err := matrix.OpenWith(store.EnginePG, nil)(t.Context(), dsn, migs)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			t.Cleanup(func() { _ = db.Close() })
			return newEnv(t, db)
		}
		a, b := open(), open()
		tally := map[string]int{}
		for range deliveryRaces {
			raceOnce(t, a, b, tally)
		}
		t.Logf("%d races: %v", deliveryRaces, tally)
	})
}

// inTree runs fn in one Tx of e that first locks the root of id's tree,
// the way a run's round Tx and its end do: every write that moves a tree's
// executions takes that lock before it reads them.
func inTree(ctx context.Context, e *env, id kernel.ExecID, fn func(ctx context.Context, u app.Unit) error) error {
	return e.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		u := e.st.Bind(tx)
		if err := e.svc.LockRoots(ctx, u, id); err != nil {
			return err
		}
		return fn(ctx, u)
	})
}

// raceOnce builds a root run with a foreground tool on a, runs the four
// operations at once and checks the state they leave.
func raceOnce(t *testing.T, a, b *env, tally map[string]int) {
	t.Helper()
	root, rl := startRun(t, a)
	ra, err := a.svc.OpenAttempt(bg, root, rl, 1, false, nil)
	must(t, "open root", err)
	rx, _ := get(t, a, root)
	tool := newID("tool")
	// Start takes the tool's key in its Tx; OpenAttempt opens the attempt
	// in another, which keeps no Hold. Hold the key for the race or the
	// store's renewal lets go of a key this writer still uses.
	a.holdKey(t, kernel.ExecFenceKey(tool))
	_, tl, err := a.svc.Start(bg, app.StartCmd{ID: tool, Kind: domain.KindTool, Parent: root, Delivery: domain.Foreground,
		Owner: "o1", Branch: rx.Placement().Branch, RootRun: rx.Placement().RootRun})
	must(t, "start tool", err)
	ta, err := a.svc.OpenAttempt(bg, tool, *tl, 0, false, ra)
	must(t, "open tool", err)
	must(t, "tool emit", a.svc.Emit(ta, 1, payloads("out")))
	item := workdomain.ItemID(newID("cont"))

	ctx, cancel := context.WithTimeout(t.Context(), 3*testkit.Patience)
	defer cancel()
	start := make(chan struct{})
	var wg sync.WaitGroup
	var sdErr, cancelErr, toolEndErr, rootEndErr error
	run := func(dst *error, fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			*dst = fn()
		}()
	}
	run(&sdErr, func() error {
		return inTree(ctx, a, tool, func(ctx context.Context, u app.Unit) error {
			return a.svc.SetDeliveryIn(ctx, u, app.SetDeliveryCmd{ID: tool, D: domain.Background, Item: item, Attempt: ta, Handle: []byte("h")})
		})
	})
	run(&cancelErr, func() error {
		_, err := b.svc.Cancel(ctx, app.CancelCmd{Owner: "o1", ID: tool, Reason: domain.UserStop})
		return err
	})
	run(&toolEndErr, func() error {
		return inTree(ctx, a, tool, func(ctx context.Context, u app.Unit) error {
			return a.svc.EndIn(ctx, u, ta, domain.Outcome{Status: domain.Completed}, domain.ResultRef{})
		})
	})
	run(&rootEndErr, func() error {
		return inTree(ctx, a, root, func(ctx context.Context, u app.Unit) error {
			return a.svc.EndIn(ctx, u, ra, domain.Outcome{Status: domain.Completed}, domain.ResultRef{})
		})
	})
	close(start)
	wg.Wait()

	if cancelErr != nil || rootEndErr != nil {
		t.Fatalf("Cancel = %v, End of the parent = %v; neither can lose to a tool's operation", cancelErr, rootEndErr)
	}
	x, _ := get(t, a, tool)
	handed := sdErr == nil
	switch {
	case handed:
		if x.Delivery() != domain.Background || x.Work() != item || x.IsEnded() || x.State() != domain.StateStopping {
			t.Fatalf("SetDelivery succeeded but the tool is %s delivery %s work %q ended %v; want stopping, background, bound to %s",
				x.State(), x.Delivery(), x.Work(), x.IsEnded(), item)
		}
	default:
		if !errors.Is(sdErr, domain.ErrCancelRequested) && !errors.Is(sdErr, domain.ErrAlreadyEnded) && !errors.Is(sdErr, domain.ErrParentEnded) &&
			!errors.Is(sdErr, app.ErrAttemptClosed) && !errors.Is(sdErr, store.ErrLeaseLost) {
			t.Fatalf("SetDelivery failed with %v; want a refusal by the stop or an end", sdErr)
		}
		if x.Work() != "" || x.Delivery() != domain.Foreground {
			t.Fatalf("SetDelivery failed with %v but the tool is delivery %s work %q: a continuation is bound to a tool that did not hand over",
				sdErr, x.Delivery(), x.Work())
		}
	}
	if !handed && toolEndErr != nil && !errors.Is(toolEndErr, app.ErrAttemptClosed) && !errors.Is(toolEndErr, store.ErrLeaseLost) {
		t.Fatalf("End of the tool = %v; want it to succeed or find the attempt closed", toolEndErr)
	}
	if x.State() == domain.StateLive {
		t.Fatalf("the tool is still live after a Cancel that returned nil")
	}

	voided := 0
	for _, e := range []*env{a, b} {
		e.work.mu.Lock()
		voided += len(slices.DeleteFunc(slices.Clone(e.work.cancelled), func(id workdomain.ItemID) bool { return id != item }))
		e.work.mu.Unlock()
	}
	if want := map[bool]int{true: 1, false: 0}[handed]; voided != want {
		t.Fatalf("continuation %s voided %d times, handed over %v; want %d", item, voided, handed, want)
	}
	checkRaceStream(t, a, tool, *tl, x.IsEnded(), handed)

	switch {
	case handed:
		tally[handedOver]++
	case x.IsEnded():
		tally[toolEnded]++
	default:
		tally[stopped]++
	}
}

// checkRaceStream checks the tool's stream: one unbroken sequence from 1
// whose gens never go back, a Seal only when the tool ended and then only
// last; and the old gen's write is refused once the key was released.
func checkRaceStream(t *testing.T, e *env, tool kernel.ExecID, old kernel.LeaseRef, ended, handed bool) {
	t.Helper()
	var cs []domain.Chunk
	must(t, "read the tool", do(t, e, func(u app.Unit) error {
		var err error
		cs, err = u.Stream().ReadRange(bg, tool, 1, 1000)
		return err
	}))
	seals, outs := 0, 0
	for i, c := range cs {
		if c.Seq != int64(i+1) || i > 0 && c.Gen < cs[i-1].Gen {
			t.Fatalf("tool stream broken at %d: seq %d gen %d after gen %d", i, c.Seq, c.Gen, cs[max(i-1, 0)].Gen)
		}
		if c.Kind == domain.ChunkData && string(c.Payload) == "out" {
			outs++
		}
		if c.Kind == domain.ChunkSeal {
			seals++
			if i != len(cs)-1 {
				t.Fatalf("a Seal at %d of %d: chunks follow it", i+1, len(cs))
			}
		}
	}
	if want := map[bool]int{true: 1, false: 0}[ended]; seals != want {
		t.Fatalf("%d Seals, tool ended %v", seals, ended)
	}
	// The hand-over writes what the old attempt had not flushed under its
	// own lease before it lets the key go, so the new gen starts after it.
	if outs > 1 || handed && outs != 1 {
		t.Fatalf("the tool's output is in its stream %d times (handed over %v), want once after a hand-over and never twice", outs, handed)
	}
	if !handed && !ended {
		return // the key is still the old attempt's
	}
	err := appendChunks(t, e, tool, int64(len(cs)), old, data(int64(len(cs))+1, old.Gen, 1, "late"))
	if !errors.Is(err, store.ErrLeaseLost) {
		t.Fatalf("old gen %d wrote after the key was released (handed over %v, ended %v): %v", old.Gen, handed, ended, err)
	}
	if !handed {
		return
	}
	var next kernel.LeaseRef
	must(t, "continuation claim", do(t, e, func(u app.Unit) error {
		var err error
		next, err = e.hold(t, kernel.ExecFenceKey(tool), u)
		return err
	}))
	if next.Gen != old.Gen+1 {
		t.Fatalf("continuation claimed gen %d, want %d", next.Gen, old.Gen+1)
	}
}
