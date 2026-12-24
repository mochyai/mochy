package loop_test

import (
	"context"
	"errors"
	"testing"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// A stop holds the tree's root lock (Cancel locks it first) while
// the loop writes. Every loop write locks the root first, so it waits for
// the stop's commit and then reads stopping under the lock: results are
// refused with execdomain.ErrStopped, a cancelled close and an adoption
// commit. None ends in a CAS conflict on the root. PG only: SQLite's one
// writer serializes the two Tx outright.
func TestLoopWritesQueueBehindStop(t *testing.T) {
	t.Parallel()
	type racer func(context.Context) error
	cases := []struct {
		name string
		// prep writes what the case needs before the stop, and returns the
		// write that races it.
		prep func(t *testing.T, a fx, w *loopapp.Write) racer
		want error
	}{
		{"results are refused", func(t *testing.T, a fx, w *loopapp.Write) racer {
			rs := adopted(t, a, w, 1)
			rs[0].Effect, rs[0].Node = loopapp.EffectEnd, result(*w, rs[0], "done", false)
			return func(ctx context.Context) error { _, err := writes(a).RecordResults(ctx, *w, rs); return err }
		}, execdomain.ErrStopped},
		{"a cancelled close commits", func(t *testing.T, a fx, w *loopapp.Write) racer {
			rs := adopted(t, a, w, 1)
			rs[0].Effect, rs[0].Cancelled = loopapp.EffectEnd, true
			rs[0].Node = result(*w, rs[0], "cancelled", true)
			return func(ctx context.Context) error { _, err := writes(a).RecordResults(ctx, *w, rs); return err }
		}, nil},
		{"an adoption commits", func(t *testing.T, a fx, w *loopapp.Write) racer {
			round(t, a, w)
			s := []loopapp.ExecStart{execCall(*w, 0)}
			return func(ctx context.Context) error { _, err := writes(a).AdoptExecs(ctx, *w, s); return err }
		}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var waits storetest.LockWaits
			matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
				a, b := newFx(t, db), newFx(t, db)
				if a.DB.Engine() != store.EnginePG {
					return // one writer: the stop and the write cannot overlap
				}
				w := write(t, a, "1")
				race := c.prep(t, a, &w)
				locked, release := make(chan struct{}), make(chan struct{})
				stopped := make(chan error, 1)
				go func() {
					stopped <- b.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
						_, err := b.Exec.CancelIn(ctx, b.Exec.Unit(tx), execapp.CancelCmd{Owner: owner,
							ID: rootExec(t, b, w), Reason: execdomain.UserStop})
						close(locked)
						<-release
						return err
					})
				}()
				<-locked
				done := make(chan error, 1)
				go func() { done <- race(waits.Watch(ctx)) }()
				// The write is blocked on the stop's root lock, so it cannot have
				// finished.
				waits.Await(t, 1)
				select {
				case err := <-done:
					t.Fatalf("the write did not wait for the stop's root lock: %v", err)
				default:
				}
				close(release)
				if err := <-stopped; err != nil {
					t.Fatalf("stop: %v", err)
				}
				err := <-done
				if errors.Is(err, execapp.ErrConflict) || !errors.Is(err, c.want) || c.want == nil && err != nil {
					t.Fatalf("write = %v, want %v", err, c.want)
				}
			}, matrix.Wrap(waits.Wrap))
		})
	}
}
