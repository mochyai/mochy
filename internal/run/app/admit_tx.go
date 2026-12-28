package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Admit commits plan p in one Tx. A client-keyed request first claims its
// derived root id (stoppedEarly); a key claimed before is a retry, which
// replays the run or the receipt committed under it. A plan with no run,
// or a busy branch when QueueIfBusy, commits only the message, as a
// pending Turn of the branch inbox; a plan with no run on a new tree opens
// the tree around it. Otherwise it writes the genesis, the run's input
// into history, inherits the focus (a root fork from the tree's
// last active branch), enqueues run.attempt and admits the run: its side
// row and root execution.
//
// It returns store.ErrLeaseLost, domain.ErrSlotBusy, ErrAdmitKeyTaken,
// ErrUnsupportedContent, domain.ErrRunCancelled or
// ErrBranchHeld (the branch's writer key is still held, so the run's
// input cannot be written), and then has written nothing.
func (s Stores) Admit(ctx context.Context, p AdmissionPlan) (AdmitCommitted, error) {
	var out AdmitCommitted
	err := s.inTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		var err error
		out, err = s.admitIn(ctx, l, p)
		return err
	})
	return out, err
}

func (s Stores) admitIn(ctx context.Context, l *actapp.Listing, p AdmissionPlan) (AdmitCommitted, error) {
	tx := l.Tx()
	fresh, err := s.stoppedEarly(ctx, tx, p.Stop)
	if err != nil {
		return AdmitCommitted{}, err
	}
	conv := s.convDelegating(l, p)
	if !fresh {
		if out, done, err := s.replay(ctx, l, conv, p); err != nil || done {
			return out, err
		}
	}
	if p.Target.Kind == domain.TargetExisting {
		if err := s.checkExistingBranch(ctx, l, conv, p.Owner, p.Branch, p.Run != nil && RecordProps(ctx, nil, *p.Run).Hidden, p.RequireIsolated, p.Mount); err != nil {
			return AdmitCommitted{}, err
		}
	}
	// Enforce boundary & mount policy BEFORE branching into queue or
	// QueueIfBusy so queued turns on busy branches can never bypass
	// RequireIsolated or isolated mount refusal. Mount mutations themselves
	// stay in startRun (or WakeOnFacts) so a queued turn never hijacks an
	// in-flight turn's active mount.
	if p.Boundary.IsIsolated() && p.Mount != nil && !p.Mount.Detach {
		return AdmitCommitted{}, envdomain.ErrIsolatedBoundaryRefused
	}
	if p.Run == nil {
		return s.queue(ctx, l, conv, p)
	}
	if p.QueueIfBusy {
		active, err := s.BindRuns(tx).Active(ctx, p.Branch)
		if err != nil {
			return AdmitCommitted{}, err
		}
		if active != nil {
			return s.queue(ctx, l, conv, p)
		}
	}
	startedAt, err := s.startRun(ctx, l, conv, p)
	return AdmitCommitted{StartedAt: startedAt}, err
}

// queue commits only p's message, as a pending Turn of the branch inbox
// that wakes the branch; a plan with no run on a new tree opens the tree
// around it.
func (s Stores) queue(ctx context.Context, l *actapp.Listing, conv convapp.Repos, p AdmissionPlan) (AdmitCommitted, error) {
	it, inserted, err := s.queueTurn(ctx, l, p)
	if err != nil {
		return AdmitCommitted{}, err
	}
	if !inserted {
		return s.existing(ctx, conv, p, it)
	}
	if p.Run == nil && p.Target.Kind == domain.TargetNewTree {
		if err = convapp.NewOpenRoot().Do(ctx, conv, p.Owner, p.Tree, p.Branch, s.Clock.Now()); err != nil {
			return AdmitCommitted{}, err
		}
		if (p.Boundary.IsIsolated() || p.InitialEnv != nil) && s.Env != nil {
			_, err = envapp.InitBranchEnv(ctx, s.Env(l.Tx()).Branches, p.Owner, p.Tree, "", p.Branch, p.Boundary, p.InitialEnv, s.Clock.Now())
		}
	}
	return AdmitCommitted{Queued: true, Item: string(it.ID())}, err
}

// replay answers a retried request under the key its stop ref claimed:
// the run admitted under it, else the receipt queued under it (done). A
// key whose receipt is gone (purged) admits again.
func (s Stores) replay(ctx context.Context, l *actapp.Listing, conv convapp.Repos, p AdmissionPlan) (AdmitCommitted, bool, error) {
	owner := p.Stop.Owner
	r, err := s.BindRuns(l.Tx()).ByAdmitKey(ctx, owner, p.Key)
	if err != nil {
		return AdmitCommitted{}, false, err
	}
	if r != nil {
		return AdmitCommitted{}, false, fmt.Errorf("%w: %s", ErrAdmitKeyTaken, p.Key)
	}
	if p.Message == nil {
		return AdmitCommitted{}, false, nil
	}
	it, _, err := s.inbox(l).Items.Get(ctx, inboxdomain.ItemIDFor(owner, inboxdomain.IdempotencyKey(p.Key)))
	switch {
	case errors.Is(err, inboxapp.ErrNotFound):
		return AdmitCommitted{}, false, nil
	case err != nil:
		return AdmitCommitted{}, false, err
	}
	out, err := s.existing(ctx, conv, p, it)
	return out, true, err
}

// startRun writes the run p admits: genesis, focus, run.attempt, the
// run's side row with its root execution, a delegated run's under its
// parent's, and last its input; then p.First claims run.attempt for this
// process. A key taken by another admission thus fails on the run row
// before any node is written.
func (s Stores) startRun(ctx context.Context, l *actapp.Listing, conv convapp.Repos, p AdmissionPlan) (time.Time, error) {
	tx, r := l.Tx(), *p.Run
	hidden := RecordProps(ctx, nil, r).Hidden
	if hidden {
		l.TagBranchOrigin(p.Branch, actdomain.OriginHidden)
	}
	parentBranch, err := s.genesis(ctx, l, conv, p)
	if err != nil {
		return time.Time{}, err
	}
	if !hidden {
		// A sub-agent's branch starts with an environment of its own, empty:
		// it never takes over the parent's focus or mounted machine.
		if p.Delegate != nil {
			parentBranch = ""
		}
		if parentBranch, err = s.withEnv(ctx, tx, parentBranch); err != nil {
			return time.Time{}, err
		}
		bEnv, err := envapp.InitBranchEnv(ctx, s.Env(tx).Branches, r.Owner, p.Tree, parentBranch, p.Branch, p.Boundary, p.InitialEnv, s.Clock.Now())
		if err != nil {
			return time.Time{}, err
		}
		if p.RequireIsolated && !bEnv.IsIsolated() {
			return time.Time{}, ErrEnvPolicyMismatch
		}
		if p.Mount != nil {
			bEnv, err = envapp.ApplySendMount(ctx, s.Env(tx).Branches, p.Branch, *p.Mount, s.Clock.Now(), s.HasSandbox)
			if err != nil {
				return time.Time{}, err
			}
		}
		if bEnv.EnvLocked() && len(r.Config.Body) > 0 {
			body, err := agentapp.WithEnvPolicy(r.Config.Body, agentdomain.EnvPolicyIsolated)
			if err != nil {
				return time.Time{}, err
			}
			r.Config.Body = body
			h := sha256.Sum256(body)
			r.Config.Hash = h[:]
		}
	}
	s.recordStarted(ctx, l, r)
	item, err := s.enqueueAttempt(ctx, tx, r)
	if err != nil {
		return time.Time{}, err
	}
	cmd := startCmd(r, item, p.Delegate)
	if p.Delegate == nil && p.Target.Kind == domain.TargetExisting {
		origin, err := s.Exec.SubagentOriginIn(ctx, s.Exec.Unit(tx), r.Branch)
		if err != nil {
			return time.Time{}, err
		}
		if origin != nil {
			cmd.Delivery = execdomain.Background
			cmd.Label = execdomain.Label{Tool: AgentTool}
			l.Add(actdomain.TaskChanged{Branch: origin.ParentBranch})
		}
	}
	created, err := s.Exec.AdmitRunIn(ctx, s.Exec.Unit(tx), rowOf(r), cmd)
	switch {
	case errors.Is(err, execapp.ErrRunKeyTaken):
		return time.Time{}, fmt.Errorf("%w: %w", ErrAdmitKeyTaken, err)
	case errors.Is(err, execapp.ErrSlotTaken):
		return time.Time{}, fmt.Errorf("%w: %w", domain.ErrSlotBusy, err)
	case err != nil:
		return time.Time{}, err
	}
	if r.Kind == domain.KindContinue && s.Models != nil {
		if err := s.Models.ContinueIn(ctx, tx, p.Owner, p.Branch, string(p.Key), p.SwitchChannel, p.Channel); err != nil {
			return time.Time{}, err
		}
	}
	if err := s.writeInput(ctx, l, p); err != nil {
		return time.Time{}, err
	}
	started := domain.RunStarted{Run: r.ID, Owner: r.Owner, Branch: r.Branch, Kind: r.Kind, Hidden: hidden, Target: p.Target.Kind}
	for _, react := range s.RunStarted {
		if err := react(ctx, tx, started); err != nil {
			return time.Time{}, fmt.Errorf("run: run started reaction for %s: %w", started.Run, err)
		}
	}
	if err := claimFirst(p.First, tx, r, item); err != nil {
		return time.Time{}, err
	}
	if created != nil {
		return created.StartedAt(), nil
	}
	return time.Time{}, nil
}

// stoppedEarly claims the derived root id of a client-keyed admission
// before anything else, whether it will start the run or only queue the
// message, so a stop by the key meets the admission on that one row and
// two requests under one key are ordered on it. A stop recorded first
// refuses the admission: nothing is written, not even its message. fresh
// is false when an admission under the key committed before; a
// server-keyed admission is always fresh. StartIn's own claim later in
// the Tx is a no-op.
func (s Stores) stoppedEarly(ctx context.Context, tx store.Tx, ref StopRef) (bool, error) {
	if ref.Exec == "" {
		return true, nil
	}
	stop, fresh, err := s.Exec.ClaimStartIn(ctx, s.Exec.Unit(tx), ref.Owner, ref.Exec)
	if err != nil || stop == nil {
		return fresh, err
	}
	return false, fmt.Errorf("%w: exec %s", domain.ErrRunCancelled, ref.Exec)
}

// checkExistingBranch validates that an existing target branch is not deleted,
// is visible to owner (unless hidden), and satisfies isolation/mount boundary
// rules. Shared by admitIn and SendNow.once so admission rules have one owner.
func (s Stores) checkExistingBranch(
	ctx context.Context,
	l *actapp.Listing,
	conv convapp.Repos,
	owner kernel.OwnerID,
	branch kernel.BranchID,
	hidden bool,
	requireIsolated bool,
	mount *envapp.SendMount,
) error {
	v, err := conv.Branches().WriteView(ctx, branch)
	if err != nil {
		return err
	}
	if v.Deleted {
		return convdomain.ErrBranchDeleted
	}
	if !hidden {
		visible, err := l.BranchVisible(ctx, owner, branch)
		if err != nil {
			return err
		}
		if !visible {
			return convdomain.ErrBranchNotFound
		}
	}
	if s.Env != nil && (requireIsolated || (mount != nil && !mount.Detach)) {
		bEnv, _, err := s.Env(l.Tx()).Branches.Get(ctx, branch)
		switch {
		case errors.Is(err, store.ErrNotFound):
			if requireIsolated {
				return ErrEnvPolicyMismatch
			}
		case err != nil:
			return err
		default:
			if requireIsolated && !bEnv.IsIsolated() {
				return ErrEnvPolicyMismatch
			}
			if mount != nil && !mount.Detach && bEnv.IsIsolated() {
				return envdomain.ErrIsolatedBoundaryRefused
			}
		}
	}
	return nil
}

// queueTurn writes the message as a Turn of the plan's mode (next_call when
// unset), isolated when it is a pure-image turn, carrying the config its
// request resolved; inserted is false when (owner, key) already had an item,
// which it returns.
func (s Stores) queueTurn(ctx context.Context, l *actapp.Listing, p AdmissionPlan) (inboxdomain.Item, bool, error) {
	body, err := content(p.Message)
	if err != nil {
		return inboxdomain.Item{}, false, err
	}
	body.Peer = p.Peer
	// Stored even when a run is planned: a branch found busy in this Tx
	// leaves the turn queued.
	var config []byte
	if p.Config.Body != nil {
		if config, err = domain.EncodeTurnConfig(p.Config, mountIDOf(p.Mount)); err != nil {
			return inboxdomain.Item{}, false, err
		}
		if cfg, derr := agentapp.DecodeRunConfig(p.Config.Body); derr == nil {
			body.Model = cfg.ModelKey()
			if cfg.ImageParams != nil && !cfg.ImageParams.IsZero() {
				cp := *cfg.ImageParams
				body.ImageParams = &cp
			}
		}
	}
	body.Isolated = p.Isolated || p.PureImage
	mode := p.Mode
	if mode == "" {
		mode = inboxdomain.NextCall
	}
	return s.queueInput(ctx, l, inboxapp.NewItem{
		Owner: p.Owner, Branch: p.Branch, Kind: inboxdomain.Turn, Mode: mode,
		Content: body, Key: inboxdomain.IdempotencyKey(p.Key),
		RequestHash: p.RequestHash, SentHash: p.SentHash, Config: config})
}

func mountIDOf(m *envapp.SendMount) *kernel.MachineID {
	if m == nil {
		return nil
	}
	if m.Detach {
		var none kernel.MachineID
		return &none
	}
	id := m.Info.Machine
	return &id
}

// existing answers a request whose key already holds item it: a replay
// of the receipt, or ErrIdempotencyConflict for another request.
func (s Stores) existing(ctx context.Context, conv convapp.Repos, p AdmissionPlan, it inboxdomain.Item) (AdmitCommitted, error) {
	if !it.SameRequest(p.RequestHash, p.SentHash) {
		return AdmitCommitted{}, fmt.Errorf("%w: receipt %s", domain.ErrIdempotencyConflict, it.ID())
	}
	out := AdmitCommitted{Queued: true, Replayed: true, Item: string(it.ID())}
	if it.Branch() != p.Branch {
		v, err := conv.Branches().WriteView(ctx, it.Branch())
		if err != nil {
			return AdmitCommitted{}, err
		}
		out.Tree, out.Branch = v.Tree, it.Branch()
	}
	return out, nil
}

// withEnv is b when it has an environment row, else empty, so the new
// branch starts fresh: an imported branch, or a root opened by a queued
// message, has none.
func (s Stores) withEnv(ctx context.Context, tx store.Tx, b kernel.BranchID) (kernel.BranchID, error) {
	if b == "" {
		return "", nil
	}
	_, _, err := s.Env(tx).Branches.Get(ctx, b)
	switch {
	case err == nil:
		return b, nil
	case errors.Is(err, store.ErrNotFound):
		return "", nil
	}
	return "", err
}

// enqueueAttempt enqueues run.attempt under the run's id; its fence key is
// WriterKey(branch).
func (s Stores) enqueueAttempt(ctx context.Context, tx store.Tx, r domain.Record) (workdomain.ItemID, error) {
	payload, err := EncodeAttempt(AttemptPayload{
		Run:         r.ID,
		Exec:        r.Exec(),
		Branch:      r.Branch,
		Owner:       r.Owner,
		TraceParent: obs.TraceParentOf(ctx),
	})
	if err != nil {
		return "", err
	}
	id, _, err := s.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{Kind: KindAttempt,
		Key: workdomain.DedupeKey(r.ID), Payload: payload})
	return id, err
}

// startCmd is the run's root execution; a delegated child's is a run
// execution under its parent's, the same id as the parent run, labelled
// with the call that delegated it for the task view, and in the
// background from its start when the call asked for it.
func startCmd(r domain.Record, item workdomain.ItemID, d *SubagentPlan) execapp.StartCmd {
	c := execapp.StartCmd{ID: r.Exec(), Kind: execdomain.KindRun, Delivery: execdomain.Foreground,
		Work: item, Owner: r.Owner, Branch: r.Branch, RootRun: r.Lineage.Root}
	if parent := r.Lineage.Parent; parent != nil {
		c.Parent = kernel.ExecOf(*parent)
	}
	if d != nil {
		c.Label = execdomain.Label{Tool: AgentTool, Call: d.Call}
		if d.Background {
			c.Delivery = execdomain.Background
		}
	}
	return c
}

// AgentTool is the sub-agent tool's name, which the task view shows.
const AgentTool = loopdomain.ToolAgent
