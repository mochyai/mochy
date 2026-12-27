package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// ResolveLeaf is the branch-open entry: the branch to open for b by the
// msg/wire leaf rule (domain.TreeMap.ResolveLeaf). A tree id, an unknown
// or deleted branch is ErrBranchNotFound; another owner's branch is
// ErrTreeNotFound.
type ResolveLeaf struct{ branches BranchRepo }

func NewResolveLeaf(b BranchRepo) ResolveLeaf { return ResolveLeaf{branches: b} }

// Do resolves b with running the branches a run is writing (nil: none).
// The caller reads running before the snapshot b's map is read in; a
// branch outside b's tree in it changes nothing.
func (u ResolveLeaf) Do(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID, running map[kernel.BranchID]bool) (kernel.BranchID, error) {
	m, err := ownedMap(ctx, u.branches, owner, b)
	if errors.Is(err, domain.ErrBranchDeleted) {
		return "", domain.ErrBranchNotFound
	}
	if err != nil {
		return "", err
	}
	return m.ResolveLeaf(b, func(x kernel.BranchID) bool { return running[x] })
}

// ReadBranchRows reads one branch's whole visible path with sibling
// options and context start (domain.BranchHistory): the bodies of the
// path's prefixes and the tree's node index, never a sibling's body (old
// GetSessionMessages over the chain, GetMessageBranches without bodies). A
// deleted or unknown branch is ErrBranchDeleted.
type ReadBranchRows struct{ branches BranchRepo }

func NewReadBranchRows(b BranchRepo) ReadBranchRows { return ReadBranchRows{branches: b} }

func (u ReadBranchRows) Do(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (domain.History, error) {
	m, err := ownedMap(ctx, u.branches, owner, b)
	if err != nil {
		return domain.History{}, err
	}
	p, err := m.Path(b)
	if err != nil {
		return domain.History{}, err
	}
	logs := make(map[kernel.BranchID][]domain.LogEntry, len(p))
	for _, pr := range p {
		if logs[pr.Branch], err = u.branches.ReadLog(ctx, pr.Branch, 1, pr.UpTo); err != nil {
			return domain.History{}, err
		}
	}
	idx, err := u.branches.NodeIndex(ctx, m.Tree)
	if err != nil {
		return domain.History{}, err
	}
	return domain.BranchHistory(m, logs, idx, b)
}

// ReadTreeRows reads every live branch's visible messages of an owner's
// tree in one call (domain.LiveTree.TreeRows).
type ReadTreeRows struct {
	trees    TreeRepo
	branches BranchRepo
}

func NewReadTreeRows(t TreeRepo, b BranchRepo) ReadTreeRows {
	return ReadTreeRows{trees: t, branches: b}
}

func (u ReadTreeRows) Do(ctx context.Context, owner kernel.OwnerID, tree kernel.TreeID) ([]domain.Row, error) {
	t, err := u.trees.Get(ctx, tree)
	if err != nil {
		return nil, err
	}
	if err := t.Authorize(owner); err != nil {
		return nil, err
	}
	if t.Deleted() {
		return nil, domain.ErrTreeDeleted
	}
	m, _, err := u.branches.Map(ctx, tree)
	if err != nil {
		return nil, err
	}
	return treeRows(ctx, u.branches, m)
}

// ReadBranchTreeRows is ReadTreeRows of the tree owner's branch b is in,
// the old route addressing a tree by one of its branches. Owner is
// authorized on b alone: deleting a tree tombstones every branch of it
// first. A deleted or unknown branch is ErrBranchDeleted, another owner's
// ErrTreeNotFound.
type ReadBranchTreeRows struct{ branches BranchRepo }

func NewReadBranchTreeRows(b BranchRepo) ReadBranchTreeRows { return ReadBranchTreeRows{branches: b} }

func (u ReadBranchTreeRows) Do(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) ([]domain.Row, error) {
	m, err := ownedMap(ctx, u.branches, owner, b)
	if err != nil {
		return nil, err
	}
	return treeRows(ctx, u.branches, m)
}

// ReadTreeMapRows returns an owner's TreeMap and every live user branch's
// visible messages in one snapshot, resolving id as either a tree id or one
// of its branch ids. Missing, deleted, or foreign branch fallbacks normalize
// to ErrTreeNotFound; a deleted tree returns ErrTreeDeleted.
type ReadTreeMapRows struct {
	trees    TreeRepo
	branches BranchRepo
}

func NewReadTreeMapRows(t TreeRepo, b BranchRepo) ReadTreeMapRows {
	return ReadTreeMapRows{trees: t, branches: b}
}

func (u ReadTreeMapRows) Do(ctx context.Context, owner kernel.OwnerID, id kernel.TreeID) (domain.TreeMap, []domain.Row, error) {
	t, err := u.trees.Get(ctx, id)
	if err == nil {
		if err := t.Authorize(owner); err != nil {
			return domain.TreeMap{}, nil, err
		}
		if t.Deleted() {
			return domain.TreeMap{}, nil, domain.ErrTreeDeleted
		}
		m, _, err := u.branches.Map(ctx, t.ID())
		if err != nil {
			return domain.TreeMap{}, nil, err
		}
		rows, err := treeRows(ctx, u.branches, m)
		return m, rows, err
	}
	if !errors.Is(err, domain.ErrTreeNotFound) {
		return domain.TreeMap{}, nil, err
	}
	m, err := ownedMap(ctx, u.branches, owner, kernel.BranchID(id))
	if err != nil {
		if errors.Is(err, domain.ErrBranchNotFound) || errors.Is(err, domain.ErrBranchDeleted) {
			return domain.TreeMap{}, nil, domain.ErrTreeNotFound
		}
		return domain.TreeMap{}, nil, err
	}
	rows, err := treeRows(ctx, u.branches, m)
	return m, rows, err
}

// treeRows reads only what the live user paths show: each branch of the
// live cover up to its covered seq, so a deleted tail, or a delegate
// branch no live user branch forks from, costs no read.
func treeRows(ctx context.Context, br BranchRepo, m domain.TreeMap) ([]domain.Row, error) {
	tree, err := m.LiveTree()
	if err != nil {
		return nil, err
	}
	logs := make(map[kernel.BranchID][]domain.LogEntry)
	for b, upTo := range tree.Cover() {
		if logs[b], err = br.ReadLog(ctx, b, 1, upTo); err != nil {
			return nil, err
		}
	}
	return tree.TreeRows(logs)
}

// ownedMap reads the map of b's tree after authorizing owner on b.
func ownedMap(ctx context.Context, br BranchRepo, owner kernel.OwnerID, b kernel.BranchID) (domain.TreeMap, error) {
	v, err := br.WriteView(ctx, b)
	if err != nil {
		return domain.TreeMap{}, err
	}
	if err := v.Authorize(owner); err != nil {
		return domain.TreeMap{}, err
	}
	if v.Deleted {
		return domain.TreeMap{}, domain.ErrBranchDeleted
	}
	m, _, err := br.Map(ctx, v.Tree)
	return m, err
}
