package data_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/bustest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
	"github.com/mochyai/mochy/internal/work/worktest"
)

// TestCrashThenReopenDegradedBus is TestCrashThenReopenTakesOver on the
// degraded bus: the takeover's wake is a Resync, which it only delays.
func TestCrashThenReopenDegradedBus(t *testing.T) {
	crashThenReopen(t, matrix.HintBus(bustest.Degraded(t)))
}

// TestClaimLoopDegradedBus: on a bus that loses, merges, repeats and
// delays ready Hints and never delivers at once, making every loss up with
// a Resync, ClaimLoops still run each due item exactly once: one loop on
// SQLite, two processes on PG.
func TestClaimLoopDegradedBus(t *testing.T) {
	t.Parallel()
	matrix.Reopen(t, []store.Migrations{workdata.Migrations()}, "", func(t *testing.T, open func(*testing.T) store.DB) {
		dbs := []store.DB{open(t)}
		if dbs[0].Engine() == store.EnginePG {
			dbs = append(dbs, open(t))
		}
		clock := logicalclock.New(time.Now().UTC().Truncate(time.Microsecond))
		var mu sync.Mutex
		runs := map[domain.ItemID]int{}
		h := handlerFunc(func(_ context.Context, in app.AttemptInput) domain.Outcome {
			mu.Lock()
			runs[in.ItemID]++
			mu.Unlock()
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		})
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		defer func() { cancel(); wg.Wait() }()
		var stores []*workdata.Store
		for _, db := range dbs {
			st := workdata.New(db, workdata.Options{Kinds: lookup})
			stores = append(stores, st)
			reg := app.NewRegistry()
			if err := reg.Register(app.KindReg{Name: "job", Spec: specs["job"], Handler: h, MaxConcurrent: 4}); err != nil {
				t.Fatal(err)
			}
			p := app.NewProcess(db.Process(), app.Options{})
			wg.Add(1)
			go func() {
				defer wg.Done()
				app.ClaimLoop{Items: st, Hints: db.Hints(), Clock: clock, Kinds: reg, Process: p,
					Attempt: app.RunAttempt{Items: st, Clock: clock, Process: p}}.Run(ctx)
			}()
		}
		// One item at a time, each enqueued once the last one ran: the
		// loops are idle, so only this item's ready Hint, or the Resync
		// that makes up for losing it, can wake a claim.
		const n = 30
		var ids []domain.ItemID
		for i := range n {
			st := stores[i%len(stores)]
			req := app.EnqueueReq{Kind: "job", Payload: []byte("p"), Due: clock.Now()}
			id, created, err := submit(t, dbs[i%len(dbs)], st, clock, req)
			if err != nil || !created {
				t.Fatalf("Enqueue: created %v, err %v", created, err)
			}
			ids = append(ids, id)
			waitSucceeded(t, st, id)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, id := range ids {
			if runs[id] != 1 {
				t.Errorf("item %s ran %d times", id, runs[id])
			}
		}
	}, matrix.HintBus(bustest.Degraded(t)))
}

// waitSucceeded waits for id to succeed within the suite's bound.
func waitSucceeded(t *testing.T, st *workdata.Store, id domain.ItemID) {
	t.Helper()
	for deadline := time.Now().Add(bustest.Wait); ; time.Sleep(5 * time.Millisecond) {
		it, _, err := st.Get(t.Context(), app.RefID(id))
		if err != nil {
			t.Fatalf("Get %s: %v", id, err)
		}
		if it.State() == domain.Succeeded {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("item %s not run within %v: %v", id, bustest.Wait, it.State())
		}
	}
}

// TestClaimLoopDegradedCandidates: behind a Candidates whose Due half is
// stale, repeated or short and whose NextDue is late or missing, each made
// up by a wake, ClaimLoops still run each due item exactly once and do not
// stall: one loop on SQLite, two processes on PG, each with its own index.
// Items come one at a time while the loops idle, so only the index's own
// make-up wake can claim one it dropped; later ones need a NextDue the
// index may report late; a batch sharing a FenceKey waits for the key.
func TestClaimLoopDegradedCandidates(t *testing.T) {
	t.Parallel()
	matrix.Reopen(t, []store.Migrations{workdata.Migrations()}, "", func(t *testing.T, open func(*testing.T) store.DB) {
		dbs := []store.DB{open(t)}
		if dbs[0].Engine() == store.EnginePG {
			dbs = append(dbs, open(t))
		}
		clock := logicalclock.New(time.Now().UTC().Truncate(time.Microsecond))
		var mu sync.Mutex
		runs := map[domain.ItemID]int{}
		h := handlerFunc(func(_ context.Context, in app.AttemptInput) domain.Outcome {
			mu.Lock()
			runs[in.ItemID]++
			mu.Unlock()
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		})
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		defer func() { cancel(); wg.Wait() }()
		var stores []*workdata.Store
		for _, db := range dbs {
			st := workdata.New(db, workdata.Options{Kinds: lookup})
			stores = append(stores, st)
			reg := app.NewRegistry()
			for _, k := range []domain.KindName{"job", "branch"} {
				if err := reg.Register(app.KindReg{Name: k, Spec: specs[k], Handler: h, MaxConcurrent: 4}); err != nil {
					t.Fatal(err)
				}
			}
			idx := worktest.Degrade(t, st, db.Hints())
			p := app.NewProcess(db.Process(), app.Options{})
			wg.Go(func() {
				app.ClaimLoop{Items: idx, Hints: idx, Clock: clock, Kinds: reg, Process: p,
					Attempt: app.RunAttempt{Items: st, Clock: clock, Process: p}}.Run(ctx)
			})
		}
		var ids []domain.ItemID
		enqueue := func(i int, kind domain.KindName, payload string, due time.Time) domain.ItemID {
			req := app.EnqueueReq{Kind: kind, Payload: []byte(payload), Due: due}
			id, created, err := submit(t, dbs[i%len(dbs)], stores[i%len(stores)], clock, req)
			if err != nil || !created {
				t.Fatalf("Enqueue: created %v, err %v", created, err)
			}
			ids = append(ids, id)
			return id
		}
		for i := range 20 {
			waitSucceeded(t, stores[0], enqueue(i, "job", "p", clock.Now()))
		}
		for i := range 10 {
			// A finished job's timeout has the same deadline as the
			// next Due. Let it disarm before looking for the loop's timer.
			testkit.Eventually(t, "previous timers to stop", bustest.Wait, func() bool {
				_, armed := clock.NextDeadline()
				return !armed
			})
			due := clock.Now().Add(time.Minute)
			id := enqueue(i, "job", "p", due)
			// Also race the last enqueue on each store against the wake:
			// the loop may first see the job when it is already due.
			if i < 10-len(stores) {
				testkit.Eventually(t, "claim timer for the next job", bustest.Wait, func() bool {
					at, armed := clock.NextDeadline()
					return armed && at.Equal(due)
				})
			}
			clock.AdvanceTo(due)
			waitSucceeded(t, stores[0], id)
		}
		br := string(key("br"))
		var batch []domain.ItemID
		for i := range 20 {
			kind, payload := domain.KindName("job"), "p"
			if i%2 == 0 {
				kind, payload = "branch", br
			}
			batch = append(batch, enqueue(i, kind, payload, clock.Now()))
		}
		for _, id := range batch {
			waitSucceeded(t, stores[0], id)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, id := range ids {
			if runs[id] != 1 {
				t.Errorf("item %s ran %d times", id, runs[id])
			}
		}
	})
}
