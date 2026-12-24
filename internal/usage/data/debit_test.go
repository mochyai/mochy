package data_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	"github.com/mochyai/mochy/internal/usage/domain"
)

func testDebit(t *testing.T, db store.DB) {
	const channel = "metered"
	d := app.NewDebit(usagedata.Bind)
	var total atomic.Int64
	take := func(amount int64) error {
		return db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			n, err := d.In(ctx, tx, "debit", channel, amount)
			if err != nil {
				return err
			}
			tx.OnCommit(func() { total.Add(n) })
			return nil
		})
	}
	must(t, "absent", take(50))
	if b := balance(t, db, "debit", channel, 35); b != 35 || total.Load() != 0 {
		t.Fatal("debit consumed the initial grant", b, total.Load())
	}
	if err := take(-1); !errors.Is(err, domain.ErrInvalidDebit) {
		t.Fatal(err)
	}
	abort := errors.New("rollback")
	err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		n, err := d.In(ctx, tx, "debit", channel, 12)
		if err != nil || n != 12 {
			t.Fatalf("partial debit: %d, %v", n, err)
		}
		return abort
	})
	if !errors.Is(err, abort) || balance(t, db, "debit", channel, 0) != 35 {
		t.Fatal("debit escaped rollback", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := take(10); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if total.Load() != 35 || balance(t, db, "debit", channel, 0) != 0 {
		t.Fatal("concurrent deduction", total.Load())
	}
	must(t, "usage", db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		return usagedata.Bind(tx).Balances().Charge(ctx, "debit", channel, 2)
	}))
	must(t, "overdrawn", take(1))
	if total.Load() != 35 || balance(t, db, "debit", channel, 0) != 0 {
		t.Fatal("overdrawn balance did not settle at zero", total.Load())
	}
}
