package data_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
)

// TestRollingDeploy: one process runs ahead, then drains within its grace
// and retires while another claims. Items that stopped in budget count no
// retry; the one that outlived the grace is taken over once, counted as
// one failure, and still ends succeeded.
func TestRollingDeploy(t *testing.T) {
	const (
		items = 200
		ttl   = 2 * time.Second
	)
	matrix.Reopen(t, []store.Migrations{workdata.Migrations()}, "liveness_ttl="+ttl.String(), func(t *testing.T, open func(*testing.T) store.DB) {
		dbA := open(t)
		if dbA.Engine() != store.EnginePG {
			t.Skip("PG only: a rolling deploy runs two processes on one store")
		}
		dbB := open(t)
		clock := logicalclock.New(time.Now().UTC().Truncate(time.Microsecond))
		kinds := func(k domain.KindName) (domain.KindSpec, error) {
			if k == "stuck" {
				k = "job"
			}
			return lookup(k)
		}
		var mu sync.Mutex
		runs := map[domain.ItemID]int{}
		var stuckRuns, done atomic.Int64
		job := handlerFunc(func(_ context.Context, in app.AttemptInput) domain.Outcome {
			mu.Lock()
			runs[in.ItemID]++
			mu.Unlock()
			done.Add(1)
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		})
		stuck := handlerFunc(func(ctx context.Context, in app.AttemptInput) domain.Outcome {
			mu.Lock()
			runs[in.ItemID]++
			mu.Unlock()
			if stuckRuns.Add(1) == 1 {
				<-ctx.Done() // outlives the grace; the takeover runs again
				return domain.Outcome{Kind: domain.OutcomeFailed}
			}
			done.Add(1)
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		})

		launch := func(db store.DB) (process *app.Process, stop func()) {
			st := workdata.New(db, workdata.Options{Kinds: kinds})
			reg := app.NewRegistry()
			mustReg(t, reg.Register(app.KindReg{Name: "job", Spec: mustSpec(t, kinds, "job"), Handler: job, MaxConcurrent: 3}))
			mustReg(t, reg.Register(app.KindReg{Name: "stuck", Spec: mustSpec(t, kinds, "stuck"), Handler: stuck, MaxConcurrent: 1}))
			p := app.NewProcess(db.Process(), app.Options{})
			ctx, cancel := context.WithCancel(t.Context())
			exited := make(chan struct{})
			go func() {
				defer close(exited)
				app.ClaimLoop{Items: st, Hints: db.Hints(), Clock: clock, Kinds: reg, Process: p,
					Attempt: app.RunAttempt{Items: st, Clock: clock, Process: p}}.Run(ctx)
			}()
			return p, func() { cancel(); <-exited }
		}

		st := workdata.New(dbA, workdata.Options{Kinds: kinds})
		stuckID := enqueueKind(t, dbA, st, clock, "stuck", "stuck")
		var ids []domain.ItemID
		for range items {
			ids = append(ids, enqueueKind(t, dbA, st, clock, "job", "p"))
		}
		pA, stopA := launch(dbA)
		defer stopA()
		testkit.Eventually(t, "the stuck item to be in flight", testkit.Patience, func() bool {
			return stateOf(t, st, stuckID) == domain.Running
		})
		// A runs to the halfway mark.
		testkit.Eventually(t, "half the items to succeed", testkit.Patience, func() bool {
			return done.Load() >= items/2
		})

		_, stopB := launch(dbB)
		defer stopB()
		forced := (app.Drain{Process: pA}).Do(context.Background(), time.Second)
		if forced != 1 {
			t.Fatalf("drain forced %d attempts, want only the stuck one", forced)
		}
		if err := dbA.Process().Retire(context.Background()); err != nil {
			t.Fatalf("retire: %v", err)
		}

		testkit.Eventually(t, "every item to succeed", testkit.Patience, func() bool {
			return done.Load() >= items+1
		})

		mu.Lock()
		defer mu.Unlock()
		for _, id := range ids {
			if runs[id] != 1 {
				t.Errorf("item %s ran %d times, want exactly once", id, runs[id])
			}
			it, _, err := st.Get(t.Context(), app.RefID(id))
			if err != nil || it.Snapshot().Failures != 0 {
				t.Errorf("item %s ended with %d failures, %v; a stop in budget costs none", id, it.Snapshot().Failures, err)
			}
		}
		it, recs, err := st.Get(t.Context(), app.RefID(stuckID))
		if err != nil || runs[stuckID] != 2 {
			t.Fatalf("the stuck item ran %d times, %v; want the forced attempt and one takeover", runs[stuckID], err)
		}
		if len(recs) != 2 || recs[0].Outcome.Kind != domain.OutcomeAbandoned || recs[1].Outcome.Kind != domain.OutcomeSucceeded {
			t.Fatalf("the stuck item %+v records %+v; want one abandoned attempt, counted, then a success", it.Snapshot(), recs)
		}
	})
}

func mustReg(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func mustSpec(t *testing.T, lookup func(domain.KindName) (domain.KindSpec, error), k domain.KindName) domain.KindSpec {
	t.Helper()
	s, err := lookup(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func enqueueKind(t *testing.T, db store.DB, st *workdata.Store, clock *logicalclock.Clock, kind domain.KindName, payload string) domain.ItemID {
	t.Helper()
	id, created, err := submit(t, db, st, clock, app.EnqueueReq{Kind: kind, Payload: []byte(payload), Due: clock.Now()})
	if err != nil || !created {
		t.Fatalf("Enqueue %s: created %v, err %v", kind, created, err)
	}
	return id
}

func stateOf(t *testing.T, st *workdata.Store, id domain.ItemID) domain.ItemState {
	t.Helper()
	it, _, err := st.Get(t.Context(), app.RefID(id))
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}
	return it.State()
}
