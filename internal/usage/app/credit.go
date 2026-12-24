package app

import (
	"context"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

type CreditResult struct {
	Balance int64 `json:"balance_micro"`
	Applied bool  `json:"applied"`
}
type Credit struct {
	bind  Binder
	clock kernel.Clock
}

func NewCredit(b Binder, c kernel.Clock) *Credit { return &Credit{b, c} }

// In records a receipt and changes the balance together. The caller must
// roll back its transaction on error, including a balance overflow.
func (c *Credit) In(ctx context.Context, tx store.Tx, in domain.CreditSpec) (CreditResult, error) {
	if _, err := kernel.ParseID[kernel.OwnerID](string(in.Owner)); err != nil || in.ChannelID == "" || in.Grant < 0 || in.Amount <= 0 {
		return CreditResult{}, domain.ErrInvalidCredit
	}
	if strings.TrimSpace(string(in.ID)) == "" || len(in.ID) > domain.MaxCreditIDLen || strings.ContainsRune(string(in.ID), 0) || strings.ContainsRune(in.Reason, 0) {
		return CreditResult{}, domain.ErrInvalidCredit
	}
	return c.bind(tx).Balances().Credit(ctx, in, c.clock.Now())
}
