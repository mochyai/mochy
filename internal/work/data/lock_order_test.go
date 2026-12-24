package data_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

type gateLeases struct {
	store.Leases
	calls                    atomic.Int32
	claimReady, voidAcquired chan struct{}
}

func (l *gateLeases) Acquire(tx store.Tx, key string, opts ...store.AcquireOption) (kernel.LeaseRef, error) {
	n := l.calls.Add(1)
	if n == 1 {
		close(l.claimReady)
		select {
		case <-l.voidAcquired:
		case <-tx.Done():
			return kernel.LeaseRef{}, context.Canceled
		}
	}
	ref, err := l.Leases.Acquire(tx, key, opts...)
	if n == 2 {
		close(l.voidAcquired)
	}
	return ref, err
}

type gateDB struct {
	store.DB
	leases  *gateLeases
	retried atomic.Bool
}

func (d *gateDB) Leases() store.Leases { return d.leases }

func (d *gateDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	return d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		err := fn(ctx, tx)
		if errors.Is(err, store.ErrRetryable) {
			d.retried.Store(true)
		}
		return err
	}, opts...)
}

// TestClaimAndVoidLockOrder verifies Acquire and VoidTx lock store_leases
// before work_items, avoiding a PostgreSQL deadlock redo when they race.
func TestClaimAndVoidLockOrder(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, base store.DB) {
		if base.Engine() != store.EnginePG {
			t.Skip("concurrent row locks require PostgreSQL")
		}
		g := &gateLeases{Leases: base.Leases(), claimReady: make(chan struct{}), voidAcquired: make(chan struct{})}
		db := &gateDB{DB: base, leases: g}
		f := newFx(db)
		id := f.enqueue(t, "job", "lock-order")
		item, _, err := f.st.Get(t.Context(), app.RefID(id))
		if err != nil {
			t.Fatal(err)
		}
		held, done := db.Process().Hold(t.Context(), item.FenceKey())
		defer done()
		claimErr := make(chan error, 1)
		go func() {
			_, err := f.st.Acquire(held, id, f.clock.Now(), specs["job"])
			claimErr <- err
		}()
		<-g.claimReady
		if err := f.void(t, app.RefID(id)); err != nil {
			t.Fatalf("void: %v", err)
		}
		if err := <-claimErr; err == nil {
			t.Fatal("Acquire succeeded on a voided item")
		}
		if db.retried.Load() {
			t.Fatal("Acquire versus VoidTx deadlocked and required a transaction redo")
		}
	})
}
