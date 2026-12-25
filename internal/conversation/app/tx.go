package app

import (
	"context"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Transactor opens a standalone command's own Tx; store.DB is one.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error
}

// Binder returns the Repos of tx, publishing to facts; the data layer's
// Store.Bind is one.
type Binder func(tx store.Tx, facts FactSink) Repos

// Deps are what the standalone commands (title, pin, delete, import) open
// their own Tx with: each Tx binds conversation's Repos to it, publishes
// to the Tx's Listing and flushes the list last.
type Deps struct {
	Tx       Transactor
	Bind     Binder
	Activity actapp.Binder
	Clock    kernel.Clock
}

// inTx runs fn in one new Tx; it never retries.
func (d Deps) inTx(ctx context.Context, fn func(Repos) error) error {
	return d.inTxListing(ctx, func(r Repos, _ *actapp.Listing) error { return fn(r) })
}

// inTxListing runs fn in one new Tx with the Tx's activity Listing.
func (d Deps) inTxListing(ctx context.Context, fn func(Repos, *actapp.Listing) error) error {
	return d.Tx.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		l := d.Activity.Begin(tx)
		listed := Listed{List: l, Clock: d.Clock}
		if err := fn(d.Bind(tx, listed), l); err != nil {
			return err
		}
		return l.Flush(ctx)
	})
}
