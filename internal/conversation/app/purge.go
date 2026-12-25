package app

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// Bounds of one purge Tx: up to PurgeTrees trees and PurgeEntries log
// entries, so a Tx stays well inside store MaxTxDuration however long a
// deleted conversation was.
const (
	PurgeTrees   = 16
	PurgeEntries = 1000
)

// Purged is what one PurgeDeletedIn did. Dropped are the branches whose
// rows went; DroppedTrees are the trees dropped with their owner; Nodes are
// the exact conversation nodes deleted by Cut so callers can clean up file
// references accurately even on partial trims and budget cuts.
type Purged struct {
	Dropped       []kernel.BranchID
	DroppedOwners map[kernel.BranchID]kernel.OwnerID
	DroppedTrees  map[kernel.TreeID]kernel.OwnerID
	Nodes         []PurgedNode
	Entries       int
	Trees         int
	Times         int
	Snapshots     int
}

// Progress reports whether the round changed anything; a round that did
// not finds nothing due.
func (p Purged) Progress() bool {
	return len(p.Dropped) > 0 || p.Entries > 0 || p.Trees > 0 || p.Times > 0 || p.Snapshots > 0
}

// PurgeDeletedIn is one round of the deleted-branch purge in r's Tx: for
// each tree with a branch due at now, by domain.PlanPurge,
// it cuts logs from the top and drops a branch once its log is empty,
// spending at most PurgeEntries entries. A tree whose plan the budget cut
// short keeps its schedule and is due again in the next round; one whose
// plan finished gets its new schedule.
func PurgeDeletedIn(ctx context.Context, r Repos, now time.Time) (Purged, error) {
	var out Purged
	due, err := r.Purges().Due(ctx, now, PurgeTrees)
	if err != nil {
		return out, err
	}
	slices.SortFunc(due, func(a, b DueTree) int { return cmp.Compare(a.Tree, b.Tree) })
	budget := PurgeEntries
	snapSet := map[string]struct{}{}
	for _, d := range due {
		if budget <= 0 {
			break
		}
		// Acquire the tree row lock (the same lock LockDeleteIn takes) before
		// reading the tree map so concurrent DeleteBranchIn and PurgeDeletedIn
		// serialize cleanly and see each other's committed changes.
		exists, deleted, err := r.Purges().LockTree(ctx, d.Tree)
		if err != nil {
			return out, err
		}
		if !exists {
			continue
		}
		m, _, err := r.Branches().Map(ctx, d.Tree)
		if err != nil {
			return out, err
		}
		plan := domain.PlanPurge(m, deleted, now)
		done, err := purgeTree(ctx, r, d.Owner, plan, &budget, &out, snapSet)
		if err != nil {
			return out, err
		}
		if !done {
			break
		}
		if plan.DropTree {
			if err := r.Purges().DropTree(ctx, plan.Tree); err != nil {
				return out, err
			}
			if out.DroppedTrees == nil {
				out.DroppedTrees = map[kernel.TreeID]kernel.OwnerID{}
			}
			out.DroppedTrees[plan.Tree] = d.Owner
			out.Trees++
		}
		if err := r.Purges().Schedule(ctx, plan.Times); err != nil {
			return out, err
		}
		out.Times += len(plan.Times)
	}
	if len(snapSet) > 0 {
		n, err := r.Purges().PurgeUnusedSnapshots(ctx, sortedHashSet(snapSet), now.Add(-domain.Retention))
		if err != nil {
			return out, err
		}
		out.Snapshots = n
	}
	return out, nil
}

// purgeTree runs plan's steps within budget, dropping each branch whose
// log it emptied; done is false when the budget ran out first.
func purgeTree(ctx context.Context, r Repos, owner kernel.OwnerID, plan domain.PurgePlan, budget *int, out *Purged, snapSet map[string]struct{}) (bool, error) {
	var drop []kernel.BranchID
	done := true
	for _, s := range plan.Steps {
		cut, head, nodes, snaps, err := r.Purges().Cut(ctx, s.Branch, s.Keep, *budget)
		if err != nil {
			return false, err
		}
		*budget -= cut
		out.Entries += cut
		if len(nodes) > 0 {
			out.Nodes = append(out.Nodes, nodes...)
		}
		for _, h := range snaps {
			snapSet[h] = struct{}{}
		}
		if head > s.Keep {
			done = false
			break
		}
		if s.Drop {
			drop = append(drop, s.Branch)
			if out.DroppedOwners == nil {
				out.DroppedOwners = map[kernel.BranchID]kernel.OwnerID{}
			}
			out.DroppedOwners[s.Branch] = owner
		}
	}
	if err := r.Purges().Drop(ctx, plan.Tree, drop); err != nil {
		return false, err
	}
	out.Dropped = append(out.Dropped, drop...)
	return done, nil
}
