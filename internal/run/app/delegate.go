package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// admitChildren admits the child runs of the delegation calls a parked
// attempt of parent deferred, all in one Tx fenced by the attempt's lease
// with the parent's tree root locked first. A child's id
// is its call's Deferred.Exec, derived from (parent, call), so its run row
// is the one edge per call and a redo or takeover that repeats the park
// admits only the calls it has not. It returns the earliest persisted
// foreground deadline (StartedAt + FgWindow) among live foreground child
// executions, or zero when none remain in the foreground. A concurrent park
// of the same calls (ErrAdmitKeyTaken) is retried once, which then finds
// them admitted and still returns their persisted foreground deadline.
func (u *Attempts) admitChildren(ctx context.Context, parent domain.Record, lease kernel.LeaseRef, calls []DelegationCall) (time.Time, error) {
	fgAt, err := u.admitChildrenOnce(ctx, parent, lease, calls)
	if errors.Is(err, ErrAdmitKeyTaken) {
		fgAt, err = u.admitChildrenOnce(ctx, parent, lease, calls)
	}
	return fgAt, err
}

// childRefusal is step idx's admission refused inside the park Tx: the Tx
// rolls back and the step is settled as a tool error on the next pass.
type childRefusal struct {
	idx   int
	cause error
	queue bool
}

func (e *childRefusal) Error() string { return "run: child admission refused: " + e.cause.Error() }

var childRefusals = []error{
	ErrBadIntent,
	ErrUnsupportedContent,
	agentdomain.ErrPresetNotFound,
	agentdomain.ErrDraftNotFound,
	agentdomain.ErrUnknownSkill,
	agentdomain.ErrSkillManifest,
	agentdomain.ErrInvalidSpec,
	agentdomain.ErrModeConflict,
	agentdomain.ErrModelRequired,
	agentdomain.ErrReservedID,
	modelapp.ErrNotFound,
	modeldomain.ErrNoCandidate,
	modeldomain.ErrNoReadyCandidate,
	modeldomain.ErrChannelDeleted,
	modeldomain.ErrInvalidUpstream,
	modeldomain.ErrInvalidFormat,
	modeldomain.ErrUnsupportedFormat,
	toolsdomain.ErrUnknownToolGroup,
	domain.ErrSlotBusy,
	domain.ErrForbidden,
	domain.ErrInvalidRun,
	domain.ErrRunCancelled,
	domain.ErrIdempotencyConflict,
	convdomain.ErrTreeNotFound,
	convdomain.ErrTreeDeleted,
	convdomain.ErrBranchNotFound,
	convdomain.ErrBranchDeleted,
	convdomain.ErrForbidden,
	convdomain.ErrForkPointInvalid,
	convdomain.ErrToolCallOpen,
	inboxdomain.ErrInboxFull,
	inboxdomain.ErrItemTooLarge,
	envdomain.ErrIsolatedBoundaryRefused,
	envdomain.ErrIsolationRequiresSandbox,
	ErrEnvPolicyMismatch,
}

func isChildRefusal(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, store.ErrLeaseLost) || errors.Is(err, execdomain.ErrParentEnded) ||
		errors.Is(err, ErrAdmitKeyTaken) || errors.Is(err, ErrBranchHeld) {
		return false
	}
	for _, target := range childRefusals {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

type childStep struct {
	call DelegationCall
	plan AdmissionPlan
	err  error
}

func (u *Attempts) admitChildrenOnce(ctx context.Context, parent domain.Record, lease kernel.LeaseRef, calls []DelegationCall) (time.Time, error) {
	if len(calls) == 0 {
		return time.Time{}, nil
	}
	allIDs := make([]kernel.ExecID, len(calls))
	for i, c := range calls {
		allIDs[i] = c.Deferred.Exec
	}
	steps, err := u.childPlans(ctx, parent, calls)
	if err != nil {
		return time.Time{}, err
	}
	if len(steps) == 0 {
		existing, err := u.stores.Exec.ByIDs(ctx, allIDs)
		if err != nil {
			return time.Time{}, err
		}
		return earliestForegroundDeadline(existing, parent.Config.FgWindow), nil
	}
	for {
		var fgAt time.Time
		err = u.stores.inTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
			fgAt = time.Time{}
			es := u.stores.Exec.Unit(tx)
			root, err := u.stores.lockRun(ctx, es, parent)
			if err != nil {
				return err
			}
			// A parent under a stop admits nothing. The stop woke the
			// stopped run's item in its own Tx; that run's end stops this
			// one (EndTree), whose next attempt then ends it stopped,
			// settling its open calls.
			if halted, err := u.stores.Exec.HaltedIn(ctx, es, root); err != nil || halted {
				return err
			}
			if err := u.lockMessageBranches(ctx, l, parent, steps); err != nil {
				return err
			}
			existingList, err := u.stores.Exec.ByIDsIn(ctx, es, allIDs)
			if err != nil {
				return err
			}
			existingByID := make(map[kernel.ExecID]*execdomain.Execution, len(existingList))
			for _, e := range existingList {
				existingByID[e.ID()] = e
			}
			hasMissingStep := false
			for _, st := range steps {
				if _, exists := existingByID[st.call.Deferred.Exec]; !exists {
					hasMissingStep = true
					break
				}
			}
			var sent bool
			if hasMissingStep {
				sent, err = u.stores.sendNowWaits(ctx, l, parent.Branch)
				if err != nil {
					return err
				}
			}
			fgAt = earliestForegroundDeadline(existingList, parent.Config.FgWindow)
			newSent, newWake := false, false
			for i, st := range steps {
				if _, exists := existingByID[st.call.Deferred.Exec]; exists {
					continue
				}
				if st.err != nil {
					if err := u.rejectChildIn(ctx, es, parent, st.call, st.err); err != nil {
						return err
					}
					newWake = true
					continue
				}
				out, err := u.commitStep(ctx, l, st.plan)
				if err != nil {
					if st.plan.QueueIfBusy && (errors.Is(err, domain.ErrSlotBusy) || errors.Is(err, ErrBranchHeld)) {
						return &childRefusal{idx: i, cause: err, queue: true}
					}
					if isChildRefusal(err) {
						return &childRefusal{idx: i, cause: err}
					}
					return err
				}
				if out.Queued {
					if err := u.queueReceiptIn(ctx, es, parent, st, out.Item); err != nil {
						return err
					}
					newWake = true
					continue
				}
				if st.plan.Delegate != nil && st.plan.Delegate.Background {
					newWake = true
				} else {
					newSent = true
					if !out.StartedAt.IsZero() {
						if at := out.StartedAt.Add(parent.Config.FgWindow); fgAt.IsZero() || at.Before(fgAt) {
							fgAt = at
						}
					}
				}
			}
			if newSent && sent {
				moved, _, err := u.stores.backgroundForeground(ctx, es, root.ID(), everyChild)
				if err != nil {
					return err
				}
				newWake = newWake || len(moved) > 0
				fgAt = time.Time{}
			}
			if !newWake {
				return nil
			}
			return u.stores.Exec.WakeIn(ctx, es, root.ID())
		}, store.Fenced(lease))
		if refused, ok := errors.AsType[*childRefusal](err); ok {
			if refused.queue {
				steps[refused.idx].plan.Run = nil
			} else {
				steps[refused.idx] = childStep{call: steps[refused.idx].call, err: refused.cause}
			}
			continue
		}
		return fgAt, err
	}
}

// earliestForegroundDeadline returns the earliest persisted StartedAt + window
// across live foreground child run executions, or zero when none exist.
func earliestForegroundDeadline(execs []*execdomain.Execution, window time.Duration) time.Time {
	var earliest time.Time
	for _, e := range execs {
		if e.Kind() != execdomain.KindRun || e.Delivery() != execdomain.Foreground || e.IsEnded() {
			continue
		}
		if at := e.StartedAt().Add(window); earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
	}
	return earliest
}

func (u *Attempts) rejectChildIn(ctx context.Context, es execapp.Unit, parent domain.Record, call DelegationCall, cause error) error {
	name, callID := call.label()

	_, toolLease, err := u.stores.Exec.StartIn(ctx, es, execapp.StartCmd{
		ID:       call.Deferred.Exec,
		Kind:     execdomain.KindTool,
		Parent:   kernel.ExecOf(parent.ID),
		Delivery: execdomain.Foreground,
		Owner:    parent.Owner,
		Branch:   parent.Branch,
		RootRun:  parent.Lineage.Root,
		Label:    execdomain.Label{Tool: name, Call: callID},
	})
	if err != nil {
		return err
	}
	return u.stores.Exec.EndTree(ctx, es, call.Deferred.Exec, *toolLease,
		execdomain.Outcome{Status: execdomain.Failed, Reason: cause.Error()},
		execdomain.ResultRef{Inline: call.failure(cause)},
	)
}

// sendNowWaits reports whether a send-now Turn waits on b: one the user
// sent while the round that delegates still ran, before this park (old
// pending_move_outcome). Its children then go to the background as they
// are admitted and the parent goes on with the receipts at once, instead
// of waiting out the foreground window; the Turn is spent once the
// parent's next boundary claims it.
func (s Stores) sendNowWaits(ctx context.Context, l *actapp.Listing, b kernel.BranchID) (bool, error) {
	items, err := s.inbox(l).Items.PendingTurns(ctx, b)
	if err != nil {
		return false, err
	}
	for _, it := range items {
		if it.Item.Mode() == inboxdomain.SendNow {
			return true, nil
		}
	}
	return false, nil
}

// childPlans prepares the admissions or refusal settlements of the calls
// whose execution does not exist yet.
func (u *Attempts) childPlans(ctx context.Context, parent domain.Record, calls []DelegationCall) ([]childStep, error) {
	var steps []childStep
	for _, call := range calls {
		if (call.Deferred.Kind != tool.DeferDelegation && call.Deferred.Kind != tool.DeferSessionMessage) || call.Deferred.Exec == "" {
			return nil, fmt.Errorf("%w: deferred %q without exec", ErrBadIntent, call.Deferred.Kind)
		}
		switch _, err := u.stores.Exec.ReadResult(ctx, call.Deferred.Exec); {
		case err == nil:
			continue
		case !errors.Is(err, execapp.ErrNotFound):
			return nil, err
		}
		p, err := u.childPlan(ctx, parent, call)
		if err != nil {
			if ctx.Err() == nil && isChildRefusal(err) {
				steps = append(steps, childStep{call: call, err: err})
				continue
			}
			return nil, err
		}
		steps = append(steps, childStep{call: call, plan: p})
	}
	return steps, nil
}

// childPlan is the admission of call's sub-agent (old prepareSubagent): by
// default a new tree of its own that sees only its prompt; a fork, a new
// branch of the parent's tree grown from the point before the delegating
// turn; a follow-up, another run of an earlier sub-agent's
// branch with the config it ran with. A new sub-agent runs as the saved
// agent it names, else with the parent's config. Its branch starts with no
// environment of its own: it does not inherit the parent's focus or
// mounts.
func (u *Attempts) childPlan(ctx context.Context, parent domain.Record, call DelegationCall) (AdmissionPlan, error) {
	if call.Deferred.Kind == tool.DeferSessionMessage {
		return u.messagePlan(ctx, parent, call)
	}
	in, err := DecodeIntent(call.Deferred.Intent)
	if err != nil {
		return AdmissionPlan{}, err
	}
	parentB, err := branchBoundary(ctx, u.stores.EnvBranches, parent.Branch)
	if err != nil {
		return AdmissionPlan{}, err
	}
	at := domain.Placement{Exec: call.Deferred.Exec, Tree: kernel.NewID[kernel.TreeID]("t"), Branch: kernel.NewID[kernel.BranchID]("b")}
	target := domain.NewTree()
	sub := &SubagentPlan{Title: in.Title, Call: in.Call, Context: true, ParentTree: parent.Tree, ParentBranch: parent.Branch,
		Fork: in.Fork, Background: in.Background}
	switch {
	case in.Session != "":
		targetB, berr := branchBoundary(ctx, u.stores.EnvBranches, in.Session)
		if berr != nil {
			return AdmissionPlan{}, berr
		}
		if !parentB.Equal(targetB) {
			return AdmissionPlan{}, envdomain.ErrIsolatedBoundaryRefused
		}
		at.Branch, target, sub = in.Session, domain.ExistingBranch(in.Session), &SubagentPlan{Call: in.Call, ParentBranch: parent.Branch, Background: in.Background}
		st, err := branchStatus(ctx, u.branches, parent.Owner, in.Session)
		if err != nil {
			return AdmissionPlan{}, err
		}
		if st.Deleted {
			return AdmissionPlan{}, convdomain.ErrBranchDeleted
		}
		if u.access != nil {
			ok, err := u.access.Exists(ctx, parent.Owner, in.Session)
			if err != nil {
				return AdmissionPlan{}, err
			}
			if !ok {
				return AdmissionPlan{}, convdomain.ErrBranchNotFound
			}
		}
		at.Tree = st.Tree
	case in.Fork:
		at.Tree, target = parent.Tree, domain.AdmitTarget{Kind: domain.TargetFork, Tree: parent.Tree, Branch: parent.Branch}
	}
	req := domain.AdmitRequest{Owner: parent.Owner, Target: target,
		AdmitKey:    domain.AdmitKey("delegate:" + string(parent.ID) + ":" + string(call.ToolCall)),
		RequestHash: hashBytes(call.Deferred.Intent), Kind: domain.KindDelegated, Lineage: domain.ChildLineage(parent)}
	if req.Config, err = u.childConfig(ctx, parent, at.Branch, in); err != nil {
		return AdmissionPlan{}, err
	}
	if cfg, err := agentapp.DecodeRunConfig(req.Config.Body); err == nil && cfg.EffectiveDefaultLockEnv() && !parentB.IsIsolated() {
		return AdmissionPlan{}, ErrEnvPolicyMismatch
	}
	if cfg, err := agentapp.DecodeRunConfig(parent.Config.Body); err == nil {
		sub.Agent = string(cfg.Source.ID)
	}
	child, err := domain.Admit(req, at, nil, convdomain.BranchStatus{Tree: at.Tree}, u.clock.Now())
	if err != nil {
		return AdmissionPlan{}, err
	}
	return AdmissionPlan{Owner: child.Owner, Run: &child, WorkItemID: kernel.NewID[string]("w"), Branch: at.Branch, Tree: at.Tree,
		RootBranch: child.Lineage.RootBranch, Key: req.AdmitKey, RequestHash: req.RequestHash,
		Config: req.Config, QueueIfBusy: in.Session != "", Boundary: parentB,
		Target: target, Message: &msg.Message{Role: "user", Content: in.Task}, ToolCall: call.ToolCall, Delegate: sub}, nil
}

func branchBoundary(ctx context.Context, repo envapp.BranchEnvRepo, b kernel.BranchID) (envdomain.Boundary, error) {
	if repo == nil || b == "" {
		return envdomain.PersonalBoundary(), nil
	}
	e, _, err := repo.Get(ctx, b)
	if errors.Is(err, store.ErrNotFound) {
		return envdomain.PersonalBoundary(), nil
	}
	if err != nil {
		return envdomain.Boundary{}, err
	}
	return e.Boundary(), nil
}

// childConfig is the config call's sub-agent runs with: a follow-up's is
// its branch's last run's (Resolve with no selection), a saved agent's its
// own, and otherwise the parent's (old subagentRequest).
func (u *Attempts) childConfig(ctx context.Context, parent domain.Record, b kernel.BranchID, in DelegationIntent) (domain.ConfigSnapshot, error) {
	if in.Session == "" && in.Agent == nil {
		return parent.Config, nil
	}
	return u.config.Resolve(ctx, parent.Owner, b, in.Agent)
}

func hashBytes(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}
