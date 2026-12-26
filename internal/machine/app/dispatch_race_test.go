package app_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit"
)

// meetAtGetCall holds each transaction at its first GetCall until two have
// arrived, so both read the same call row before either saves it.
type meetAtGetCall struct {
	app.Tx
	arrive func()
}

func (tx meetAtGetCall) GetCall(ctx context.Context, id domain.CallID) (*domain.Call, int64, error) {
	tx.arrive()
	return tx.Tx.GetCall(ctx, id)
}

// Two dispatchers of one machine, the entry's after a connect and the hint
// loop's, read the same Queued call. The one that loses the save finds the
// call taken: it sends nothing and fails nothing, and the daemon gets the
// call once. On PG the loser's save matches no row; SQLite never lets two
// writers read the same version.
func TestConcurrentDispatchSendsOnce(t *testing.T) {
	t.Run("pg", func(t *testing.T) {
		w := pgWorld(t)
		var arrived atomic.Int32
		meet := make(chan struct{})
		arrive := func() {
			if arrived.Add(1) == 2 {
				close(meet)
			}
			select {
			case <-meet:
			case <-time.After(testkit.Patience):
				t.Error("the dispatchers never read the call together")
			}
		}
		holder := w.service("holder", func(cfg *app.Config) {
			bind := cfg.Bind
			cfg.Bind = func(tx store.Tx) app.Tx { return meetAtGetCall{bind(tx), arrive} }
		})
		caller := w.process("caller")
		id := w.local(holder)
		c := &conn{}
		epoch := w.connect(holder, id, c)
		req := execReq("dispatched-once", id)
		done := streamAsync(t, caller, req)
		w.queued(req.CallID)

		var dispatch sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			dispatch.Go(func() { errs[i] = holder.DispatchQueued(t.Context(), id) })
		}
		dispatch.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("dispatch: %v", err)
			}
		}
		if calls, _, _, _ := c.snapshot(); len(calls) != 1 {
			t.Fatalf("daemon got the call %d times", len(calls))
		}
		if err := holder.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "once", completed())); err != nil {
			t.Fatal(err)
		}
		requireOneEnd(t, done)
	})
}

// redoAfter makes the next transaction fail at its commit, runs between, and
// runs the transaction again, as an engine redoes one whose commit failed
// retryably.
type redoAfter struct {
	store.Transactor
	armed   atomic.Bool
	between func()
}

var errCommit = errors.New("commit failed")

func (r *redoAfter) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	if !r.armed.CompareAndSwap(true, false) {
		return r.Transactor.InTx(ctx, fn, opts...)
	}
	err := r.Transactor.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return errCommit
	}, opts...)
	if !errors.Is(err, errCommit) {
		return err
	}
	r.between()
	return r.Transactor.InTx(ctx, fn, opts...)
}

// A dispatch is decided by the attempt that commits: when the first commit
// fails and the call is canceled before the redo, the redo finds the call
// ended and the daemon gets nothing.
func TestRedoneDispatchSendsWhatTheCommitDecided(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		redo := &redoAfter{}
		holder := w.service("holder", func(cfg *app.Config) {
			redo.Transactor = cfg.Tx
			cfg.Tx = redo
		})
		caller := w.process("caller")
		id := w.local(holder)
		c := &conn{}
		w.connect(holder, id, c)
		req := execReq("canceled-before-redo", id)
		done := streamAsync(t, caller, req)
		w.queued(req.CallID)

		redo.between = func() {
			if err := caller.CancelCall(t.Context(), req.CallID); err != nil {
				t.Error(err)
			}
		}
		redo.armed.Store(true)
		if err := holder.DispatchQueued(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if redo.armed.Load() {
			t.Fatal("the dispatch ran no transaction")
		}
		if calls, _, _, _ := c.snapshot(); len(calls) != 0 {
			t.Fatalf("daemon got %d calls, want none", len(calls))
		}
		if st := w.call(req.CallID).State(); st != domain.CallEndedState {
			t.Fatalf("state %v, want Ended", st)
		}
		select {
		case <-done:
		case <-time.After(testkit.Patience):
			t.Fatal("the canceled call did not end")
		}
	})
}
