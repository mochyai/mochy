package app_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// Ports TestExecutionDeleteBranchRacesEnds: deleting a parent's branch races
// its foreground child's own end. No Tx deadlocks; afterwards nothing on
// the deleted tree is live, the child ended once, and no notice is queued
// on the deleted branch.
func TestDeleteBranchRacesChildEnd(t *testing.T) {
	t.Parallel()
	withRedos(t, func(t *testing.T, d fx, redos *storetest.Redos) {
		rounds := 10
		var before int64
		if d.DB.Engine() == store.EnginePG {
			rounds, before = 100, redos.Counts().Deadlock
		}
		for i := range rounds {
			w, in := claimed(t, d, fmt.Sprintf("dp%d", i), time.Minute)
			p := level{w: w, in: in}
			c := delegate(t, d, &p, fmt.Sprintf("dc%d", i))
			var delErr, endErr error
			var wg sync.WaitGroup
			wg.Go(func() { _, delErr = deleteBranch(d).Do(ctx, owner, p.w.Branch) })
			wg.Go(func() {
				endErr = d.Stores.EndRun(ctx, endPlan(t, d, c.w.Ref.Run, c.in.Lease, rundomain.Completed()))
				if errors.Is(endErr, runapp.ErrCanceled) {
					endErr = d.Stores.EndRun(ctx, endPlan(t, d, c.w.Ref.Run, c.in.Lease, rundomain.Stopped()))
				}
			})
			wg.Wait()
			if delErr != nil || endErr != nil {
				t.Fatalf("round %d: delete %v, child end %v", i, delErr, endErr)
			}
			if st, _ := state(t, d, kernel.ExecOf(p.w.Ref.Run)); st == execdomain.StateLive {
				t.Fatalf("round %d: parent still live on the deleted branch", i)
			}
			ce := kernel.ExecOf(c.w.Ref.Run)
			wantState(t, d, ce, execdomain.StateEnded, "")
			if n := count(chunks(t, d, c.w), execdomain.ChunkSeal); n != 1 {
				t.Fatalf("round %d: child sealed %d times", i, n)
			}
			if ns := notices(t, d, p.w.Branch); len(ns) != 0 {
				t.Fatalf("round %d: %d notices on the deleted branch", i, len(ns))
			}
		}
		if d.DB.Engine() == store.EnginePG {
			if after := redos.Counts().Deadlock; after != before {
				t.Fatalf("%d deadlocks", after-before)
			}
		}
	})
}
