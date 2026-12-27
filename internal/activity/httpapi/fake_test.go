package httpapi_test

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// mem is an in-memory Transactor, Binder and ListView: one owner's rows,
// receipts and tree versions, no CAS and no rollback. txs counts InTx
// calls.
type mem struct {
	entries  map[kernel.BranchID]domain.Entry
	receipts map[kernel.BranchID]domain.ReadReceipt
	versions map[kernel.TreeID]kernel.Seq
	txs      int
}

func newMem() *mem {
	return &mem{entries: map[kernel.BranchID]domain.Entry{}, receipts: map[kernel.BranchID]domain.ReadReceipt{},
		versions: map[kernel.TreeID]kernel.Seq{}}
}

type memTx struct{ store.TxSeal }

func (memTx) OnCommit(func())       {}
func (memTx) Done() <-chan struct{} { return nil }

func (m *mem) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	m.txs++
	return fn(ctx, memTx{})
}

func (m *mem) Bind(store.Tx) app.Repos {
	return app.Repos{Entries: memEntries{m}, Receipts: memReceipts{m}, Trees: memTrees{m}, Publisher: memPub{}}
}

func (m *mem) project(fs ...domain.Fact) {
	defer func(n int) { m.txs = n }(m.txs)
	if err := m.InTx(context.Background(), func(ctx context.Context, tx store.Tx) error {
		return app.NewApply().Do(ctx, m.Bind(tx), fs)
	}); err != nil {
		panic(err)
	}
}

type memEntries struct{ m *mem }

func (e memEntries) Get(_ context.Context, b kernel.BranchID) (domain.Entry, bool, error) {
	en, ok := e.m.entries[b]
	return en, ok, nil
}

func (e memEntries) ListByTree(_ context.Context, t kernel.TreeID) ([]domain.Entry, error) {
	var out []domain.Entry
	for _, b := range slices.Sorted(maps.Keys(e.m.entries)) {
		if en := e.m.entries[b]; en.Tree == t {
			out = append(out, en)
		}
	}
	return out, nil
}

func (e memEntries) Put(_ context.Context, en domain.Entry) error {
	e.m.entries[en.Branch] = en
	return nil
}

func (e memEntries) Remove(_ context.Context, _ kernel.OwnerID, b kernel.BranchID) error {
	delete(e.m.entries, b)
	return nil
}

type memReceipts struct{ m *mem }

func (r memReceipts) Get(_ context.Context, o kernel.OwnerID, b kernel.BranchID) (domain.ReadReceipt, app.Rev, error) {
	rc, ok := r.m.receipts[b]
	if !ok {
		return domain.NewReadReceipt(o, b), 0, nil
	}
	return rc, 1, nil
}

func (r memReceipts) Save(_ context.Context, rc domain.ReadReceipt, _ app.Rev) error {
	r.m.receipts[rc.Branch()] = rc
	return nil
}

type memTrees struct{ m *mem }

func (t memTrees) Bump(_ context.Context, _ kernel.OwnerID, tr kernel.TreeID) (kernel.Seq, error) {
	t.m.versions[tr]++
	return t.m.versions[tr], nil
}

func (t memTrees) Lock(_ context.Context, _ kernel.OwnerID, tr kernel.TreeID) (bool, error) {
	_, ok := t.m.versions[tr]
	return ok, nil
}

func (t memTrees) LockForFold(ctx context.Context, o kernel.OwnerID, tr kernel.TreeID, _ bool) (bool, error) {
	return t.Lock(ctx, o, tr)
}

func (t memTrees) CommitFold(ctx context.Context, o kernel.OwnerID, tr kernel.TreeID, cs []domain.Change, drop bool) error {
	er := memEntries(t)
	for _, c := range cs {
		if c.Removed {
			if err := er.Remove(ctx, o, c.Entry.Branch); err != nil {
				return err
			}
		} else {
			if err := er.Put(ctx, c.Entry); err != nil {
				return err
			}
		}
	}
	if drop {
		return t.Drop(ctx, o, tr)
	}
	_, err := t.Bump(ctx, o, tr)
	return err
}

func (t memTrees) Drop(_ context.Context, _ kernel.OwnerID, tr kernel.TreeID) error {
	delete(t.m.versions, tr)
	return nil
}

type memPub struct{}

func (memPub) Changed(context.Context, kernel.OwnerID, kernel.TreeID) error { return nil }

func (m *mem) items(o kernel.OwnerID, t kernel.TreeID) []domain.ListItem {
	var out []domain.ListItem
	for _, b := range slices.Sorted(maps.Keys(m.entries)) {
		e := m.entries[b]
		if e.Owner == o && e.Listed && (t == "" || e.Tree == t) {
			rc, ok := m.receipts[b]
			if !ok {
				rc = domain.NewReadReceipt(o, b)
			}
			out = append(out, domain.NewListItem(e, rc))
		}
	}
	return out
}

func (m *mem) All(_ context.Context, o kernel.OwnerID) (domain.Snapshot, error) {
	var s domain.Snapshot
	for _, t := range slices.Sorted(maps.Keys(m.versions)) {
		if items := m.items(o, t); len(items) > 0 {
			s.Trees = append(s.Trees, domain.TreeView{Tree: t, Version: m.versions[t], Items: items})
		}
	}
	return s, nil
}

func (m *mem) Page(_ context.Context, o kernel.OwnerID, after *domain.TreeCursor, limit int) (domain.Snapshot, error) {
	if limit <= 0 {
		return domain.Snapshot{}, nil
	}
	type keyed struct {
		v domain.TreeView
		k domain.TreeCursor
	}
	var all []keyed
	for _, t := range slices.Sorted(maps.Keys(m.versions)) {
		items := m.items(o, t)
		if len(items) == 0 {
			continue
		}
		v := domain.TreeView{Tree: t, Version: m.versions[t], Items: items}
		tk := treeKeyOf(v)
		if after != nil && compareTreeCursors(tk, *after) <= 0 {
			continue
		}
		all = append(all, keyed{v: v, k: tk})
	}
	slices.SortFunc(all, func(a, b keyed) int { return compareTreeCursors(a.k, b.k) })
	var next *domain.TreeCursor
	if len(all) > limit {
		c := all[limit-1].k
		next = &c
		all = all[:limit]
	}
	out := make([]domain.TreeView, len(all))
	for i, a := range all {
		out[i] = a.v
	}
	return domain.Snapshot{Trees: out, NextCursor: next}, nil
}

func treeKeyOf(v domain.TreeView) domain.TreeCursor {
	k := domain.TreeCursor{Tree: v.Tree}
	for i, it := range v.Items {
		if it.Pinned {
			k.Pinned = true
		}
		at := it.LastActivityAt.UTC()
		if i == 0 || at.After(k.LastActivityAt) {
			k.LastActivityAt = at
		}
	}
	return k
}

func compareTreeCursors(a, b domain.TreeCursor) int {
	if a.Pinned != b.Pinned {
		if a.Pinned {
			return -1
		}
		return 1
	}
	if !a.LastActivityAt.Equal(b.LastActivityAt) {
		if a.LastActivityAt.After(b.LastActivityAt) {
			return -1
		}
		return 1
	}
	return cmp.Compare(b.Tree, a.Tree)
}

func (m *mem) Trees(_ context.Context, o kernel.OwnerID, ts []kernel.TreeID) ([]domain.TreeView, error) {
	var out []domain.TreeView
	for _, t := range ts {
		v, ok := m.versions[t]
		if !ok {
			continue
		}
		items := m.items(o, t)
		if len(items) == 0 {
			continue
		}
		out = append(out, domain.TreeView{Tree: t, Version: v, Items: items})
	}
	return out, nil
}

func (m *mem) Stamps(context.Context, kernel.OwnerID) ([]domain.TreeStamp, error) { return nil, nil }

func (m *mem) Search(_ context.Context, o kernel.OwnerID, q string, limit int) ([]domain.ListItem, error) {
	lq := strings.ToLower(q)
	items := slices.DeleteFunc(m.items(o, ""), func(it domain.ListItem) bool {
		prevMatch := slices.ContainsFunc(it.PreviousTitles, func(pt string) bool {
			return strings.Contains(strings.ToLower(pt), lq)
		})
		return !strings.Contains(strings.ToLower(it.Title), lq) &&
			!strings.Contains(strings.ToLower(it.Preview.Text), lq) &&
			!strings.Contains(strings.ToLower(it.LineTitle), lq) &&
			!prevMatch
	})
	slices.SortFunc(items, domain.CompareItems)
	return items[:min(limit, len(items))], nil
}
