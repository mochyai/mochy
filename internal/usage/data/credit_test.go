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

func testCredit(t *testing.T, db store.DB) {
	credit := app.NewCredit(usagedata.Bind, wire(db).clock)
	var applied atomic.Int32
	add := func(in domain.CreditSpec) error {
		return db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			out, err := credit.In(ctx, tx, in)
			if out.Applied {
				tx.OnCommit(func() { applied.Add(1) })
			}
			return err
		})
	}
	spec := domain.CreditSpec{ID: "first", Owner: "credit", ChannelID: "metered", Amount: 10, Grant: 7}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := add(spec); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if applied.Load() != 1 || balance(t, db, "credit", "metered", 100) != 17 {
		t.Fatal("duplicate credit or wrong grant")
	}
	spec.Amount++
	if err := add(spec); !errors.Is(err, domain.ErrCreditConflict) {
		t.Fatal(err)
	}
	spec.ID = "next"
	spec.Grant = 0
	spec.Amount = domain.MaxBalanceMicro
	if err := add(spec); !errors.Is(err, domain.ErrBalanceOverflow) {
		t.Fatal(err)
	}
	spec.Amount = 3
	if err := add(spec); err != nil || balance(t, db, "credit", "metered", 0) != 20 {
		t.Fatal(err)
	}
	overdrawn := domain.CreditSpec{ID: "overdraft", Owner: "overdraft", ChannelID: "metered", Amount: domain.MaxBalanceMicro + 1}
	if err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		b := usagedata.Bind(tx).Balances()
		if _, err := b.Admit(ctx, overdrawn.Owner, overdrawn.ChannelID, 0); err != nil {
			return err
		}
		return b.Charge(ctx, overdrawn.Owner, overdrawn.ChannelID, 1)
	}); err != nil {
		t.Fatal(err)
	}
	if err := add(overdrawn); !errors.Is(err, domain.ErrBalanceOverflow) {
		t.Fatalf("an overdraft cannot raise the per-credit limit: %v", err)
	}
	spec.ID = "limit"
	spec.Grant = 21
	spec.Amount = domain.MaxBalanceMicro - 20
	if err := add(spec); err != nil || balance(t, db, "credit", "metered", 0) != domain.MaxBalanceMicro {
		t.Fatalf("existing balance must ignore changed grant: %v", err)
	}
	spec.ID, spec.Owner = "new-limit", "new-owner"
	if err := add(spec); !errors.Is(err, domain.ErrBalanceOverflow) {
		t.Fatalf("first credit must include the grant: %v", err)
	}
	spec.Grant--
	if err := add(spec); err != nil || balance(t, db, "new-owner", "metered", 0) != domain.MaxBalanceMicro {
		t.Fatalf("failed credit must leave receipt reusable: %v", err)
	}
}
