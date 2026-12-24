package data_test

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
	"github.com/mochyai/mochy/internal/work/worktest"
)

// TestItemsContract runs the Items contract on both engines.
func TestItemsContract(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, db store.DB) {
		worktest.Run(t, func(_ *testing.T, env worktest.Env) worktest.Subject { return newSubject(db, env) })
	})
}

// subject is the store under worktest: the fx harness on the suite's
// clock and specs, with no hooks.
type subject struct{ f *fx }

func newSubject(db store.DB, env worktest.Env) subject {
	f := newFx(db)
	f.clock = env.Clock
	f.opts = workdata.Options{Kinds: env.Kinds}
	f.st = f.rebuild()
	return subject{f}
}

func (s subject) Items() app.Items { return s.f.st }

func (s subject) InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error) error {
	return s.f.db.InTx(ctx, fn)
}

func (s subject) Acquire(t *testing.T, id domain.ItemID, spec domain.KindSpec, who string) (app.AttemptInput, error) {
	return s.f.claim(t, id, spec, who)
}

func (s subject) Kill(t *testing.T, who string) { s.f.kill(t, who) }

func (s subject) Self() domain.HolderID { return s.f.self() }

func (subject) Wakes(context.Context) <-chan store.Hint { return nil }

// TestItemsContractDegraded runs the contract on the store behind the
// degraded Candidates: every invariant an inexact index keeps still holds,
// and what it gets wrong is made up by a wake.
func TestItemsContractDegraded(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, db store.DB) {
		worktest.Run(t, func(t *testing.T, env worktest.Env) worktest.Subject {
			return worktest.DegradeSubject(t, newSubject(db, env), db.Hints())
		})
	})
}
