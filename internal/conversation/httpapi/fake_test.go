package httpapi

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

// fake serves the repository methods these handlers reach. The embedded
// port interfaces are nil: a path calling any other method panics, which
// would mean a handler does more than its use case.
type fake struct {
	trees map[kernel.TreeID]domain.Tree
	views map[kernel.BranchID]domain.WriteView
	rows  []domain.MapRow
	metas map[kernel.BranchID]domain.MetaSnapshot
	logs  map[kernel.BranchID][]wire.RawEntry
	saves int
	// reads counts ReadRange calls, readRows the total entries returned, and
	// maxBatch the largest single ReadRange batch.
	reads, readRows, maxBatch int
}

func (f *fake) ReadBind(store.Snapshot) app.Reads { return repos{f} }

func (f *fake) View(ctx context.Context, fn func(ctx context.Context, r app.Reads) error) error {
	return fn(ctx, repos{f})
}

// fakeTx is the store.Tx InTx hands out.
type fakeTx struct{ store.TxSeal }

func (fakeTx) OnCommit(func())       {}
func (fakeTx) Done() <-chan struct{} { return nil }

func (f *fake) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	return fn(ctx, fakeTx{})
}

// deps opens every command Tx on f.
func (f *fake) deps(c kernel.Clock) app.Deps {
	return app.Deps{Tx: f, Bind: func(store.Tx, app.FactSink) app.Repos { return repos{f} }, Clock: c}
}

type repos struct{ f *fake }

func (r repos) Trees() app.TreeRepo         { return trees{f: r.f} }
func (r repos) Branches() app.BranchRepo    { return branches{f: r.f} }
func (r repos) Metas() app.MetaRepo         { return metas{f: r.f} }
func (r repos) Leases() app.WriterLeases    { return nil }
func (r repos) Imports() app.ImportRepo     { return nil }
func (r repos) Purges() app.PurgeRepo       { return nil }
func (r repos) Snapshots() app.SnapshotRepo { return nil }
func (r repos) Snapshot() store.Snapshot    { return nil }
func (r repos) Facts() app.FactSink         { return nil }

type trees struct {
	app.TreeRepo
	f *fake
}

func (r trees) Get(_ context.Context, id kernel.TreeID) (domain.Tree, error) {
	t, ok := r.f.trees[id]
	if !ok {
		return domain.Tree{}, domain.ErrTreeNotFound
	}
	return t, nil
}

type branches struct {
	app.BranchRepo
	f *fake
}

func (r branches) LockBranch(context.Context, kernel.BranchID) error { return nil }

func (r branches) WriteView(_ context.Context, b kernel.BranchID) (domain.WriteView, error) {
	v, ok := r.f.views[b]
	if !ok {
		return domain.WriteView{}, domain.ErrBranchDeleted
	}
	return v, nil
}

func (r branches) ReadView(ctx context.Context, b kernel.BranchID) (domain.WriteView, error) {
	return r.WriteView(ctx, b)
}

func (r branches) Map(_ context.Context, t kernel.TreeID) (domain.TreeMap, map[kernel.BranchID]int64, error) {
	return domain.NewTreeMap(t, r.f.rows), map[kernel.BranchID]int64{}, nil
}

func (r branches) ReadRange(_ context.Context, b kernel.BranchID, from, to kernel.Seq) ([]wire.RawEntry, error) {
	r.f.reads++
	es := r.f.logs[b]
	if from < 1 || int(to) > len(es) || to < from {
		return nil, nil
	}
	n := int(to - from + 1)
	r.f.readRows += n
	r.f.maxBatch = max(r.f.maxBatch, n)
	return es[from-1 : to], nil
}

func (r branches) ReadLog(_ context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error) {
	es := r.f.logs[b]
	if from < 1 || int(to) > len(es) || to < from {
		return nil, nil
	}
	out := make([]domain.LogEntry, 0, int(to-from+1))
	for s := from; s <= to; s++ {
		out = append(out, domain.LogEntry{Seq: s, Raw: es[s-1]})
	}
	return out, nil
}

func (r branches) NodeIndex(context.Context, kernel.TreeID) ([]domain.IndexNode, error) {
	return nil, nil
}

func (r branches) Point(context.Context, kernel.NodeID) (app.NodePoint, error) {
	return app.NodePoint{}, nil
}

func (r branches) ReadNodesByID(context.Context, []domain.PrefixRef, []kernel.NodeID) ([]domain.AncestorNode, error) {
	return nil, nil
}

type metas struct {
	app.MetaRepo
	f *fake
}

func (r metas) Get(_ context.Context, b kernel.BranchID) (domain.BranchMeta, error) {
	s, ok := r.f.metas[b]
	if !ok {
		return domain.BranchMeta{}, domain.ErrBranchDeleted
	}
	return domain.RestoreMeta(s), nil
}

func (r metas) Titles(_ context.Context, ids []kernel.BranchID) (map[kernel.BranchID]string, error) {
	out := make(map[kernel.BranchID]string, len(ids))
	for _, b := range ids {
		if s, ok := r.f.metas[b]; ok && s.Title != nil {
			out[b] = s.Title.Text
		}
	}
	return out, nil
}

func (r metas) Save(context.Context, domain.BranchMeta) error {
	r.f.saves++
	return nil
}

var t0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// newFake holds tree t of owner o: root r (head 1) and its user child c
// forked at r:1.
func newFake() *fake {
	root, child := kernel.BranchID("r"), kernel.BranchID("c")
	_, rv := domain.NewRootLog("o", "t", root)
	cv := rv
	cv.Branch, cv.Path = child, domain.Path{{Branch: root, UpTo: 1}, {Branch: child, UpTo: 1}}
	return &fake{
		trees: map[kernel.TreeID]domain.Tree{"t": domain.NewTree("t", "o", root, t0)},
		views: map[kernel.BranchID]domain.WriteView{root: rv, child: cv},
		rows: []domain.MapRow{
			{BranchRow: domain.BranchRow{Tree: "t", Branch: root, Kind: "user", CreatedAt: t0}, Head: 1},
			{BranchRow: domain.BranchRow{Tree: "t", Branch: child, Parent: root,
				ForkAt: domain.NodeRef{Branch: root, Seq: 1}, Kind: "user", CreatedAt: t0}, Head: 1},
		},
		metas: map[kernel.BranchID]domain.MetaSnapshot{
			root:  {Branch: root, Kind: "user", Title: &domain.Title{Text: "hello", Source: titleUser}},
			child: {Branch: child, Kind: "user"},
		},
	}
}
