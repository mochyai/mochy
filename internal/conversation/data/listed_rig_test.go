package data_test

import (
	"context"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// withActivity are the migrations of conversation and of the list it writes
// to in the same Tx.
func withActivity() []store.Migrations {
	return []store.Migrations{conversationdata.Migrations(), activitydata.Migrations()}
}

// listedRig is conversation over a store that also holds activity's list,
// the way a writer's Tx composes them: conversation publishes to the Tx's
// Listing, which folds into the list as the Tx's last step.
type listedRig struct {
	*fixture
	act   *activitydata.Store
	clock kernel.Clock
}

func newListedRig(db store.DB, id string) *listedRig {
	return &listedRig{fixture: newFixture(db, id), act: activitydata.New(db), clock: logicalclock.New(t0)}
}

// inTx runs fn in one Tx under ctx, as a writer does.
func (g *listedRig) inTx(ctx context.Context, fn func(app.Repos) error, opts ...store.TxOption) error {
	return g.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		l := actapp.Binder(g.act.Bind).Begin(tx)
		if err := fn(g.st.Bind(tx, app.Listed{List: l, Clock: g.clock})); err != nil {
			return err
		}
		return l.Flush(ctx)
	}, opts...)
}

// deps are the standalone commands' Deps over the store and the list.
func (g *listedRig) deps() app.Deps {
	return app.Deps{Tx: g.db, Bind: g.st.Bind, Activity: g.act.Bind, Clock: g.clock}
}

// open makes root the root of tree, listed as the writer's Tx lists it.
func (g *listedRig) open(t *testing.T, tree kernel.TreeID, root kernel.BranchID) {
	t.Helper()
	err := g.inTx(t.Context(), func(r app.Repos) error {
		return app.NewOpenRoot().Do(t.Context(), r, "owner", tree, root, t0)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// convState is what a branch holds in conversation and in the list.
type convState struct {
	head    kernel.Seq
	nodes   int
	title   string
	version kernel.Seq // of the branch's tree in the list
	listed  bool
	preview string
}

// appendedOnce: s is before plus one landed append of the first user turn
// text, which also titles and previews the branch.
func (s convState) appendedOnce(before convState, text string) bool {
	return s.head == before.head+1 && s.nodes == 1 && s.title == text && s.version == before.version+1 &&
		s.listed && s.preview == text
}

func (g *listedRig) state(t *testing.T, tree kernel.TreeID, b kernel.BranchID) convState {
	t.Helper()
	return g.stateOf(t, "owner", tree, b)
}

// stateOf is state for a branch of owner.
func (g *listedRig) stateOf(t *testing.T, owner kernel.OwnerID, tree kernel.TreeID, b kernel.BranchID) convState {
	t.Helper()
	ctx := t.Context()
	v := g.fold(t, b)
	s := convState{head: v.Head, nodes: len(v.Entries)}
	g.do(t, func(r app.Repos) error {
		m, err := r.Metas().Get(ctx, b)
		if err == nil && m.Title() != nil {
			s.title = m.Title().Text
		}
		return err
	})
	stamps, err := g.act.Stamps(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range stamps {
		if st.Tree == tree {
			s.version = st.Version
		}
	}
	snap, err := g.act.All(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, tv := range snap.Trees {
		for _, it := range tv.Items {
			if it.Branch == b {
				s.listed, s.preview = true, it.Preview.Text
			}
		}
	}
	return s
}
