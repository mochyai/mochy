package data_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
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

func (l *gateLeases) WithTransient(tx store.Tx, key string, fn func(kernel.LeaseRef) error) error {
	return l.Leases.WithTransient(tx, key, func(ref kernel.LeaseRef) error {
		if l.calls.Add(1) == 2 {
			close(l.voidAcquired)
		}
		return fn(ref)
	})
}

type gateDB struct {
	store.DB
	leases  store.Leases
	retried atomic.Bool
}

func (d *gateDB) Leases() store.Leases {
	if d.leases != nil {
		return d.leases
	}
	return d.DB.Leases()
}

func (d *gateDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	return d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		err := fn(ctx, tx)
		if errors.Is(err, store.ErrRetryable) {
			d.retried.Store(true)
		}
		return err
	}, opts...)
}

// TestClaimAndVoidLockOrder verifies Acquire, VoidTx, End, EndTx, ProgressTx
// and Purge all lock store_leases before work_items, avoiding PostgreSQL
// deadlock redos when they race.
func TestClaimAndVoidLockOrder(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, base store.DB) {
		if base.Engine() != store.EnginePG {
			t.Skip("concurrent row locks require PostgreSQL")
		}
		t.Run("AcquireVsVoid", func(t *testing.T) {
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

		t.Run("EndVsProgress", func(t *testing.T) {
			db := &gateDB{DB: base}
			f := newFx(db)
			for range 12 {
				id := f.enqueue(t, "job", "end-vs-progress")
				f.acquire(t, id, "A")
				f.kill(t, "A")
				b := f.acquire(t, id, "")
				start := make(chan struct{})
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					if _, err := f.st.End(t.Context(), b.No, b.Lease, succeeded(), f.clock.Now(), specs["job"]); err != nil {
						t.Errorf("End: %v", err)
					}
				}()
				go func() {
					defer wg.Done()
					<-start
					err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
						return f.st.ProgressTx(ctx, tx, b.Lease)
					})
					if err != nil {
						t.Errorf("ProgressTx: %v", err)
					}
				}()
				close(start)
				wg.Wait()
			}
			if db.retried.Load() {
				t.Fatal("End versus ProgressTx deadlocked and required a transaction redo")
			}
		})

		t.Run("EndTxVsAcquire", func(t *testing.T) {
			db := &gateDB{DB: base}
			f := newFx(db)
			for range 12 {
				id := f.enqueue(t, "owned", "endtx-vs-acquire")
				a := f.acquire(t, id, "A")
				f.kill(t, "A")
				held, done := db.Process().Hold(t.Context(), a.Lease.Key)
				start := make(chan struct{})
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
						return f.st.EndTx(ctx, tx, a.Lease, succeeded(), f.clock.Now())
					})
					if err != nil && !errors.Is(err, store.ErrLeaseLost) {
						t.Errorf("EndTx: %v", err)
					}
				}()
				go func() {
					defer wg.Done()
					<-start
					_, err := f.st.Acquire(held, id, f.clock.Now(), specs["owned"])
					if err != nil && !errors.Is(err, domain.ErrTerminal) {
						t.Errorf("Acquire: %v", err)
					}
				}()
				close(start)
				wg.Wait()
				done()
			}
			if db.retried.Load() {
				t.Fatal("EndTx versus Acquire deadlocked and required a transaction redo")
			}
		})

		t.Run("PurgeVsAcquire", func(t *testing.T) {
			db := &gateDB{DB: base}
			f := newFx(db)
			for range 12 {
				id := f.enqueue(t, "job", "purge-vs-acquire")
				a := f.acquire(t, id, "")
				if _, err := f.st.End(t.Context(), a.No, a.Lease, succeeded(), f.clock.Now(), specs["job"]); err != nil {
					t.Fatal(err)
				}
				f.clock.AdvanceTo(f.clock.Now().Add(2 * time.Hour))
				held, done := db.Process().Hold(t.Context(), a.Lease.Key)
				start := make(chan struct{})
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					if _, err := f.st.Purge(t.Context(), f.clock.Now(), specs, 100); err != nil {
						t.Errorf("Purge: %v", err)
					}
				}()
				go func() {
					defer wg.Done()
					<-start
					// Contend on the same default fence key and item row.
					_, err := f.st.Acquire(held, id, f.clock.Now(), specs["job"])
					if err != nil && !errors.Is(err, domain.ErrTerminal) && !errors.Is(err, app.ErrNotFound) {
						t.Errorf("Acquire: %v", err)
					}
				}()
				close(start)
				wg.Wait()
				done()
			}
			if db.retried.Load() {
				t.Fatal("Purge versus Acquire deadlocked and required a transaction redo")
			}
		})
	})
}
