package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/store"
)

// deleteTries bounds DeleteBranch: a fork racing the delete reruns it,
// and so does a run admitted after its roots were read (errRootsMoved).
const deleteTries = 3

// errRootsMoved: the delete's Tx found a run root it did not lock first.
var errRootsMoved = errors.New("run: a run was admitted while the branch was deleted")

// Transactor opens a use case's own Tx; store.DB is one.
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error
}

// DeleteDeps are what DeleteBranch opens its Tx with and writes through.
type DeleteDeps struct {
	Tx             Transactor
	Runs           RunStore
	Bind           Binder
	Conversation   *convapp.Service
	Inbox          inboxapp.Binder
	Exec           *execapp.Service
	Agent          agentapp.Binder
	Activity       actapp.Binder
	Models         *modelapp.Router
	FileRefs       *filesapp.RefService
	EnvLifecycle   *envapp.Lifecycle
	BranchesPurged []OnBranchesPurged
	Clock          kernel.Clock
}

// DeleteBranch is the delete of a branch with its executions, in one Tx
// (code:execution#81, code:conversation#44/#48): the conversation's soft
// delete with its leaf-rule climb, then, through the stop path's Deleted
// reason, every run writing a tombstoned branch with all its live
// executions (the parent parked there, its queued children, its
// background calls), and the tombstones' pending inbox items withdrawn.
// A sibling branch keeps running; the last branch takes the whole tree.
// The cancel is no user stop: no queued input elsewhere is withdrawn and
// nothing is woken. Nothing on a tombstone notifies anyone when it ends
// later (the background completion, RunEnd). Each holder stops through
// its process's StopWatch once the Tx commits (D-r4-2); a holder's append
// after the delete is refused as the branch is deleted. The branch's
// channel chain stays like its other rows; PurgeDeleted drops it with the
// branch.
type DeleteBranch struct{ d DeleteDeps }

func NewDeleteBranch(d DeleteDeps) DeleteBranch { return DeleteBranch{d: d} }

// Deleted is what a DeleteBranch took: the conversation's deletion and the
// executions it moved to stopping.
type Deleted struct {
	convapp.Deletion
	Cancelled []kernel.ExecID
}

// Do deletes b for owner (trusted internal entry, including hidden branches
// such as temporary maintenance cleanup). Errors are the conversation's: an
// unknown or deleted b is convdomain.ErrBranchNotFound, another owner's
// convdomain.ErrForbidden, and on either nothing is cancelled.
func (u DeleteBranch) Do(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (Deleted, error) {
	return u.do(ctx, owner, b, false)
}

// DoVisible deletes a publicly visible branch for owner. Unknown, already
// deleted, or hidden branches return convdomain.ErrBranchNotFound without
// modifying or cancelling them.
func (u DeleteBranch) DoVisible(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (Deleted, error) {
	return u.do(ctx, owner, b, true)
}

func (u DeleteBranch) do(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID, visibleOnly bool) (Deleted, error) {
	at := u.d.Clock.Now()
	var out Deleted
	var err error
	for range deleteTries {
		var prelocked []kernel.ExecID
		if prelocked, err = u.liveRoots(ctx, owner, b); err != nil {
			return Deleted{}, err
		}
		err = u.d.Tx.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			l := u.d.Activity.Begin(tx)
			var err error
			if out, err = u.deleteIn(ctx, l, owner, b, at, prelocked, visibleOnly); err != nil {
				return err
			}
			return l.Flush(ctx)
		})
		if !errors.Is(err, convapp.ErrForkRace) && !errors.Is(err, errRootsMoved) {
			break
		}
	}
	if err != nil {
		return Deleted{}, err
	}
	if u.d.EnvLifecycle != nil {
		if out.TreeDeleted {
			if rerr := u.d.EnvLifecycle.ReclaimEphemeralForTree(ctx, owner, out.Tree); rerr != nil {
				slog.WarnContext(ctx, "run: reclaim ephemeral worlds after tree delete",
					"owner", owner, "tree", out.Tree, "err", rerr)
			}
		} else if len(out.Branches) > 0 {
			if rerr := u.d.EnvLifecycle.ReclaimEphemeralForBranches(ctx, owner, out.Branches); rerr != nil {
				slog.WarnContext(ctx, "run: reclaim ephemeral worlds after branch delete",
					"owner", owner, "branches", len(out.Branches), "err", rerr)
			}
		}
	}
	return out, nil
}

func (u DeleteBranch) deleteIn(ctx context.Context, l *actapp.Listing, owner kernel.OwnerID, b kernel.BranchID, at time.Time, prelocked []kernel.ExecID, visibleOnly bool) (Deleted, error) {
	tx := l.Tx()
	// The roots read before the Tx are locked first (D-r4-7); one found
	// later in the Tx was admitted meanwhile, and the delete reruns.
	locked := make(map[kernel.ExecID]bool, len(prelocked))
	for _, id := range prelocked {
		locked[id] = true
	}
	es := u.d.Exec.Unit(tx)
	if err := u.d.Exec.LockRoots(ctx, es, prelocked...); err != nil {
		return Deleted{}, err
	}
	conv := u.d.Conversation.Bind(tx, convapp.Listed{List: l, Clock: u.d.Clock})
	runs := u.d.Bind(tx)
	site, err := convapp.LockDeleteIn(ctx, conv, owner, b)
	if err != nil {
		return Deleted{}, err
	}
	if visibleOnly {
		visible, err := l.BranchVisible(ctx, owner, b)
		if err != nil {
			return Deleted{}, err
		}
		if !visible {
			return Deleted{}, convdomain.ErrBranchNotFound
		}
	}
	running, err := activeOf(ctx, runs, site.Branches())
	if err != nil {
		return Deleted{}, err
	}
	del, err := convapp.DeleteBranchIn(ctx, conv, site, running, at)
	if err != nil {
		return Deleted{}, err
	}
	gone := del.Branches
	if del.TreeDeleted {
		if gone, err = treeBranches(ctx, conv, del.Tree); err != nil {
			return Deleted{}, err
		}
	}
	inbox := u.d.Inbox(tx, inboxapp.Listed{List: l})
	for _, x := range gone {
		if _, err := inboxapp.WithdrawBranchIn(ctx, inbox, x); err != nil {
			return Deleted{}, err
		}
	}
	// A deleted tree's inbox rows go with it, delegates' included (the
	// old inbox.forget-branches tail, now in the deleting Tx).
	if del.TreeDeleted {
		if err := inboxapp.ForgetBranches(ctx, inbox, gone); err != nil {
			return Deleted{}, err
		}
	}
	if u.d.Agent != nil {
		agentRepos := u.d.Agent(tx)
		if err := agentapp.PurgeBranchSelections(agentRepos, owner, gone); err != nil {
			return Deleted{}, err
		}
		if del.TreeDeleted {
			if err := agentapp.PurgeTreeDrafts(agentRepos, del.Tree); err != nil {
				return Deleted{}, err
			}
		}
	}
	roots, err := u.d.Exec.LiveBranchRunsIn(ctx, es, owner, gone)
	if err != nil {
		return Deleted{}, err
	}
	for _, id := range roots {
		if !locked[id] {
			return Deleted{}, errRootsMoved
		}
	}
	cancelled, err := u.d.Exec.CancelDeletedIn(ctx, es, owner, roots)
	if err != nil {
		return Deleted{}, err
	}
	return Deleted{Deletion: del, Cancelled: cancelled}, nil
}

// treeBranches lists every branch of tree, delegates included.
func treeBranches(ctx context.Context, conv convapp.Repos, tree kernel.TreeID) ([]kernel.BranchID, error) {
	m, _, err := conv.Branches().Map(ctx, tree)
	if err != nil {
		return nil, err
	}
	out := make([]kernel.BranchID, 0, len(m.Rows))
	for x := range m.Rows {
		out = append(out, x)
	}
	slices.Sort(out)
	return out, nil
}

// liveRoots reads, before the Tx, every run execution on b's tree that has not
// ended or still keeps a live descendant, so LockRoots locks their lineage
// roots before any conversation write. A run admitted after this read is
// caught by LiveBranchRunsIn inside the Tx. An unknown branch reads none; the
// Tx reports it.
func (u DeleteBranch) liveRoots(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) ([]kernel.ExecID, error) {
	var m convdomain.TreeMap
	err := u.d.Conversation.View(ctx, func(ctx context.Context, r convapp.Reads) error {
		v, err := r.Branches().WriteView(ctx, b)
		if err != nil || v.Owner != owner {
			return err
		}
		m, _, err = r.Branches().Map(ctx, v.Tree)
		return err
	})
	if errors.Is(err, convdomain.ErrBranchDeleted) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	bs := make([]kernel.BranchID, 0, len(m.Rows))
	for x := range m.Rows {
		bs = append(bs, x)
	}
	slices.Sort(bs)
	return u.d.Exec.LiveBranchRuns(ctx, owner, bs)
}

// activeOf is which of bs have a run that has not ended, read in the
// Tx's run store.
func activeOf(ctx context.Context, runs RunRepos, bs []kernel.BranchID) (map[kernel.BranchID]bool, error) {
	out := map[kernel.BranchID]bool{}
	for _, x := range bs {
		r, err := runs.Active(ctx, x)
		if err != nil {
			return nil, err
		}
		if r != nil {
			out[x] = true
		}
	}
	return out, nil
}

// PurgeDeleted is the purge of deleted branches past their retention, so
// a recoverable delete does not keep its rows for good. Each round is one Tx: conversation's PurgeDeletedIn cuts and
// drops what is due, and the branches it dropped lose their inbox items
// and questions, their executions and their channel chains in the same Tx,
// so no row of a dropped branch outlives it elsewhere. Usage stays:
// balances and usage history read it.
type PurgeDeleted struct{ d DeleteDeps }

func NewPurgeDeleted(d DeleteDeps) PurgeDeleted { return PurgeDeleted{d: d} }

// Pass runs rounds until one finds nothing due, or ctx ends.
func (u PurgeDeleted) Pass(ctx context.Context) error {
	for {
		more, err := u.round(ctx)
		if err != nil || !more {
			return err
		}
	}
}

func (u PurgeDeleted) round(ctx context.Context) (bool, error) {
	now := u.d.Clock.Now()
	var p convapp.Purged
	err := u.d.Tx.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		p = convapp.Purged{}
		l := u.d.Activity.Begin(tx)
		var err error
		if p, err = convapp.PurgeDeletedIn(ctx, u.d.Conversation.Bind(tx, convapp.Listed{List: l, Clock: u.d.Clock}), now); err != nil {
			return err
		}
		if u.d.FileRefs != nil {
			if err := u.purgeFileRefs(ctx, tx, p); err != nil {
				return err
			}
		}
		if u.d.Agent != nil && len(p.DroppedTrees) > 0 {
			agentRepos := u.d.Agent(tx)
			trees := make([]kernel.TreeID, 0, len(p.DroppedTrees))
			for tree := range p.DroppedTrees {
				trees = append(trees, tree)
			}
			slices.Sort(trees)
			for _, tree := range trees {
				if err := agentapp.PurgeTreeDrafts(agentRepos, tree); err != nil {
					return err
				}
			}
		}
		if len(p.Dropped) > 0 {
			if err := inboxapp.ForgetBranches(ctx, u.d.Inbox(tx, inboxapp.Listed{List: l}), p.Dropped); err != nil {
				return err
			}
			if _, err := u.d.Exec.PurgeBranchesIn(ctx, u.d.Exec.Unit(tx), p.Dropped); err != nil {
				return err
			}
			if err := u.d.Models.ForgetBranchesIn(ctx, tx, p.Dropped); err != nil {
				return err
			}
			if len(u.d.BranchesPurged) > 0 {
				byOwner := droppedBranchesByOwner(p)
				if len(byOwner) > 0 {
					for _, fn := range u.d.BranchesPurged {
						if err := fn(ctx, tx, byOwner); err != nil {
							return err
						}
					}
				}
			}
		}
		return l.Flush(ctx)
	})
	if err != nil {
		return false, err
	}
	if u.d.EnvLifecycle != nil {
		u.reclaimPurgedEnvironments(ctx, p)
	}
	return p.Progress(), nil
}

func droppedBranchesByOwner(p convapp.Purged) map[kernel.OwnerID][]kernel.BranchID {
	byOwner := map[kernel.OwnerID][]kernel.BranchID{}
	for _, b := range p.Dropped {
		if owner := p.DroppedOwners[b]; owner != "" {
			byOwner[owner] = append(byOwner[owner], b)
		}
	}
	return byOwner
}

func (u PurgeDeleted) reclaimPurgedEnvironments(ctx context.Context, p convapp.Purged) {
	if len(p.DroppedTrees) > 0 {
		trees := make([]kernel.TreeID, 0, len(p.DroppedTrees))
		for tree := range p.DroppedTrees {
			trees = append(trees, tree)
		}
		slices.Sort(trees)
		for _, tree := range trees {
			owner := p.DroppedTrees[tree]
			if owner == "" {
				continue
			}
			if err := u.d.EnvLifecycle.ReclaimEphemeralForTree(ctx, owner, tree); err != nil {
				slog.WarnContext(ctx, "run: reclaim ephemeral worlds after tree purge",
					"owner", owner, "tree", tree, "err", err)
			}
		}
	}
	byOwner := droppedBranchesByOwner(p)
	if len(byOwner) > 0 {
		owners := make([]kernel.OwnerID, 0, len(byOwner))
		for o := range byOwner {
			owners = append(owners, o)
		}
		slices.Sort(owners)
		for _, owner := range owners {
			if err := u.d.EnvLifecycle.ReclaimEphemeralForBranches(ctx, owner, byOwner[owner]); err != nil {
				slog.WarnContext(ctx, "run: reclaim ephemeral worlds after branch purge",
					"owner", owner, "branches", len(byOwner[owner]), "err", err)
			}
		}
	}
}

func (u PurgeDeleted) purgeFileRefs(ctx context.Context, tx store.Tx, p convapp.Purged) error {
	if len(p.Nodes) > 0 {
		targets := make([]filesapp.NodeRefTarget, 0, len(p.Nodes))
		for _, pn := range p.Nodes {
			if pn.Owner == "" || pn.NodeID == "" {
				continue
			}
			targets = append(targets, filesapp.NodeRefTarget{
				Owner:    pn.Owner,
				BranchID: pn.BranchID,
				NodeID:   pn.NodeID,
			})
		}
		if err := u.d.FileRefs.RemoveNodeRefsInTx(ctx, tx, targets); err != nil {
			return err
		}
	}
	if len(p.Dropped) > 0 {
		byOwner := droppedBranchesByOwner(p)
		if err := u.d.FileRefs.RemoveBranchRefsInTx(ctx, tx, byOwner); err != nil {
			return err
		}
	}
	if len(p.DroppedTrees) > 0 {
		treesByOwner := map[kernel.OwnerID][]kernel.TreeID{}
		for tree, owner := range p.DroppedTrees {
			if owner != "" && tree != "" {
				treesByOwner[owner] = append(treesByOwner[owner], tree)
			}
		}
		for owner := range treesByOwner {
			slices.Sort(treesByOwner[owner])
		}
		if err := u.d.FileRefs.RemoveTreeSessionFoldersInTx(ctx, tx, treesByOwner); err != nil {
			return err
		}
	}
	return nil
}
