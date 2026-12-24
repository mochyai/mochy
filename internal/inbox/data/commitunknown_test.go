package data_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// commitFault is one way the first COMMIT of a Tx can fail, and whether the
// caller of a standalone command is told so.
type commitFault struct {
	name string
	// scope puts the fault on the Txs run under ctx.
	scope func(f *storetest.CommitFault, ctx context.Context) context.Context
	// surfaced: an unfenced Tx whose COMMIT outcome is unknown is not
	// redone, so its caller gets ErrCommitUnknown and decides.
	surfaced bool
	// lost: the faulted COMMIT rolled back and nothing redid it.
	lost bool
}

var errUnknownCommit = fmt.Errorf("%w: connection lost at COMMIT", store.ErrCommitUnknown)

var commitFaults = []commitFault{
	{"redo after a rolled-back commit", func(f *storetest.CommitFault, ctx context.Context) context.Context { return f.Every(ctx) }, false, false},
	{"commit unknown, written", func(f *storetest.CommitFault, ctx context.Context) context.Context {
		return f.Once(ctx, errUnknownCommit, true, nil)
	}, true, false},
	{"commit unknown, lost", func(f *storetest.CommitFault, ctx context.Context) context.Context {
		return f.Once(ctx, errUnknownCommit, false, nil)
	}, true, true},
}

// listedRig is inbox over a store that also holds activity's list, the way a
// writer's Tx composes them: inbox publishes to the Tx's Listing, which
// folds into the list last.
type listedRig struct {
	t   *testing.T
	db  store.DB
	st  *inboxdata.Store
	act *activitydata.Store
}

func (g *listedRig) inTx(ctx context.Context, fn func(app.Repos) error) error {
	return g.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		l := actapp.Binder(g.act.Bind).Begin(tx)
		if err := fn(g.st.Bind(tx, app.Listed{List: l})); err != nil {
			return err
		}
		return l.Flush(ctx)
	})
}

func (g *listedRig) deps() app.Deps {
	return app.Deps{Tx: g.db, Bind: g.st.Bind, Activity: g.act.Bind}
}

// open lists branch b of tree as its owner's.
func (g *listedRig) open(owner kernel.OwnerID, tree kernel.TreeID, b kernel.BranchID) {
	g.t.Helper()
	err := g.db.InTx(g.t.Context(), func(ctx context.Context, tx store.Tx) error {
		return actapp.NewApply().Do(ctx, g.act.Bind(tx), []actdomain.Fact{
			actdomain.BranchForked{Branch: b, Owner: owner, Tree: tree, Origin: actdomain.OriginUser, At: t0}})
	})
	if err != nil {
		g.t.Fatal(err)
	}
}

// inboxList is what the inbox holds pending on b and what the list shows.
type inboxList struct {
	pending []domain.ItemID
	inputs  []actdomain.InputID
	version kernel.Seq
}

func (g *listedRig) state(owner kernel.OwnerID, tree kernel.TreeID, b kernel.BranchID) inboxList {
	g.t.Helper()
	ctx := g.t.Context()
	var s inboxList
	err := g.inTx(ctx, func(r app.Repos) error {
		vs, err := r.Items.Pending(ctx, b)
		for _, v := range vs {
			s.pending = append(s.pending, v.Item.ID())
		}
		return err
	})
	if err != nil {
		g.t.Fatal(err)
	}
	stamps, err := g.act.Stamps(ctx, owner)
	if err != nil {
		g.t.Fatal(err)
	}
	for _, st := range stamps {
		if st.Tree == tree {
			s.version = st.Version
		}
	}
	snap, err := g.act.All(ctx, owner)
	if err != nil {
		g.t.Fatal(err)
	}
	for _, tv := range snap.Trees {
		for _, it := range tv.Items {
			if it.Branch == b {
				s.inputs = it.PendingInputs
			}
		}
	}
	return s
}

// A COMMIT that fails, whether it rolled back or reports an unknown outcome
// while the writes landed, leaves the inbox entry and its mark in the list
// once and only once: one pending item, one pending input on the branch's
// list entry, one step of the tree's version. A standalone command tells its
// caller the outcome is unknown, and the retry, which carries the same
// idempotency key, finds what landed.
func TestWritesSurviveCommitUnknown(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	migs := []store.Migrations{inboxdata.Migrations(), activitydata.Migrations()}
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		for i, cf := range commitFaults {
			t.Run(cf.name, func(t *testing.T) {
				g := &listedRig{t: t, db: db, st: inboxdata.New(db), act: activitydata.New(db)}
				owner, tree, b := kernel.OwnerID(fmt.Sprintf("o%d", i)), kernel.TreeID(fmt.Sprintf("t%d", i)), kernel.BranchID(fmt.Sprintf("b%d", i))
				g.open(owner, tree, b)
				in := turn(string(owner), string(b), "k1")
				id := domain.ItemIDFor(owner, in.Key)
				before := g.state(owner, tree, b)
				failed := f.Failed()

				var inserted bool
				enqueue := func(ctx context.Context) error {
					return g.inTx(ctx, func(r app.Repos) (err error) {
						_, inserted, err = app.EnqueueIn(ctx, r, t0, in)
						return err
					})
				}
				err := enqueue(cf.scope(f, t.Context()))
				if cf.surfaced != errors.Is(err, store.ErrCommitUnknown) || (!cf.surfaced && err != nil) {
					t.Fatalf("enqueue: err = %v, surfaced %v", err, cf.surfaced)
				}
				if f.Failed() == failed {
					t.Fatal("no COMMIT was faulted")
				}
				if cf.surfaced {
					if err := enqueue(t.Context()); err != nil {
						t.Fatalf("enqueue again: %v", err)
					}
					if inserted != cf.lost {
						t.Fatalf("the retry inserted = %v, want %v: it finds the item when the first COMMIT landed", inserted, cf.lost)
					}
				}
				after := g.state(owner, tree, b)
				if !slices.Equal(after.pending, []domain.ItemID{id}) || !slices.Equal(after.inputs, []actdomain.InputID{actdomain.InputID(id)}) ||
					after.version != before.version+1 {
					t.Fatalf("after the enqueue: %+v, want the one item, its mark and one version step from %+v", after, before)
				}

				// The standalone withdraw, faulted the same way.
				before, failed = after, f.Failed()
				withdraw := func(ctx context.Context) error {
					return app.NewWithdrawItem(g.deps()).Do(ctx, kernel.Principal{Owner: owner}, id)
				}
				err = withdraw(cf.scope(f, t.Context()))
				if cf.surfaced != errors.Is(err, store.ErrCommitUnknown) || (!cf.surfaced && err != nil) {
					t.Fatalf("withdraw: err = %v, surfaced %v", err, cf.surfaced)
				}
				if f.Failed() == failed {
					t.Fatal("no COMMIT was faulted")
				}
				if cf.surfaced {
					if err := withdraw(t.Context()); err != nil {
						t.Fatalf("withdraw again: %v", err)
					}
				}
				after = g.state(owner, tree, b)
				if len(after.pending) != 0 || len(after.inputs) != 0 || after.version != before.version+1 {
					t.Fatalf("after the withdraw: %+v, want nothing pending and one version step from %+v", after, before)
				}
			})
		}
	}, matrix.Fault(f))
}
