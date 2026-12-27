package data_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// crossTree is a tree in which two deletes plan on the same two branches
// from opposite ends: deleting empty climbs into main (empty forks at
// main's tail, nothing else grows from it), and deleting main takes empty
// along (empty is idle, has no node and hangs above what side keeps). side
// keeps the tree alive.
func (f *fixture) crossTree(t *testing.T, name string) (main, empty, side kernel.BranchID) {
	t.Helper()
	tree := f.tree(name)
	main, empty, side = f.branch(name+"-main"), f.branch(name+"-empty"), f.branch(name+"-side")
	nodes := f.grow(t, tree, main, name+"-u1", name+"-u2", name+"-u3")
	f.fork(t, main, nodes[2], empty)
	f.fork(t, main, nodes[0], side)
	l := f.acquire(t, side)
	if _, err := f.append(side, 1, &l, user(f.node(name+"-s1"), "x")); err != nil {
		t.Fatal(err)
	}
	f.release(t, l)
	return main, empty, side
}

// deletedOf is whether each branch of bs is tombstoned.
func (f *fixture) deletedOf(t *testing.T, bs ...kernel.BranchID) map[kernel.BranchID]bool {
	t.Helper()
	out := map[kernel.BranchID]bool{}
	f.do(t, func(r app.Repos) error {
		for _, b := range bs {
			v, err := r.Branches().WriteView(t.Context(), b)
			if err != nil {
				return err
			}
			out[b] = v.Deleted
		}
		return nil
	})
	return out
}

// Two deletes of one tree, one of an idle empty branch (which climbs into
// its parent) and one of that parent (which takes the empty branch along),
// each hold their target's row and reach for the other's. Neither may wait
// on the other while holding what the other needs: PG would end the cycle
// only after its deadlock timeout and the store would redo the loser, a
// second per pair, which a burst of deletes runs out of its Tx deadline.
// The deletes of a tree take turns: the second waits for the first and then
// finds its tombstones, refused as a missing branch. Needs two connections,
// so PG only.
func TestCrossingDeletesOfOneTreeDoNotDeadlockPG(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	var lw storetest.LockWaits
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("needs two concurrent transactions")
		}
		ctx := t.Context()
		f := newFixture(db, "cross")
		main, empty, side := f.crossTree(t, "t")

		// The first delete stops with empty's row taken, before it plans, so
		// the second starts while the first has locked only its own target.
		locked, proceed := make(chan struct{}), make(chan struct{})
		free := sync.OnceFunc(func() { close(proceed) })
		t.Cleanup(free)
		signalLocked := sync.OnceFunc(func() { close(locked) })
		first := make(chan error, 1)
		go func() {
			first <- f.atomic().Do(ctx, func(r app.Repos) error {
				r = afterView{r, empty, func() {
					signalLocked()
					<-proceed
				}}
				_, _, err := deleteIn(ctx, r, empty, nil)
				return err
			})
		}()
		reached(t, "the first Tx taking its row", locked)
		second := make(chan error, 1)
		go func() {
			second <- f.atomic().Do(lw.Watch(ctx), func(r app.Repos) error {
				_, _, err := deleteIn(ctx, r, main, nil)
				return err
			})
		}()
		lw.Await(t, 1)
		free()

		if err := <-first; err != nil {
			t.Errorf("delete of empty: %v", err)
		}
		if err := <-second; !errors.Is(err, domain.ErrBranchNotFound) {
			t.Errorf("delete of main, which the first took along: err = %v, want ErrBranchNotFound", err)
		}
		if c := redos.Counts(); c.Total() != 0 {
			t.Errorf("a delete was redone: %+v, want none (a deadlock cycle between the two deletes)", c)
		}
		want := map[kernel.BranchID]bool{main: true, empty: true, side: false}
		for b, dead := range f.deletedOf(t, main, empty, side) {
			if dead != want[b] {
				t.Errorf("%s: deleted %v, want %v", b, dead, want[b])
			}
		}
	}, matrix.Wrap(redos.Wrap), matrix.Wrap(lw.Wrap))
}

// afterView is r with a hook that runs once the WriteView of branch b has
// returned, which in a write Tx holds b's row.
type afterView struct {
	app.Repos
	b    kernel.BranchID
	hook func()
}

func (r afterView) Branches() app.BranchRepo { return viewOfHook{r.Repos.Branches(), r.b, r.hook} }

type viewOfHook struct {
	app.BranchRepo
	b    kernel.BranchID
	hook func()
}

func (v viewOfHook) WriteView(ctx context.Context, b kernel.BranchID) (domain.WriteView, error) {
	got, err := v.BranchRepo.WriteView(ctx, b)
	if err == nil && b == v.b {
		v.hook()
	}
	return got, err
}

// A rename of main holds main's row and then writes its meta. A delete of
// tail takes main along, so it too writes main's row and its meta. The
// delete must take main's row before its meta, as the rename does, or each
// holds one and waits for the other. Here the rename stops with main's row
// taken, the delete runs up to main and waits, and the rename then goes on:
// both commit, the delete tombstones main as the rename left it, and
// nothing is redone. PG only.
func TestRenameDuringDeleteDoesNotDeadlockPG(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	var lw storetest.LockWaits
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("needs two concurrent transactions")
		}
		ctx := t.Context()
		f := newFixture(db, "rename")
		_, main, tail, _, _ := f.climbTree(t, "t")

		locked, proceed := make(chan struct{}), make(chan struct{})
		free := sync.OnceFunc(func() { close(proceed) })
		t.Cleanup(free)
		signalLocked := sync.OnceFunc(func() { close(locked) })
		d := f.deps(logicalclock.New(t0))
		bind := d.Bind
		d.Bind = func(tx store.Tx, sink app.FactSink) app.Repos {
			return afterView{bind(tx, sink), main, func() {
				signalLocked()
				<-proceed
			}}
		}
		title := domain.Title{Text: "renamed", Source: wire.TitleUser}
		renamed := make(chan error, 1)
		go func() { renamed <- app.NewSetTitle(d).Do(ctx, "owner", main, title) }()
		reached(t, "the first Tx taking its row", locked)
		deleted := make(chan error, 1)
		go func() {
			deleted <- f.atomic().Do(lw.Watch(ctx), func(r app.Repos) error {
				_, del, err := deleteIn(ctx, r, tail, nil)
				if err == nil && len(del.Branches) != 2 {
					err = errors.New("the delete of tail did not take main along")
				}
				return err
			})
		}()
		lw.Await(t, 1)
		free()

		if err := <-renamed; err != nil {
			t.Errorf("rename: %v", err)
		}
		if err := <-deleted; err != nil {
			t.Errorf("delete: %v", err)
		}
		if c := redos.Counts(); c.Total() != 0 {
			t.Errorf("a transaction was redone: %+v, want none (a deadlock cycle between rename and delete)", c)
		}
		f.do(t, func(r app.Repos) error {
			m, err := r.Metas().Get(ctx, main)
			if err != nil {
				return err
			}
			if !m.Deleted() || m.Title() == nil || *m.Title() != title {
				t.Errorf("main's meta: deleted %v, title %v, want deleted with the renamed title", m.Deleted(), m.Title())
			}
			return nil
		})
	}, matrix.Wrap(redos.Wrap), matrix.Wrap(lw.Wrap))
}
