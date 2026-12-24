package data_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// reached waits for a hook of the test to signal. Production code that never
// reaches the hook would otherwise leave the test blocked until the package
// timeout; this fails it after testkit.Patience, as LockWaits.Await does.
func reached(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(testkit.Patience):
		t.Fatalf("%s was never reached", what)
	}
}

// grow opens root in tree and gives it one user node per name, returning
// their ids in order.
func (f *fixture) grow(t *testing.T, tree kernel.TreeID, root kernel.BranchID, names ...string) []kernel.NodeID {
	t.Helper()
	f.openRoot(t, tree, root)
	l := f.acquire(t, root)
	ids := make([]kernel.NodeID, len(names))
	es := make([]wire.Entry, len(names))
	for i, n := range names {
		ids[i] = f.node(n)
		es[i] = user(ids[i], n)
	}
	if _, err := f.append(root, 1, &l, es...); err != nil {
		t.Fatal(err)
	}
	f.release(t, l)
	return ids
}

// deleteIn locks and deletes b in r's Tx, as one attempt of a delete does;
// the site it planned on is returned with the deletion.
func deleteIn(ctx context.Context, r app.Repos, b kernel.BranchID, onRead func()) (app.DeleteSite, app.Deletion, error) {
	s, err := app.LockDeleteIn(ctx, r, "owner", b)
	if err != nil {
		return s, app.Deletion{}, err
	}
	if onRead != nil {
		onRead()
	}
	d, err := app.DeleteBranchIn(ctx, r, s, nil, t0)
	return s, d, err
}

// A delete plans on what it read: it reads every branch's child epoch,
// then tombstones. A fork that commits between the two moves the epoch of
// its parent, and the delete, which may be about to take the parent along,
// fails with ErrForkRace instead of deleting a branch that has a new child.
// The rerun plans on the map with the child in it. The reverse order, a
// delete that commits first, makes the fork fail with ErrBranchDeleted and
// leaves no trace of the child. Both need two connections, so PG only.
func TestForkDeleteInterleavePG(t *testing.T) {
	t.Parallel()
	var lw storetest.LockWaits
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("needs two concurrent transactions")
		}
		f := newFixture(db, "interleave")
		t.Run("fork commits between the delete's read and its tombstones", func(t *testing.T) { forkBetweenReadAndMark(t, f) })
		t.Run("delete commits before the fork takes the parent", func(t *testing.T) { deleteBeforeFork(t, f, &lw) })
	}, matrix.Wrap(lw.Wrap))
}

// climbTree is a tree in which deleting tail also takes main along: tail
// forks at main's last node, and side keeps the tree alive.
func (f *fixture) climbTree(t *testing.T, name string) (tree kernel.TreeID, main, tail, side kernel.BranchID, nodes []kernel.NodeID) {
	t.Helper()
	tree, main, tail, side = f.tree(name), f.branch(name+"-main"), f.branch(name+"-tail"), f.branch(name+"-side")
	nodes = f.grow(t, tree, main, name+"-u1", name+"-u2", name+"-u3")
	f.fork(t, main, nodes[2], tail)
	f.fork(t, main, nodes[0], side)
	for _, b := range []kernel.BranchID{tail, side} {
		l := f.acquire(t, b)
		if _, err := f.append(b, 1, &l, user(f.node(string(b)+"-n"), "x")); err != nil {
			t.Fatal(err)
		}
		f.release(t, l)
	}
	return tree, main, tail, side, nodes
}

func forkBetweenReadAndMark(t *testing.T, f *fixture) {
	ctx := t.Context()
	_, main, tail, _, nodes := f.climbTree(t, "race")
	kid := f.branch("race-kid")

	read, forked := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(forked) })
	t.Cleanup(free)
	signalRead := sync.OnceFunc(func() { close(read) })
	first := make(chan error, 1)
	go func() {
		first <- f.atomic().Do(ctx, func(r app.Repos) error {
			_, _, err := deleteIn(ctx, r, tail, func() {
				signalRead()
				<-forked
			})
			return err
		})
	}()
	reached(t, "the delete reading the tree", read)
	f.fork(t, main, nodes[2], kid)
	free()
	if err := <-first; !errors.Is(err, app.ErrForkRace) {
		t.Fatalf("delete that read before the fork: err = %v, want ErrForkRace", err)
	}
	f.do(t, func(r app.Repos) error {
		v, err := r.Branches().WriteView(ctx, tail)
		if err == nil && v.Deleted {
			t.Error("the failed delete left tail tombstoned")
		}
		return err
	})

	// The child grows from main's tail once it has a node of its own; an
	// empty idle one hangs on the tail and would go with it.
	l := f.acquire(t, kid)
	if _, err := f.append(kid, 1, &l, user(f.node("race-kid-n"), "x")); err != nil {
		t.Fatal(err)
	}
	f.release(t, l)

	var site app.DeleteSite
	var del app.Deletion
	f.do(t, func(r app.Repos) (err error) {
		site, del, err = deleteIn(ctx, r, tail, nil)
		return err
	})
	if !slices.Contains(site.Branches(), kid) {
		t.Fatalf("the rerun planned on %v, which lacks the new child %s", site.Branches(), kid)
	}
	// Without the child the delete climbs into main (the plan that failed);
	// with it, another branch grows from main's tail, so main stays.
	if !slices.Equal(del.Branches, []kernel.BranchID{tail}) {
		t.Fatalf("the rerun tombstoned %v, want only tail: the new child keeps main", del.Branches)
	}
	if v := f.fold(t, kid); len(v.Entries) != 4 {
		t.Fatalf("the new child reads %d nodes, want main's three and its own", len(v.Entries))
	}
}

func deleteBeforeFork(t *testing.T, f *fixture, lw *storetest.LockWaits) {
	ctx := t.Context()
	_, main, tail, _, nodes := f.climbTree(t, "late")
	kid := f.branch("late-kid")

	deleted, release := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	signalDeleted := sync.OnceFunc(func() { close(deleted) })
	first := make(chan error, 1)
	var del app.Deletion
	go func() {
		first <- f.atomic().Do(ctx, func(r app.Repos) (err error) {
			_, del, err = deleteIn(ctx, r, tail, nil)
			if err != nil {
				return err
			}
			signalDeleted()
			<-release
			return nil
		})
	}()
	reached(t, "the delete tombstoning", deleted)
	if !slices.Contains(del.Branches, main) {
		t.Fatalf("the delete tombstoned %v, want main taken along with tail", del.Branches)
	}
	second := make(chan error, 1)
	go func() {
		second <- f.atomic().Do(lw.Watch(ctx), func(r app.Repos) error {
			_, _, err := app.NewForkBranch().Do(ctx, r, app.ForkInput{Owner: "owner", Parent: main, At: nodes[1],
				Kind: wire.BranchUser, Child: kid, Run: "run", Time: t0})
			return err
		})
	}()
	lw.Await(t, 1)
	free()
	if err := <-first; err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := <-second; !errors.Is(err, domain.ErrBranchDeleted) {
		t.Fatalf("fork of a parent deleted meanwhile: err = %v, want ErrBranchDeleted", err)
	}
	f.do(t, func(r app.Repos) error {
		if _, err := r.Branches().WriteView(ctx, kid); !errors.Is(err, domain.ErrBranchDeleted) {
			t.Errorf("the refused child has a row: %v", err)
		}
		return nil
	})
	err := f.db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
		var n int
		if err := query.Of(rh).QueryRow("SELECT COUNT(*) FROM conv_log WHERE key = ?", string(kid)).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("the refused child left %d log entries (a genesis)", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
