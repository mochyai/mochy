package app

import (
	"context"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// recordStarted lists r's start. Hidden runs stay out of activity_entries and
// skip projection.
func (s Stores) recordStarted(ctx context.Context, l *actapp.Listing, r domain.Record) {
	if RecordProps(ctx, nil, r).Hidden {
		return
	}
	l.NoteRoute(r.Branch, r.Owner, r.Tree)
	l.Add(startedFact(r, s.Clock.Now()))
}

// recordEnded lists r's end with outcome o. Hidden runs live on hidden
// temporary branches and skip activity projection. Branch waking is handled
// separately by wakeIfPending after any cross-branch locks are taken.
func (s Stores) recordEnded(ctx context.Context, l *actapp.Listing, r domain.Record, o execdomain.Outcome, stop *wire.RunStop) {
	if RecordProps(ctx, nil, r).Hidden {
		return
	}
	l.NoteRoute(r.Branch, r.Owner, r.Tree)
	l.Add(endedFact(r, o, stop))
}

// hasPendingInbox reports whether r.Branch has at least one pending inbox
// item (Turn or TaskNotice). The caller must hold conv_branches(r.Branch)
// FOR UPDATE (via closeBranch) so concurrent queueInput calls serialize
// strictly before or after this check.
func (s Stores) hasPendingInbox(ctx context.Context, l *actapp.Listing, r domain.Record) (bool, error) {
	if RecordProps(ctx, nil, r).Hidden {
		return false, nil
	}
	return inboxapp.HasPendingIn(ctx, s.inbox(l), r.Branch)
}

// conv is conversation's Repos of l's Tx, its facts going to l.
func (s Stores) conv(l *actapp.Listing) convapp.Repos {
	return s.Conversation.Bind(l.Tx(), convapp.Listed{List: l, Clock: s.Clock})
}

// convDelegating is conv for the admission that forks the branch of p's
// delegated run: its fork is listed with where it came from.
func (s Stores) convDelegating(l *actapp.Listing, p AdmissionPlan) convapp.Repos {
	if p.Run == nil || p.Run.Lineage.Parent == nil {
		return s.conv(l)
	}
	parent, call := *p.Run.Lineage.Parent, p.ToolCall
	spawn := func(ctx context.Context) (*actdomain.Spawn, error) {
		sp, err := Spawn(ctx, s.BindRuns(l.Tx()), parent, call)
		if sp != nil && p.Delegate != nil {
			// The card finds its sub-agent by the call's model id.
			sp.ToolCall, sp.AgentID, sp.Task = p.Delegate.Call, p.Delegate.Agent, p.Delegate.Title
		}
		return sp, err
	}
	return s.Conversation.Bind(l.Tx(), convapp.Listed{List: l, Clock: s.Clock, Spawn: spawn})
}

// inbox is inbox's Repos of l's Tx, its facts going to l.
func (s Stores) inbox(l *actapp.Listing) inboxapp.Repos {
	return s.Inbox.Bind(l.Tx(), inboxapp.Listed{List: l})
}

// queueInputNoWake puts in into the branch inbox in l's Tx without enqueuing
// run.wake. Callers that must lock multiple branches before touching
// work_items call this first and enqueue wakes after all branch locks land.
func (s Stores) queueInputNoWake(ctx context.Context, l *actapp.Listing, in inboxapp.NewItem) (inboxdomain.Item, bool, error) {
	qs := s.Questions()
	var pending []inboxapp.Asked
	if inboxdomain.Superseding(in.Kind, in.Mode) {
		var err error
		if pending, err = qs.LockBranchPendingIn(ctx, l, in.Branch); err != nil {
			return inboxdomain.Item{}, false, err
		}
	}
	if in.Kind == inboxdomain.Turn {
		if err := s.conv(l).Branches().LockBranch(ctx, in.Branch); err != nil {
			return inboxdomain.Item{}, false, err
		}
	}
	it, inserted, err := inboxapp.EnqueueIn(ctx, s.inbox(l), s.Clock.Now(), in)
	if err != nil || !inserted {
		return it, inserted, err
	}
	if err := qs.SupersededByIn(ctx, l, it, pending); err != nil {
		return it, inserted, err
	}
	return it, inserted, nil
}

// queueInput puts in into the branch inbox in l's Tx and, when it inserted
// a new item, enqueues run.wake for the branch in the same Tx, under the
// wake job's dedupe key. A new SendNow Turn
// supersedes the questions it replaces; their roots
// are locked before the item is written. A Turn is checked against the
// branch's pending items under the branch row's lock, so concurrent
// writers cannot all fit the last slot (the old session lock).
func (s Stores) queueInput(ctx context.Context, l *actapp.Listing, in inboxapp.NewItem) (inboxdomain.Item, bool, error) {
	it, inserted, err := s.queueInputNoWake(ctx, l, in)
	if err != nil || !inserted {
		return it, inserted, err
	}
	return it, inserted, s.wakeBranch(ctx, l.Tx(), in.Owner, in.Branch)
}

// BranchNotice is a task notice another context puts in a branch's inbox.
// Content is its text and Notice, which inbox validates. Key dedupes it
// within Owner; it is a server key (one with a ':'), so no client key can
// take it.
type BranchNotice struct {
	Owner   kernel.OwnerID
	Branch  kernel.BranchID
	Key     inboxdomain.IdempotencyKey
	Content inboxdomain.Content
}

// NotifyIn puts n in its branch's inbox in l's Tx and wakes the branch by
// the rules every queued notice follows: a running branch takes it at its
// next round boundary, an idle one starts a wake run, and one whose last
// run was a pure-image model keeps it until a run that reads text. A
// notice under a key already there writes nothing, and a deleted branch,
// or one with no row, gets nothing, as no one reads it. The branch row
// stays locked for the rest of the Tx, so a delete either committed before
// and is seen, or waits for this commit.
func (s Stores) NotifyIn(ctx context.Context, l *actapp.Listing, n BranchNotice) error {
	gone, err := convapp.BranchGoneIn(ctx, s.conv(l), n.Branch)
	if err != nil || gone {
		return err
	}
	_, _, err = s.queueInput(ctx, l, inboxapp.NewItem{Owner: n.Owner, Branch: n.Branch,
		Kind: inboxdomain.TaskNotice, Mode: inboxdomain.Queued, Key: n.Key, Content: n.Content})
	return err
}

// wakeBranch enqueues the run.wake of branch b in tx.
func (s Stores) wakeBranch(ctx context.Context, tx store.Tx, owner kernel.OwnerID, b kernel.BranchID) error {
	return s.enqueueWake(ctx, tx, WakeJob{Kind: WakeBranch, Owner: owner, Branch: b})
}

// enqueueWake enqueues run.wake j in tx under its dedupe key; a live item
// under the key is woken instead.
func (s Stores) enqueueWake(ctx context.Context, tx store.Tx, j WakeJob) error {
	payload, err := EncodeWake(j)
	if err != nil {
		return err
	}
	_, _, err = s.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{Kind: KindWake,
		Key: workdomain.DedupeKey(j.DedupeKey()), Payload: payload})
	return err
}

// wake wakes the work item that drives e, in its own Tx; idempotent.
func (s Stores) wake(ctx context.Context, e kernel.ExecID) error {
	return s.inTx(ctx, func(ctx context.Context, tx store.Tx, _ *actapp.Listing) error {
		return s.Exec.WakeIn(ctx, s.Exec.Unit(tx), e)
	})
}
