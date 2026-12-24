package app_test

import (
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

// Ports TestExecutionBackgroundRacesItsEnd: send-now moving a foreground
// child to the background races the child's own end. Either the move wins
// and the child's result reaches the parent's branch as one notice, or the
// end wins, nothing moves and no notice is written; no Tx deadlocks.
func TestSendNowBackgroundRacesChildEnd(t *testing.T) {
	t.Parallel()
	withRedos(t, func(t *testing.T, d fx, redos *storetest.Redos) {
		rounds := 20
		if d.DB.Engine() == store.EnginePG {
			rounds = 200
		}
		before := int64(0)
		if d.DB.Engine() == store.EnginePG {
			before = redos.Counts().Deadlock
		}
		moved := 0
		for i := range rounds {
			w, in := claimed(t, d, fmt.Sprintf("bp%d", i), time.Minute)
			p := level{w: w, in: in}
			c := delegate(t, d, &p, fmt.Sprintf("bc%d", i))
			var sendErr, endErr error
			var wg sync.WaitGroup
			wg.Go(func() {
				sendErr = runapp.Release(d.Stores, ctx, sendNowPlan(t, d, p.w.Ref.Run, p.w.Branch, fmt.Sprintf("now%d", i), "now"))
			})
			wg.Go(func() {
				endErr = d.Stores.EndRun(ctx, endPlan(t, d, c.w.Ref.Run, c.in.Lease, rundomain.Completed()))
			})
			wg.Wait()
			if sendErr != nil || endErr != nil {
				t.Fatalf("round %d: send-now %v, child end %v", i, sendErr, endErr)
			}
			e := wantState(t, d, kernel.ExecOf(c.w.Ref.Run), execdomain.StateEnded, "")
			if e.Outcome().Status != execdomain.Completed {
				t.Fatalf("round %d: child %+v", i, e.Outcome())
			}
			ns := notices(t, d, p.w.Branch)
			switch e.Delivery() {
			case execdomain.Background:
				moved++
				if len(ns) != 1 || e.State() != execdomain.StateDelivered || e.Route() != execdomain.ToInbox {
					t.Fatalf("round %d: moved child %s via %s with %d notices, want one notice", i, e.State(), e.Route(), len(ns))
				}
			default:
				if len(ns) != 0 || e.State() == execdomain.StateDelivered {
					t.Fatalf("round %d: child ended in the foreground, %s with %d notices", i, e.State(), len(ns))
				}
			}
		}
		t.Logf("%s: the move won %d of %d rounds", d.DB.Engine(), moved, rounds)
		if d.DB.Engine() == store.EnginePG {
			if after := redos.Counts().Deadlock; after != before {
				t.Fatalf("%d deadlocks", after-before)
			}
		}
	})
}
