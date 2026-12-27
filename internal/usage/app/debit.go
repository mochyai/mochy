package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

type Debit struct{ bind Binder }

func NewDebit(b Binder) *Debit { return &Debit{bind: b} }

// In deducts up to amount of positive available balance in the caller's
// transaction. The caller owns idempotency. A missing balance stays absent so
// first use can still grant it; a zero or already-overdrawn (negative) balance
// is left untouched so recorded overdraft debt stays explicit until paid down.
func (d *Debit) In(ctx context.Context, tx store.Tx, owner kernel.OwnerID, channel string, amount int64) (int64, error) {
	if _, err := kernel.ParseID[kernel.OwnerID](string(owner)); err != nil || channel == "" || amount < 0 {
		return 0, domain.ErrInvalidDebit
	}
	if amount == 0 {
		return 0, nil
	}
	b := d.bind(tx).Balances()
	available, err := b.Lock(ctx, owner, channel)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil || available <= 0 {
		return 0, err
	}
	delta := min(available, amount)
	if err := b.Charge(ctx, owner, channel, delta); err != nil {
		return 0, err
	}
	return delta, nil
}
