package data_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
)

type handlerFunc func(context.Context, app.AttemptInput) domain.Outcome

func (f handlerFunc) Handle(ctx context.Context, in app.AttemptInput) domain.Outcome {
	return f(ctx, in)
}

// TestCrashThenReopenTakesOver: a process claims an item and crashes (Close
// without Retire). A new process on the same storage takes the Running item
// over and runs it: on SQLite within a second of reopening (D-r2-10), on
// PG once the crashed liveness row expires.
func TestCrashThenReopenTakesOver(t *testing.T) {
	crashThenReopen(t)
}

func crashThenReopen(t *testing.T, opts ...matrix.Option) {
	const ttl = 3 * time.Second
	matrix.Reopen(t, []store.Migrations{workdata.Migrations()}, "liveness_ttl="+ttl.String(), func(t *testing.T, open func(*testing.T) store.DB) {
		db := open(t)
		f := newFx(db)
		id := f.enqueue(t, "job", "p")
		f.acquire(t, id, "")
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		db = open(t)
		within := time.Second
		if db.Engine() == store.EnginePG {
			within = ttl + ttl/3 + time.Second
		}
		clock := logicalclock.New(f.clock.Now())
		st := workdata.New(db, workdata.Options{Kinds: lookup})
		reg := app.NewRegistry()
		ran := make(chan app.AttemptInput, 1)
		h := handlerFunc(func(_ context.Context, in app.AttemptInput) domain.Outcome {
			ran <- in
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		})
		if err := reg.Register(app.KindReg{Name: "job", Spec: specs["job"], Handler: h, MaxConcurrent: 1}); err != nil {
			t.Fatal(err)
		}
		p := app.NewProcess(db.Process(), app.Options{})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		start := time.Now()
		go func() {
			defer close(done)
			app.ClaimLoop{Items: st, Hints: db.Hints(), Clock: clock, Kinds: reg, Process: p,
				Attempt: app.RunAttempt{Items: st, Clock: clock, Process: p}}.Run(ctx)
		}()
		defer func() { cancel(); <-done }()
		select {
		case in := <-ran:
			took := time.Since(start)
			if in.ItemID != id || in.No != 2 {
				t.Fatalf("took over %+v, want attempt 2 of %s", in, id)
			}
			if db.Engine() == store.EnginePG && took < ttl/3 {
				t.Fatalf("PG took over after %v, before the crashed row could expire", took)
			}
			t.Logf("taken over after %v", took)
		case <-time.After(within):
			t.Fatalf("not taken over within %v of reopening", within)
		}
	}, opts...)
}
