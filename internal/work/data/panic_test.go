package data_test

import (
	"context"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
)

// TestPanickingHandlerDoesNotStopTheProcess (red line 9): a handler that
// panics fails only its own attempt, with no retry, class panic; the
// process keeps claiming and runs the next item.
func TestPanickingHandlerDoesNotStopTheProcess(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, db store.DB) {
		f := newFx(db)
		boom := f.enqueue(t, "job", "boom")
		ok := f.enqueue(t, "job", "ok")
		var mu sync.Mutex
		ran := map[domain.ItemID]int{}
		h := handlerFunc(func(_ context.Context, in app.AttemptInput) domain.Outcome {
			mu.Lock()
			ran[in.ItemID]++
			mu.Unlock()
			if in.ItemID == boom {
				panic("handler failed")
			}
			return succeeded()
		})
		reg := app.NewRegistry()
		if err := reg.Register(app.KindReg{Name: "job", Spec: specs["job"], Handler: h, MaxConcurrent: 1}); err != nil {
			t.Fatal(err)
		}
		p := app.NewProcess(db.Process(), app.Options{})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			app.ClaimLoop{Items: f.st, Hints: db.Hints(), Clock: f.clock, Kinds: reg, Process: p,
				Attempt: app.RunAttempt{Items: f.st, Clock: f.clock, Process: p}}.Run(ctx)
		}()
		defer func() { cancel(); <-done }()

		testkit.Eventually(t, "both items to end", testkit.Patience, func() bool {
			return f.state(t, boom).Terminal() && f.state(t, ok).Terminal()
		})
		if st := f.state(t, boom); st != domain.Dead {
			t.Fatalf("the panicked item is %v, want Dead: a panic is not retried", st)
		}
		if st := f.state(t, ok); st != domain.Succeeded {
			t.Fatalf("the item after the panic is %v, want Succeeded", st)
		}
		if _, recs, err := f.st.Get(t.Context(), app.RefID(boom)); err != nil {
			t.Fatal(err)
		} else if len(recs) != 1 || recs[0].Outcome.Class != "panic" || recs[0].Outcome.Retryable {
			t.Fatalf("the panicked attempt %+v, want one non-retryable panic", recs)
		}
		mu.Lock()
		defer mu.Unlock()
		if ran[boom] != 1 || ran[ok] != 1 {
			t.Fatalf("handler ran %v, want each item once", ran)
		}
	})
}
