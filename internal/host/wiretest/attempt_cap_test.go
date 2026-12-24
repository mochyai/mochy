package wiretest

import (
	"context"
	"github.com/mochyai/mochy/internal/host/wire"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// heldAttempts holds every run.attempt open until release closes, except
// the parent's, which returns at once.
type heldAttempts struct {
	jobsFake
	parent  kernel.RunID
	started chan struct{}
	release chan struct{}
}

func (h *heldAttempts) RunAttempt(ctx context.Context, a runapp.Attempt) (runapp.AttemptResult, error) {
	if a.Run == h.parent {
		return runapp.AttemptResult{Kind: runapp.ResultDone}, nil
	}
	h.started <- struct{}{}
	select {
	case <-h.release:
		return runapp.AttemptResult{Kind: runapp.ResultDone}, nil
	case <-ctx.Done():
		return runapp.AttemptResult{}, ctx.Err()
	}
}

// TestWaitDeadlineRunsWhileSubagentsHoldTheWorker (ported): the old worker
// launched every claimed attempt without a concurrency bound (910e189
// internal/biz/task/worker.go:193-202), so sub-agents held by long attempts
// never kept their parent's deadline from being claimed. With 70 child
// attempts held in one process, the parent's attempt due at its
// foreground window is still claimed and runs.
func TestWaitDeadlineRunsWhileSubagentsHoldTheWorker(t *testing.T) {
	t.Parallel()
	const n = 70
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		h := &heldAttempts{parent: "r-parent", started: make(chan struct{}, n), release: make(chan struct{})}
		js := h.jobsFake.jobs()
		js.Attempts = h
		r := newRig(t, db, js)
		for i := range n {
			run := kernel.RunID("r-" + string(rune('A'+i/26)) + string(rune('a'+i%26)))
			b, err := runapp.EncodeAttempt(runapp.AttemptPayload{Run: run, Exec: kernel.ExecOf(run), Branch: kernel.BranchID("b-" + string(run))})
			if err != nil {
				t.Fatal(err)
			}
			r.enqueue(t, runapp.KindAttempt, b)
		}
		p := workapp.NewProcess(db.Process(), workapp.Options{})
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		wg.Go(func() {
			workapp.ClaimLoop{Items: r.w, Hints: db.Hints(), Clock: r.clock, Kinds: r.reg, Process: p,
				Attempt: workapp.RunAttempt{Items: r.w, Clock: r.clock, Process: p}}.Run(ctx)
		})
		defer func() { close(h.release); cancel(); wg.Wait() }()
		deadline := time.After(20 * time.Second)
		for i := range n {
			select {
			case <-h.started:
			case <-deadline:
				t.Fatalf("%d of %d child attempts run", i, n)
			}
		}
		b, err := runapp.EncodeAttempt(runapp.AttemptPayload{Run: h.parent, Exec: kernel.ExecOf(h.parent), Branch: "b-parent"})
		if err != nil {
			t.Fatal(err)
		}
		waitState(t, r, r.enqueue(t, runapp.KindAttempt, b), workdomain.Succeeded)
	})
}
