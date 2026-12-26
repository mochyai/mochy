package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
)

// The question queries read the question rows with their question
// executions' result slots in one read-only snapshot (DB.Read).

// ByCall is the caller's question that the model's call wire asked on
// branch b, or on a sub-agent under root branch b: the pending one first
// when a provider reused an id, else the newest. Someone else's reads as
// ErrNotFound.
func (q *Questions) ByCall(ctx context.Context, p kernel.Principal, b kernel.BranchID, wire string) (Asked, error) {
	var out Asked
	err := q.read(ctx, func(ctx context.Context, repos Repos, byIDs execByIDs) error {
		out = Asked{}
		vs, err := repos.Questions.ByWireCall(ctx, b, wire)
		if err != nil {
			return err
		}
		all, err := askedWith(ctx, byIDs, owned(vs, p))
		if err != nil {
			return err
		}
		if len(all) == 0 {
			return fmt.Errorf("%w: question %s on %s", ErrNotFound, wire, b)
		}
		out = all[0]
		for _, a := range all {
			if a.Pending() {
				out = a
				break
			}
		}
		return nil
	})
	return out, err
}

// PendingOnBranch lists the caller's pending questions asked on branch b
// or by a sub-agent under root branch b, in ask order, each with the
// presence its away clock reads.
func (q *Questions) PendingOnBranch(ctx context.Context, p kernel.Principal, b kernel.BranchID) ([]Watched, error) {
	var out []Watched
	err := q.read(ctx, func(ctx context.Context, repos Repos, byIDs execByIDs) error {
		out = nil
		vs, err := repos.Questions.ByBranch(ctx, b)
		if err != nil {
			return err
		}
		pending, err := pendingWith(ctx, byIDs, owned(vs, p))
		if err != nil {
			return err
		}
		for _, a := range pending {
			k := a.Question.PresenceKey()
			pres, err := repos.Presence.Get(ctx, k.Owner, k.RootRun)
			if err != nil {
				return err
			}
			out = append(out, Watched{Question: a.Question, Presence: pres})
		}
		return nil
	})
	return out, err
}

// PendingUnder lists the caller's pending questions under root run root,
// in ask order, each with the presence its away clock reads.
func (q *Questions) PendingUnder(ctx context.Context, p kernel.Principal, root kernel.RunID) ([]Watched, error) {
	var out []Watched
	err := q.read(ctx, func(ctx context.Context, repos Repos, byIDs execByIDs) error {
		out = nil
		vs, err := repos.Questions.ByRootRun(ctx, p.Owner, root)
		if err != nil {
			return err
		}
		pending, err := pendingWith(ctx, byIDs, vs)
		if err != nil || len(pending) == 0 {
			return err
		}
		pres, err := repos.Presence.Get(ctx, p.Owner, root)
		if err != nil {
			return err
		}
		for _, a := range pending {
			out = append(out, Watched{Question: a.Question, Presence: pres})
		}
		return nil
	})
	return out, err
}

// LatestApproval is the newest approval of subject on branch b that made a
// decision or is pending. Superseded and abandoned ones are skipped, so
// they cannot erase an earlier grant; no such row is (zero, ApprovalNone,
// nil), the normal state.
func (q *Questions) LatestApproval(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, subject string) (domain.ApprovalRef, domain.ApprovalState, error) {
	var (
		ref domain.ApprovalRef
		st  = domain.ApprovalState{Status: domain.ApprovalNone}
	)
	err := q.read(ctx, func(ctx context.Context, repos Repos, byIDs execByIDs) error {
		ref, st = domain.ApprovalRef{}, domain.ApprovalState{Status: domain.ApprovalNone}
		vs, err := repos.Questions.Approvals(ctx, o, b, subject)
		if err != nil {
			return err
		}
		all, err := askedWith(ctx, byIDs, vs)
		if err != nil {
			return err
		}
		for _, a := range all {
			if s := domain.ApprovalStateOf(a.Question, a.Outcome); s.Status != domain.ApprovalVoid {
				ref, st = a.Question.Ref(), s
				return nil
			}
		}
		return nil
	})
	return ref, st, err
}

// CallApproval is the approval the call at pos of run asked, shared or its
// own, and how it stands; a call that asked none is (zero, ApprovalNone,
// nil).
func (q *Questions) CallApproval(ctx context.Context, run kernel.RunID, pos tool.Pos) (domain.ApprovalRef, domain.ApprovalState, error) {
	var (
		ref domain.ApprovalRef
		st  domain.ApprovalState
	)
	err := q.read(ctx, func(ctx context.Context, repos Repos, byIDs execByIDs) error {
		ref, st = domain.ApprovalRef{}, domain.ApprovalState{Status: domain.ApprovalNone}
		v, ver, err := repos.Questions.GetByCall(ctx, run, pos.CallID())
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		all, err := askedWith(ctx, byIDs, []VersionedQuestion{{Question: v, Version: ver}})
		if err != nil {
			return err
		}
		ref, st = all[0].Question.Ref(), domain.ApprovalStateOf(all[0].Question, all[0].Outcome)
		return nil
	})
	return ref, st, err
}
