package loop_test

import (
	"context"
	"errors"
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// call is the n-th tool call of node a1 in w's run.
// round opens the stream and commits assistant node a1 calling shell
// twice; w moves to its head.
// execution reads exec; a missing one is nil.
// rootExec is the root execution of w's run.
// steal moves key's lease to another live process, as a takeover does.
// takeBack moves the run's writer lease to the next gen as this process,
// as a takeover attempt of the run does.
func TestAdoptExecs(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		round(t, d, &w)
		starts := []loopapp.ExecStart{execCall(w, 0), execCall(w, 1)}
		stopped, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := writes(d).AdoptExecs(stopped, w, starts); !errors.Is(err, context.Canceled) {
			t.Fatalf("already cancelled adoption = %v", err)
		}
		if execution(t, d, starts[0].Exec) != nil {
			t.Fatal("cancelled adoption created an execution")
		}
		leases, err := writes(d).AdoptExecs(ctx, w, starts)
		if err != nil {
			t.Fatal(err)
		}
		root := rootExec(t, d, w)
		for _, s := range starts {
			e := execution(t, d, s.Exec)
			l, ok := leases[s.Exec]
			if e == nil || !ok || l.Key != kernel.ExecFenceKey(s.Exec) {
				t.Fatalf("exec %s = %v, lease %+v", s.Exec, e, l)
			}
			if e.Kind() != execdomain.KindTool || e.Delivery() != execdomain.Foreground || e.Parent() != root {
				t.Fatalf("exec %s: kind %s delivery %s parent %s", s.Exec, e.Kind(), e.Delivery(), e.Parent())
			}
			if _, ok := d.Exec.Live(l); !ok {
				t.Fatalf("no live attempt for %s", s.Exec)
			}
		}
	})
}

func TestAdoptExecsAllOrNothing(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		round(t, d, &w)
		starts := []loopapp.ExecStart{execCall(w, 0), execCall(w, 1)}
		steal(t, d, kernel.ExecFenceKey(starts[1].Exec), "other")
		if _, err := writes(d).AdoptExecs(ctx, w, starts); !errors.Is(err, loopapp.ErrLeaseHeld) {
			t.Fatalf("AdoptExecs = %v, want ErrLeaseHeld", err)
		}
		for _, s := range starts {
			if e := execution(t, d, s.Exec); e != nil {
				t.Fatalf("exec %s started", s.Exec)
			}
		}
	})
}

// TestAdoptExecsNewGenAfterExpiry: a new gen of the run cannot adopt the
// exec key while its holder lives; once that process died it takes it over
// at the next gen.
func TestAdoptExecsNewGenAfterExpiry(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		round(t, d, &w)
		s := execCall(w, 0)
		c := writes(d)
		old, err := c.AdoptExecs(ctx, w, []loopapp.ExecStart{s})
		if err != nil {
			t.Fatal(err)
		}
		next := w
		next.Ref.Lease = takeBack(t, d, w.Ref.Lease)
		open(t, d, next)
		gone := storetest.TakeOver(t, d.DB, kernel.ExecFenceKey(s.Exec), false)
		if _, err := c.AdoptExecs(ctx, next, []loopapp.ExecStart{s}); !errors.Is(err, loopapp.ErrLeaseHeld) {
			t.Fatalf("AdoptExecs under a live exec lease = %v, want ErrLeaseHeld", err)
		}
		storetest.TakeOver(t, d.DB, gone.Key, true)
		got, err := c.AdoptExecs(ctx, next, []loopapp.ExecStart{s})
		if err != nil {
			t.Fatal(err)
		}
		if got[s.Exec].Gen <= old[s.Exec].Gen {
			t.Fatalf("gen %d after %d", got[s.Exec].Gen, old[s.Exec].Gen)
		}
		if _, ok := d.Exec.Live(got[s.Exec]); !ok {
			t.Fatal("no live attempt for the new gen")
		}
	})
}
