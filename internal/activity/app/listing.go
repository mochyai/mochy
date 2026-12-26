package app

import (
	"context"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Listing collects the list changes of one writer Tx, in the order the
// writers made them, and folds them into the list as the Tx's last step
// (D-r3-14, D-r1-4): the tree version rows are the Tx's last locks and
// each tree is folded once however many writers touched it. The use case
// that opens the Tx calls Begin, hands the Listing to every writer it
// calls (through their Bind) and calls Flush last. Writers add changes
// already in activity's terms.
type Listing struct {
	tx      store.Tx
	bind    Binder
	changes []domain.Fact
	origins map[kernel.BranchID]domain.Origin
	// routes are the entries BranchVisible read, so Flush does not read
	// them again.
	routes map[kernel.BranchID]route
}

// Begin starts the Listing of tx.
func (b Binder) Begin(tx store.Tx) *Listing { return &Listing{tx: tx, bind: b} }

// Tx is the writer Tx the Listing folds into.
func (l *Listing) Tx() store.Tx { return l.tx }

// TagBranchOrigin overrides the Origin of any BranchForked fact added for b
// in this Tx (for example, marking a hidden root branch so the projector
// writes zero rows for it).
func (l *Listing) TagBranchOrigin(b kernel.BranchID, origin domain.Origin) {
	if l.origins == nil {
		l.origins = map[kernel.BranchID]domain.Origin{}
	}
	l.origins[b] = origin
}

// Add records changes, after those added before.
func (l *Listing) Add(changes ...domain.Fact) {
	if len(l.origins) == 0 {
		l.changes = append(l.changes, changes...)
		return
	}
	for _, f := range changes {
		if bf, ok := f.(domain.BranchForked); ok {
			if origin, tagged := l.origins[bf.Branch]; tagged {
				bf.Origin = origin
				f = bf
			}
		}
		l.changes = append(l.changes, f)
	}
}

// NoteRoute records a routing hint (branch -> owner, tree) for a caller that
// already holds those identifiers in memory, avoiding an extra activity_entries
// lookup in Flush. Empty identifiers are ignored, and Flush still checks
// entry existence against the tree's rows before applying changes.
func (l *Listing) NoteRoute(b kernel.BranchID, owner kernel.OwnerID, tree kernel.TreeID) {
	if l == nil || b == "" || owner == "" || tree == "" {
		return
	}
	if l.routes == nil {
		l.routes = map[kernel.BranchID]route{}
	}
	l.routes[b] = route{tree: tree, owner: owner}
}

// BranchVisible reports whether branch b has an activity entry owned by owner
// in this Tx (a hidden branch has none). When l has no binder (bare tests),
// every branch is treated as visible.
func (l *Listing) BranchVisible(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (bool, error) {
	if l == nil || l.bind == nil {
		return true, nil
	}
	e, found, err := l.bind(l.tx).Entries.Get(ctx, b)
	if err != nil || !found {
		return false, err
	}
	if l.routes == nil {
		l.routes = map[kernel.BranchID]route{}
	}
	l.routes[b] = route{tree: e.Tree, owner: e.Owner}
	return e.Owner == owner, nil
}

// InspectLine reads branch b's line-title target within l's transaction. When l
// has no binder (bare unit tests), it reports false.
func (l *Listing) InspectLine(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (domain.LineTitleTarget, bool, error) {
	if l == nil || l.bind == nil {
		return domain.LineTitleTarget{}, false, nil
	}
	return inspectLine(ctx, l.bind(l.tx), owner, b)
}

// Flush folds the changes added so far; a Tx that changed nothing in the
// list touches no activity row.
func (l *Listing) Flush(ctx context.Context) error {
	if len(l.changes) == 0 {
		return nil
	}
	in := l.changes
	l.changes = nil
	a := NewApply()
	a.known = l.routes
	return a.Do(ctx, l.bind(l.tx), in)
}
