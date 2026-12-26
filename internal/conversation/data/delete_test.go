package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// testDeleteKeepsRows: a delete only marks (commits-2#50): the deleted
// child's row, log, node index and writer key stay, its holder's append is
// ErrBranchDeleted. Deleting the last user branch marks the tree, which
// reads then no longer see, keeps its rows and frees its import key.
// Deleting again is ErrBranchNotFound in the Tx and a success on the route.
func testDeleteKeepsRows(t *testing.T, f *fixture) {
	ctx := context.Background()
	tree, root, child := f.tree("t"), f.branch("r"), f.branch("c")
	f.openRoot(t, tree, root)
	lr := f.acquire(t, root)
	if _, err := f.append(root, 1, &lr, user(f.node("u1"), "a"), user(f.node("u2"), "b")); err != nil {
		t.Fatal(err)
	}
	f.fork(t, root, f.node("u1"), child)
	lc := f.acquire(t, child)
	if _, err := f.append(child, 1, &lc, user(f.node("c1"), "b")); err != nil {
		t.Fatal(err)
	}
	f.release(t, lr)
	var d app.Deletion
	f.do(t, func(r app.Repos) (err error) {
		s, err := app.LockDeleteIn(ctx, r, "owner", child)
		if err != nil {
			return err
		}
		d, err = app.DeleteBranchIn(ctx, r, s, nil, t0)
		return err
	})
	if len(d.Branches) != 1 || d.Branches[0] != child || d.TreeDeleted {
		t.Fatalf("deletion %+v: root forked below its tail must stay", d)
	}
	f.do(t, func(r app.Repos) error {
		v, err := r.Branches().WriteView(ctx, child)
		if err != nil || !v.Deleted {
			t.Errorf("WriteView of deleted child: %+v, %v", v, err)
		}
		if _, _, err := r.Branches().ForkPoint(ctx, f.node("c1")); err != nil {
			t.Errorf("node index of deleted child: %v", err)
		}
		if raw, err := r.Branches().ReadRange(ctx, child, 1, 10); err != nil || len(raw) != 2 {
			t.Errorf("log of deleted child: %d entries, %v", len(raw), err)
		}
		if m, err := r.Metas().Get(ctx, child); err != nil || !m.Deleted() {
			t.Errorf("meta of deleted child: %+v, %v", m, err)
		}
		return nil
	})
	if _, err := f.append(child, 2, &lc, user(f.node("c2"), "late")); !errors.Is(err, domain.ErrBranchDeleted) {
		t.Errorf("holder append after delete: %v", err)
	}
	if err := leaseErr(f, kernel.WriterKey(child)); err != nil {
		t.Errorf("writer key of deleted child: %v", err)
	}
	err := f.atomic().Do(ctx, func(r app.Repos) error {
		s, err := app.LockDeleteIn(ctx, r, "owner", child)
		if err != nil {
			return err
		}
		_, err = app.DeleteBranchIn(ctx, r, s, nil, t0)
		return err
	})
	if !errors.Is(err, domain.ErrBranchNotFound) {
		t.Errorf("delete again in a Tx: %v, want ErrBranchNotFound", err)
	}
	f.deleteBranch(t, root)
	f.do(t, func(r app.Repos) error {
		if _, err := r.Trees().Get(ctx, tree); !errors.Is(err, domain.ErrTreeNotFound) {
			t.Errorf("tree after its last branch: %v", err)
		}
		if raw, err := r.Branches().ReadRange(ctx, root, 1, 10); err != nil || len(raw) != 3 {
			t.Errorf("log of the deleted root: %d entries, %v", len(raw), err)
		}
		return nil
	})
	if at := f.deletedAt(t, tree); !at.Equal(t0) {
		t.Errorf("deleted_at = %v, want %v", at, t0)
	}
}

// deletedAt reads tree's deleted_at; zero when unset.
func (f *fixture) deletedAt(t *testing.T, tree kernel.TreeID) time.Time {
	t.Helper()
	var at *time.Time
	if err := f.db.Read(context.Background(), func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)

		return q.QueryRow("SELECT deleted_at FROM conv_trees WHERE id = ?", tree).Scan(&at)
	}); err != nil {
		t.Fatal(err)
	}
	if at == nil {
		return time.Time{}
	}
	return at.UTC()
}

func leaseErr(f *fixture, key string) error {
	return f.db.Read(context.Background(), func(_ context.Context, rh store.Snapshot) error {
		_, err := f.db.Leases().Get(rh, key)
		return err
	})
}

// testForkRace: MarkDeleted refuses when a fork moved child_epoch after it
// was read.
func testForkRace(t *testing.T, f *fixture) {
	tree, root, child := f.tree("t"), f.branch("r"), f.branch("c")
	f.openRoot(t, tree, root)
	lr := f.acquire(t, root)
	if _, err := f.append(root, 1, &lr, user(f.node("u1"), "a")); err != nil {
		t.Fatal(err)
	}
	var epochs map[kernel.BranchID]int64
	f.do(t, func(r app.Repos) (err error) {
		_, epochs, err = r.Branches().Map(context.Background(), tree)
		return err
	})
	f.fork(t, root, f.node("u1"), child)
	ctx := context.Background()
	for _, c := range []struct {
		name string
		fn   func(app.BranchRepo) error
		want error
	}{
		{"mark after fork", func(br app.BranchRepo) error { return br.MarkDeleted(ctx, root, epochs[root], t0) }, app.ErrForkRace},
		{"mark missing", func(br app.BranchRepo) error { return br.MarkDeleted(ctx, f.branch("none"), 0, t0) }, domain.ErrBranchDeleted},
		{"bump missing", func(br app.BranchRepo) error { return br.BumpChildEpoch(ctx, f.branch("none")) }, domain.ErrBranchDeleted},
	} {
		err := f.atomic().Do(ctx, func(r app.Repos) error { return c.fn(r.Branches()) })
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if v := f.fold(t, root); v.Head != 2 {
		t.Fatalf("root changed: head %d", v.Head)
	}
}

// testMetaCAS: meta writes CAS on the version; title and pin read back.
func testMetaCAS(t *testing.T, f *fixture) {
	root := f.branch("r")
	f.openRoot(t, f.tree("t"), root)
	ctx, clock := context.Background(), logicalclock.New(t0)
	if err := app.NewSetTitle(f.deps(logicalclock.New(t0))).Do(ctx, "owner", root, domain.Title{Text: "mine", Source: wire.TitleUser}); err != nil {
		t.Fatal(err)
	}
	if err := app.NewSetTitle(f.deps(logicalclock.New(t0))).Do(ctx, "owner", root, domain.Title{Text: "auto", Source: wire.TitleAuto}); err != nil {
		t.Fatal(err)
	}
	if err := app.NewSetPinned(f.deps(clock)).Do(ctx, "owner", root, true); err != nil {
		t.Fatal(err)
	}
	if err := app.NewSetTitle(f.deps(logicalclock.New(t0))).Do(ctx, "intruder", root, domain.Title{Text: "x", Source: wire.TitleUser}); !errors.Is(err, domain.ErrTreeNotFound) {
		t.Errorf("other owner: %v", err)
	}
	var m domain.BranchMeta
	f.do(t, func(r app.Repos) (err error) {
		m, err = r.Metas().Get(ctx, root)
		return err
	})
	s := m.Snapshot()
	if s.Title == nil || *s.Title != (domain.Title{Text: "mine", Source: wire.TitleUser}) || !s.Pinned ||
		!s.PinnedAt.Equal(t0) || s.Version != 2 {
		t.Fatalf("meta = %+v (title %+v)", s, s.Title)
	}
	stale := domain.RestoreMeta(domain.MetaSnapshot{Branch: root, Kind: wire.BranchUser, Version: 1})
	err := f.atomic().Do(ctx, func(r app.Repos) error { return r.Metas().Save(ctx, stale) })
	if !errors.Is(err, domain.ErrMetaVersionConflict) {
		t.Fatalf("stale save: %v", err)
	}
}

// testFacts: a writer's facts reach the sink its Tx was bound with, in
// order.
func testFacts(t *testing.T, f *fixture) {
	tree, root := f.tree("t"), f.branch("r")
	f.openRoot(t, tree, root)
	lease := f.acquire(t, root)
	if _, err := f.append(root, 1, &lease, user(f.node("u1"), "hello")); err != nil {
		t.Fatal(err)
	}
	got := f.rec.all()
	if len(got) != 3 {
		t.Fatalf("facts = %+v, want BranchForked, MessageCommitted and the auto TitleSet", got)
	}
	if ts, ok := got[2].(wire.TitleSet); !ok || ts.Source != wire.TitleAuto {
		t.Errorf("third fact = %+v", got[2])
	}
	if bf, ok := got[0].(wire.BranchForked); !ok || bf.Branch != root || bf.Tree != tree {
		t.Errorf("first fact = %+v", got[0])
	}
	if mc, ok := got[1].(wire.MessageCommitted); !ok || mc.From != 2 || mc.To != 2 || len(mc.Nodes) != 1 {
		t.Errorf("second fact = %+v", got[1])
	}
}

// testReadOnly: repositories of a read snapshot refuse writes.
func testReadOnly(t *testing.T, f *fixture) {
	tr := domain.NewTree(f.tree("t"), "owner", f.branch("r"), t0)
	err := f.st.View(context.Background(), func(ctx context.Context, r app.Reads) error {
		_, err := r.Trees().Insert(ctx, tr)
		return err
	})
	if err == nil {
		t.Fatal("insert through a read snapshot succeeded")
	}
}

// testViewNested: the ctx View hands fn carries the snapshot, so a read or
// Tx opened with it returns ErrNestedTx.
func testViewNested(t *testing.T, f *fixture) {
	err := f.st.View(context.Background(), func(ctx context.Context, _ app.Reads) error {
		read := f.db.Read(ctx, func(context.Context, store.Snapshot) error { return nil })
		tx := f.db.InTx(ctx, func(context.Context, store.Tx) error { return nil })
		if !errors.Is(read, store.ErrNestedTx) || !errors.Is(tx, store.ErrNestedTx) {
			t.Errorf("Read in View = %v, InTx in View = %v; want ErrNestedTx", read, tx)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
