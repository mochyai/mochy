package app

import (
	"context"
	"slices"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// Apply folds the changes a writer made into the list, as the last step
// of the writer's own Tx: r is bound to that Tx, so the list changes
// exactly when the write commits (D-r1-1). It opens no Tx, does no I/O and
// does not retry; an error fails the whole write (D-int-40).
type Apply struct {
	known map[kernel.BranchID]route
}

// route is where a branch's activity entry lives: its tree and owner, both
// fixed for the life of the entry.
type route struct {
	tree  kernel.TreeID
	owner kernel.OwnerID
}

func NewApply() *Apply { return &Apply{} }

// Do groups changes by tree, keeping their order within a tree, and folds
// each tree once, in tree id order so writers of several trees lock them
// alike: the tree's lock, one read of its rows, one fold, a write of the
// rows that changed only, then one Bump of its version (a Drop when the
// tree went) and one Changed Hint. A change whose branch has no row
// changes nothing.
func (a *Apply) Do(ctx context.Context, r Repos, changes []domain.Fact) error {
	byTree := map[kernel.TreeID][]domain.Fact{}
	owners := map[kernel.TreeID]kernel.OwnerID{}
	var order []kernel.TreeID
	trees := map[kernel.BranchID]kernel.TreeID{}
	for _, f := range changes {
		t, o, ok, err := treeOf(ctx, r, trees, a.known, f)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if _, seen := byTree[t]; !seen {
			order = append(order, t)
		}
		if o != "" {
			owners[t] = o
		}
		byTree[t] = append(byTree[t], f)
	}
	slices.Sort(order)
	for _, t := range order {
		if err := foldTree(ctx, r, owners[t], t, byTree[t]); err != nil {
			return err
		}
	}
	return nil
}

func foldTree(ctx context.Context, r Repos, o kernel.OwnerID, t kernel.TreeID, facts []domain.Fact) error {
	hadTree, err := r.Trees.Lock(ctx, o, t)
	if err != nil {
		return err
	}
	rows, err := r.Entries.ListByTree(ctx, t)
	if err != nil {
		return err
	}
	cs := domain.FoldAll(rows, facts)
	gone := treeGone(facts) && (len(cs) > 0 || hadTree)
	if len(cs) == 0 && !gone && !tasksChanged(facts) {
		return nil
	}
	if err := applyChanges(ctx, r.Entries, o, cs); err != nil {
		return err
	}
	if gone {
		err = r.Trees.Drop(ctx, o, t)
	} else {
		_, err = r.Trees.Bump(ctx, o, t)
	}
	if err != nil {
		return err
	}
	return r.Publisher.Changed(ctx, o, t)
}

func applyChanges(ctx context.Context, repo EntryRepo, o kernel.OwnerID, cs []domain.Change) error {
	if batch, ok := repo.(interface {
		PutMany(ctx context.Context, es []domain.Entry) error
		RemoveMany(ctx context.Context, o kernel.OwnerID, bs []kernel.BranchID) error
	}); ok && len(cs) > 1 {
		var (
			removes []kernel.BranchID
			puts    []domain.Entry
		)
		for _, c := range cs {
			if c.Removed {
				removes = append(removes, c.Entry.Branch)
			} else {
				puts = append(puts, c.Entry)
			}
		}
		if len(removes) > 0 {
			if err := batch.RemoveMany(ctx, o, removes); err != nil {
				return err
			}
		}
		if len(puts) > 0 {
			if err := batch.PutMany(ctx, puts); err != nil {
				return err
			}
		}
		return nil
	}
	for _, c := range cs {
		var err error
		if c.Removed {
			err = repo.Remove(ctx, o, c.Entry.Branch)
		} else {
			err = repo.Put(ctx, c.Entry)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// treeGone reports a TreeDeleted among facts, so a tree whose rows are all
// gone already still drops its version row.
func treeGone(facts []domain.Fact) bool {
	for _, f := range facts {
		if _, ok := f.(domain.TreeDeleted); ok {
			return true
		}
	}
	return false
}

// tasksChanged reports a TaskChanged among facts: the version moves
// though no row changed.
func tasksChanged(facts []domain.Fact) bool {
	for _, f := range facts {
		if _, ok := f.(domain.TaskChanged); ok {
			return true
		}
	}
	return false
}

// treeOf is the tree f folds into and its owner: the fact's own tree for
// TreeDeleted and BranchForked, else the tree of its routed branch, from a
// fork earlier in the batch (owner left to that fork) or the branch's row.
// trees caches the lookups; known holds routes a writer read already.
func treeOf(ctx context.Context, r Repos, trees map[kernel.BranchID]kernel.TreeID, known map[kernel.BranchID]route, f domain.Fact) (kernel.TreeID, kernel.OwnerID, bool, error) {
	switch f := f.(type) {
	case domain.TreeDeleted:
		return f.Tree, f.Owner, true, nil
	case domain.BranchForked:
		if f.Origin == domain.OriginHidden {
			return "", "", false, nil
		}
		trees[f.Branch] = f.Tree
		return f.Tree, f.Owner, true, nil
	}
	b := domain.RouteFact(f)
	if t, ok := trees[b]; ok {
		return t, "", true, nil
	}
	if k, ok := known[b]; ok {
		trees[b] = k.tree
		return k.tree, k.owner, true, nil
	}
	e, found, err := r.Entries.Get(ctx, b)
	if err != nil || !found {
		return "", "", false, err
	}
	trees[b] = e.Tree
	return e.Tree, e.Owner, true, nil
}
