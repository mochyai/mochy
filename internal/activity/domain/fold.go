package domain

import (
	"maps"
	"slices"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Change is one row a fold wrote: an upsert, or a removal.
type Change struct {
	Entry   Entry
	Removed bool
}

// Fold folds f into the Entries of its tree; see FoldAll.
func Fold(rows []Entry, f Fact) []Change { return FoldAll(rows, []Fact{f}) }

// FoldAll folds facts, in order, into the Entries of one tree (every row
// of the tree, listed or not, in any order) and returns the rows that
// changed, by branch: each routed Entry and every Entry whose Listed
// flipped or whose line changed. Listed and the lines are recomputed over
// the whole tree after the last fact with the leaf rule of msg/wire, the
// one rule the list, the map and deletion share (code:conversation#12-14);
// TitleSet also runs relist first so line grouping reads current Listed
// flags when a branch was forked or updated earlier in the same batch. A
// fact whose branch has no row, other than BranchForked, changes nothing
// (D-act-12).
func FoldAll(rows []Entry, facts []Fact) []Change {
	tree := make(map[kernel.BranchID]Entry, len(rows))
	for _, r := range rows {
		tree[r.Branch] = r
	}
	touched := map[kernel.BranchID]bool{}
	removed := map[kernel.BranchID]Entry{}
	for _, f := range facts {
		foldOne(tree, touched, removed, f)
	}
	relist(tree, touched)
	regroup(tree, touched)
	var out []Change
	for _, b := range slices.Sorted(maps.Keys(removed)) {
		out = append(out, Change{Entry: removed[b], Removed: true})
	}
	for _, b := range slices.Sorted(maps.Keys(touched)) {
		out = append(out, Change{Entry: tree[b]})
	}
	return out
}

func foldOne(tree map[kernel.BranchID]Entry, touched map[kernel.BranchID]bool, removed map[kernel.BranchID]Entry, f Fact) {
	switch f := f.(type) {
	case TreeDeleted:
		for b, e := range tree {
			removed[b] = e
			delete(tree, b)
			delete(touched, b)
		}
	case BranchDeleted:
		e, ok := tree[f.Branch]
		if !ok {
			return
		}
		removed[f.Branch] = e
		delete(tree, f.Branch)
		delete(touched, f.Branch)
	case BranchForked:
		if f.Origin == OriginHidden {
			return
		}
		if _, ok := tree[f.Branch]; ok {
			return
		}
		parent, ok := tree[f.Parent]
		tree[f.Branch] = forked(f, parent, ok)
		touched[f.Branch] = true
		delete(removed, f.Branch)
	case TitleSet:
		e, ok := tree[f.Branch]
		if !ok {
			return
		}
		relist(tree, touched)
		if applyLineTitle(tree, touched, f.Branch, f.Title, f.Source) {
			return
		}
		if e, ok = apply(e, f); ok {
			tree[f.Branch], touched[f.Branch] = e, true
		}
	default:
		b := RouteFact(f)
		e, ok := tree[b]
		if !ok {
			return
		}
		if e, ok = apply(e, f); ok {
			tree[b], touched[b] = e, true
		}
	}
}

// relist sets Listed on every row of the tree: a branch is listed while a
// run writes it, while it has pending user input no admitted run is about
// to deliver, or when it has messages and no other live branch grows from
// its tail. So an idle empty retry
// neither shows nor hides its parent, a running one shows and hides the
// tail it hangs on, and a branch still being written stays listed when
// another forks from its tail.
func relist(tree map[kernel.BranchID]Entry, touched map[kernel.BranchID]bool) {
	tips := make([]wire.BranchTip, 0, len(tree))
	for _, e := range tree {
		tips = append(tips, e.tip())
	}
	for b, e := range tree {
		t := e.tip()
		l := t.Running || (len(e.PendingInputs) > 0 && e.Starting == nil) || (t.Own() && wire.IsLeaf(tips, t))
		if l != e.Listed {
			e.Listed = l
			tree[b], touched[b] = e, true
		}
	}
}

func forked(f BranchForked, parent Entry, hasParent bool) Entry {
	at := f.At.UTC()
	e := Entry{Owner: f.Owner, Tree: f.Tree, Branch: f.Branch, Parent: f.Parent, Origin: f.Origin,
		Spawn: f.Spawn, ForkAt: f.ForkAt, ForkNo: f.AtNo, CreatedAt: at, LastActivityAt: at}
	if hasParent {
		e.Inherited = inherit(parent, f.AtNo)
		// A user fork is named after its tree; conversation copies the
		// title into the child's meta but publishes no TitleSet for it.
		e.Title, e.TitleSource = parent.Title, parent.TitleSource
	}
	if f.Spawn != nil {
		e.Title, e.TitleSource = f.Spawn.Task, ""
	}
	return e
}
