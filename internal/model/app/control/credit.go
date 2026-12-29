package control

import (
	"context"
	"iter"

	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usage "github.com/mochyai/mochy/internal/usage/domain"
)

// MeteredChannels is the read-only part of the deployment catalog needed
// for credits. Callers cannot resolve channel credentials through it.
type MeteredChannels iter.Seq2[string, int64]

func (channels MeteredChannels) Grant(id string) (int64, bool) {
	if channels == nil {
		return 0, false
	}
	for key, grant := range channels {
		if key == id {
			return grant, true
		}
	}
	return 0, false
}

// ManualCredit derives the initial grant from the deployment, never the caller.
type ManualCredit struct {
	DB          store.DB
	Channels    MeteredChannels
	BalanceKeys map[string]string
	Ledger      *usageapp.Credit
}

func (c ManualCredit) Apply(ctx context.Context, in usage.CreditSpec) (usageapp.CreditResult, error) {
	grant, ok := c.Channels.Grant(in.ChannelID)
	if !ok {
		return usageapp.CreditResult{}, domain.ErrNoBalance
	}
	if target := c.BalanceKeys[in.ChannelID]; target != "" {
		in.ChannelID = target
	}
	in.Grant = grant
	var result usageapp.CreditResult
	err := c.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		out, err := c.Ledger.In(ctx, tx, in)
		if err != nil {
			return err
		}
		tx.OnCommit(func() { result = out })
		return nil
	})
	return result, err
}
