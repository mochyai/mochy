package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
)

// Admission holds the admission use cases: Send, AdmitRun, ContinueRun.
type Admission struct {
	runs              RunStore
	branches          BranchReader
	config            ConfigResolver
	stores            Stores
	clock             kernel.Clock
	keys              ImageKeys
	models            ImageModels
	first             FirstAttempt
	mounts            *envapp.SessionMachine
	access            *actapp.BranchAccess
	cloudSpaceEnabled bool
}

// NewAdmission admits on s's stores; runs and branches are the reads
// outside a Tx; keys and models check a message's images.
func NewAdmission(runs RunStore, branches BranchReader, config ConfigResolver, s Stores, keys ImageKeys, models ImageModels, opts ...Option) *Admission {
	a := &Admission{runs: runs, branches: branches, config: config, stores: s, clock: s.Clock, keys: keys, models: models}
	for _, o := range opts {
		o(a)
	}
	return a
}

// Option configures an Admission beyond its required ports.
type Option func(*Admission)

// WithCloudSpace records whether cloud_pull is registered on this deployment so
// admission allows >64M-pixel stored images for agents that can pull originals.
func WithCloudSpace(enabled bool) Option {
	return func(a *Admission) { a.cloudSpaceEnabled = enabled }
}

// WithBranchAccess filters hidden branches out of public admission targets
// (existing, regenerate, and fork) while keeping deleted visible branches
// reporting ErrBranchDeleted.
func WithBranchAccess(access *actapp.BranchAccess) Option {
	return func(a *Admission) { a.access = access }
}

// AdmitOutput reports the admitted (or replayed) run. Queued means the
// message went to the inbox of a busy branch as receipt Item and no run was
// admitted; Run and Exec are then empty. Replayed means an earlier request
// under the same key admitted the run or queued the receipt.
type AdmitOutput struct {
	Run      kernel.RunID
	Exec     kernel.ExecID
	Tree     kernel.TreeID
	Branch   kernel.BranchID
	Item     string
	Queued   bool
	Replayed bool
}

// SendInput posts a user message to an existing branch. ClientID is the
// client's id of the message, stored with it. Queue stores the message as
// a pending turn even on an idle branch, for a wake run to deliver.
// RejectBusy refuses a busy branch with domain.ErrSlotBusy instead of
// queueing into the inbox; Deliver picks when a queued turn reaches the
// model (default next_call). Sent, when set, is Message as the client sent
// it, before the server rewrote it (stored its inline images); admission
// hashes both Message (the request as stored) and Sent (so a retry is the
// same request whether or not its images could be stored).
type SendInput struct {
	Branch     kernel.BranchID
	Key        domain.AdmitKey
	Message    *msg.Message
	Sent       *msg.Message
	ClientID   string
	Agent      *AgentSelection
	Queue      bool
	RejectBusy bool
	Deliver    inboxdomain.Delivery
	// Mount is the machine the message mounts: nil keeps the mount, "" unmounts.
	Mount *kernel.MachineID
	// EnvPolicy, when set to "isolated" on an existing branch, verifies the
	// branch is already isolated and fails with ErrEnvPolicyMismatch otherwise.
	EnvPolicy string
	// ShareTargets binds logical file_id attachments resolved in Phase 1 to
	// their observed ObjectIDs so Phase 3 authorizes sharing atomically inside
	// the admission transaction after all validation passes.
	ShareTargets []filesapp.FileShareTarget
}

// Send admits a run on an idle branch or queues the message for the run
// already writing it.
func (a *Admission) Send(ctx context.Context, p kernel.Principal, in SendInput) (AdmitOutput, error) {
	return a.admit(ctx, sendAdmission(p, in))
}

// sendAdmission is the admission of a Send; SendNow hashes the same input,
// so a key retried across the two is the same request.
func sendAdmission(p kernel.Principal, in SendInput) admission {
	return admission{owner: p.Owner, target: domain.ExistingBranch(in.Branch), kind: domain.KindUser,
		key: in.Key, message: in.Message, sent: in.Sent, clientID: in.ClientID, agent: in.Agent, queueIfBusy: !in.RejectBusy,
		queue: in.Queue, deliver: in.Deliver, mount: in.Mount, envPolicy: in.EnvPolicy, shareTargets: in.ShareTargets}
}

// AdmitRunInput starts a run on a new tree or on a fork; Sent and ClientID
// are those of SendInput. Queue, on a new tree only, opens the tree with
// the message as a pending turn and admits no run, as SendInput's Queue.
type AdmitRunInput struct {
	Target   domain.AdmitTarget
	Key      domain.AdmitKey
	Message  *msg.Message
	Sent     *msg.Message
	ClientID string
	Agent    *AgentSelection
	Queue    bool
	// Mount is the machine the message mounts: nil keeps the mount, "" unmounts.
	Mount *kernel.MachineID
	// InitialEnv optionally initializes a new tree's multi-mount set, removed
	// defaults, and initial focus. Mutually exclusive with Mount.
	InitialEnv *envapp.InitialBranchEnvInput
	// EnvPolicy optionally requests an isolated trust boundary ("isolated") on
	// a new tree. Ignored on non-NewTree targets.
	EnvPolicy string
	// LockEnv, when non-nil on a new tree, explicitly sets whether the tree
	// starts with environment locking enabled, overriding preset default_lock_env.
	LockEnv *bool
	// ShareTargets binds logical file_id attachments resolved in Phase 1 to
	// their observed ObjectIDs for atomic Phase 3 sharing on admission commit.
	ShareTargets []filesapp.FileShareTarget
}

func (a *Admission) AdmitRun(ctx context.Context, p kernel.Principal, in AdmitRunInput) (AdmitOutput, error) {
	if in.Target.Kind != domain.TargetFork && in.Target.Kind != domain.TargetNewTree ||
		in.Queue && in.Target.Kind != domain.TargetNewTree {
		return AdmitOutput{}, fmt.Errorf("%w: AdmitRun target %q", domain.ErrInvalidRun, in.Target.Kind)
	}
	if in.EnvPolicy != agentdomain.EnvPolicyDefault && in.EnvPolicy != agentdomain.EnvPolicyIsolated {
		return AdmitOutput{}, fmt.Errorf("%w: invalid env_policy %q", domain.ErrInvalidRun, in.EnvPolicy)
	}
	return a.admit(ctx, admission{owner: p.Owner, target: in.Target, kind: domain.KindUser,
		key: in.Key, message: in.Message, sent: in.Sent, clientID: in.ClientID, agent: in.Agent, queue: in.Queue,
		mount: in.Mount, initialEnv: in.InitialEnv, envPolicy: in.EnvPolicy, lockEnv: in.LockEnv, shareTargets: in.ShareTargets})
}

// RegenerateInput reruns Branch on a new branch of its tree, appending no
// message: forked at the user node numbered AtNo, or at Branch's last
// visible user node when AtNo is 0. A non-empty Tree must be Branch's
// (domain.ErrForbidden). A nil Agent reuses the config of Branch's last run.
type RegenerateInput struct {
	Branch kernel.BranchID
	Tree   kernel.TreeID
	AtNo   int64
	Key    domain.AdmitKey
	Agent  *AgentSelection
	Mount  *kernel.MachineID
}

// Regenerate admits the run of a regeneration. With no anchor, a branch
// without a visible user node is domain.ErrNoUserMessage.
func (a *Admission) Regenerate(ctx context.Context, p kernel.Principal, in RegenerateInput) (AdmitOutput, error) {
	if in.Branch == "" {
		return AdmitOutput{}, domain.ErrRegenerateNeedsBranch
	}
	return a.admit(ctx, admission{owner: p.Owner, target: domain.Regenerate(in.Branch, in.Tree, in.AtNo),
		kind: domain.KindRegenerate, key: in.Key, agent: in.Agent, mount: in.Mount})
}

// ContinueInput continues a branch. A nil Agent reuses the config of the
// branch's last run; a selection is resolved as for a send. SwitchChannel
// and Channel record where a continue starts on the branch's route chain.
type ContinueInput struct {
	Branch        kernel.BranchID
	Key           domain.AdmitKey
	Agent         *AgentSelection
	Mount         *kernel.MachineID
	SwitchChannel bool
	Channel       string
}

// ContinueWith starts a run with no new message on a branch whose last run
// was stopped, failed or ran out of budget.
func (a *Admission) ContinueWith(ctx context.Context, p kernel.Principal, in ContinueInput) (AdmitOutput, error) {
	return a.admit(ctx, admission{owner: p.Owner, target: domain.ExistingBranch(in.Branch), kind: domain.KindContinue,
		key: in.Key, agent: in.Agent, mount: in.Mount, switchChannel: in.SwitchChannel, channel: in.Channel})
}

// ContinueRun is ContinueWith reusing the last run's config.
func (a *Admission) ContinueRun(ctx context.Context, p kernel.Principal, b kernel.BranchID, key domain.AdmitKey) (AdmitOutput, error) {
	return a.ContinueWith(ctx, p, ContinueInput{Branch: b, Key: key})
}

// CompactInput manually compacts Branch's history without adding a user message.
// A nil Agent reuses the config of the branch's last run.
type CompactInput struct {
	Branch kernel.BranchID
	Key    domain.AdmitKey
	Agent  *AgentSelection
}

// Compact admits a KindCompact run on an idle branch that has an uncompacted
// completed turn to summarize. Busy branches return domain.ErrSlotBusy; branches
// with no compactable prefix return domain.ErrNothingToCompact; pure-image
// models return domain.ErrCompactionUnsupported.
func (a *Admission) Compact(ctx context.Context, p kernel.Principal, in CompactInput) (AdmitOutput, error) {
	return a.admit(ctx, admission{
		owner:  p.Owner,
		target: domain.ExistingBranch(in.Branch),
		kind:   domain.KindCompact,
		key:    in.Key,
		agent:  in.Agent,
	})
}

type admission struct {
	owner       kernel.OwnerID
	target      domain.AdmitTarget
	kind        domain.RunKind
	key         domain.AdmitKey
	message     *msg.Message
	sent        *msg.Message
	clientID    string
	agent       *AgentSelection
	queueIfBusy bool
	// queue stores the message as a pending turn and admits no run.
	queue bool
	// deliver picks the inbox mode when the message is queued.
	deliver inboxdomain.Delivery
	// config, when set, is the run's config as is (a wake chose it).
	config *domain.ConfigSnapshot
	// wokenFor is the newest pending inbox Seq a wake admits for.
	wokenFor int64
	// wakeHead, wakeSeq, wakeConfig record the planned wake head so admission
	// rolls back and replans if the queue head was withdrawn or changed before Tx.
	wakeHead   inboxdomain.ItemID
	wakeSeq    inboxdomain.Seq
	wakeConfig []byte
	isolated   bool
	// mount is the machine the request mounts on the run's branch: nil
	// keeps the mount, "" unmounts. sendMount, when set, is a mount change
	// already prepared when the turn was queued.
	mount         *kernel.MachineID
	sendMount     *envapp.SendMount
	initialEnv    *envapp.InitialBranchEnvInput
	envPolicy     string
	lockEnv       *bool
	switchChannel bool
	channel       string
	shareTargets  []filesapp.FileShareTarget
}

// admit retries once, in every mode, when a concurrent admission won the
// key or the slot: the second pass replays the winner, queues behind it,
// or, when another run holds the slot, reports it busy. A waiting item the
// admission claimed but another Tx changed meanwhile retries too. The
// request is hashed as the client sent it, before any quoted image is
// resolved (resolveQuotes), so a retry is the same request whatever the
// quote resolves to, and a retry of an admitted request replays it before
// anything else is checked.
func (a *Admission) admit(ctx context.Context, in admission) (AdmitOutput, error) {
	hash, sentHash, err := requestHashes(in)
	if err != nil {
		return AdmitOutput{}, err
	}
	out, err := a.admitOnce(ctx, in, hash, sentHash)
	if errors.Is(err, ErrAdmitKeyTaken) || errors.Is(err, domain.ErrSlotBusy) || errors.Is(err, store.ErrVersionConflict) {
		out, err = a.admitOnce(ctx, in, hash, sentHash)
	}
	if errors.Is(err, ErrAdmitKeyTaken) {
		// The retry can itself lose the key. Read the winner without
		// attempting another admission.
		if r, matchErr := a.matchAdmitKey(ctx, in.request(hash, sentHash)); matchErr != nil || r != nil {
			return replayed(r), matchErr
		}
	}
	return out, err
}

type builtAdmission struct {
	plan   AdmissionPlan
	run    *domain.Record
	replay *domain.Record
	queue  bool
}

func (a *Admission) admitOnce(ctx context.Context, in admission, hash, sentHash []byte) (AdmitOutput, error) {
	built, err := a.buildAdmissionPlan(ctx, in, hash, sentHash)
	if err != nil {
		return AdmitOutput{}, err
	}
	if built.replay != nil {
		return replayed(built.replay), nil
	}
	if built.queue {
		return a.commitQueued(ctx, built.plan, in.shareTargets)
	}
	plan, r := built.plan, *built.run
	c, err := a.commitAdmit(ctx, plan, in.shareTargets)
	if errors.Is(err, ErrBranchHeld) && plan.Message != nil {
		if !plan.QueueIfBusy {
			return AdmitOutput{}, fmt.Errorf("%w: %w", domain.ErrSlotBusy, err)
		}
		// The branch's writer key is held with no run active: the message
		// waits in the inbox for the wake its queuing enqueues.
		plan.Run = nil
		return a.commitQueued(ctx, plan, in.shareTargets)
	}
	if err != nil {
		return AdmitOutput{}, err
	}
	if c.Queued {
		return receipt(plan, c), nil
	}
	return AdmitOutput{Run: r.ID, Exec: r.Exec(), Tree: r.Tree, Branch: r.Branch}, nil
}

func (in admission) request(hash, sentHash []byte) domain.AdmitRequest {
	return domain.AdmitRequest{Owner: in.owner, Target: in.target, AdmitKey: in.key, RequestHash: hash, SentHash: sentHash,
		Kind: in.kind, WokenFor: in.wokenFor}
}

func (a *Admission) matchAdmitKey(ctx context.Context, req domain.AdmitRequest) (*domain.Record, error) {
	existing, err := a.runs.ByAdmitKey(ctx, req.Owner, req.AdmitKey)
	if err != nil {
		return nil, err
	}
	return domain.MatchAdmitKey(existing, req)
}

// buildAdmissionPlan performs all read-only validation and identity minting
// outside a write transaction, shared by Admit and AdmitIn.
func (a *Admission) buildAdmissionPlan(ctx context.Context, in admission, hash, sentHash []byte) (builtAdmission, error) {
	req := in.request(hash, sentHash)
	if r, err := a.matchAdmitKey(ctx, req); err != nil || r != nil {
		return builtAdmission{replay: r}, err
	}
	at, active, status, err := a.place(ctx, in.owner, in.target)
	if err != nil {
		return builtAdmission{}, err
	}
	built, err := a.buildAdmissionPlanAt(ctx, in, req, at, active, status, hash, sentHash)
	if err != nil && in.target.Kind == domain.TargetExisting && !status.Deleted && a.access != nil && a.stores.Activity != nil {
		ok, aerr := a.access.Exists(ctx, in.owner, in.target.Branch)
		if aerr != nil {
			return builtAdmission{}, aerr
		}
		if !ok {
			return builtAdmission{}, convdomain.ErrBranchNotFound
		}
	}
	return built, err
}

func (a *Admission) buildAdmissionPlanAt(ctx context.Context, in admission, req domain.AdmitRequest, at domain.Placement, active *domain.Record, status convdomain.BranchStatus, hash, sentHash []byte) (builtAdmission, error) {
	if in.kind == domain.KindCompact {
		if err := domain.CheckSlot(active, status); err != nil {
			return builtAdmission{}, err
		}
		if err := a.checkCompactable(ctx, at.Branch); err != nil {
			return builtAdmission{}, err
		}
	}
	message, err := a.resolveQuotes(ctx, in.owner, in.target, in.message)
	if err != nil {
		return builtAdmission{}, err
	}
	ic, err := a.checkImages(ctx, in.owner, message, in.shareTargets)
	if err != nil {
		return builtAdmission{}, err
	}
	plan := AdmissionPlan{Owner: in.owner, Branch: at.Branch, Tree: at.Tree, Key: in.key, RequestHash: hash, SentHash: sentHash,
		Target: in.target, Message: message, ClientID: in.clientID, QueueIfBusy: in.queueIfBusy, First: a.first,
		WakeHead: in.wakeHead, WakeSeq: in.wakeSeq, WakeConfig: in.wakeConfig}
	if in.deliver != "" {
		if plan.Mode, err = inboxdomain.ModeOf(in.deliver); err != nil {
			return builtAdmission{}, err
		}
	}
	if in.sendMount != nil {
		plan.Mount = in.sendMount
	} else if plan.Mount, err = a.prepareMount(ctx, in); err != nil {
		return builtAdmission{}, err
	}
	if plan.InitialEnv, err = a.prepareInitialEnv(ctx, in); err != nil {
		return builtAdmission{}, err
	}
	hidden := in.config != nil && RecordProps(ctx, nil, domain.Record{Kind: in.kind, Config: *in.config}).Hidden
	if domain.ClientKeyed(in.kind) && !hidden {
		at.Exec = domain.UserRootExec(in.owner, in.key)
		plan.Stop = StopRef{Owner: in.owner, Exec: at.Exec}
	}
	d := domain.SendAdmit
	if in.queueIfBusy {
		if d, err = domain.DecideSend(active, status); err != nil {
			return builtAdmission{}, err
		}
	}
	// A message queued on a busy branch keeps the config its request
	// resolved, for the wake run that may deliver it.
	if req.Config, err = a.configOf(ctx, in, configBranch(in.target, at.Branch), active); err != nil {
		return builtAdmission{}, err
	}
	if in.kind == domain.KindCompact && pureImage(req.Config) {
		return builtAdmission{}, domain.ErrCompactionUnsupported
	}
	// A request naming no agent reuses a stored config (configOf).
	run, err := a.validateRun(ctx, in.owner, req.Config, ic.count, in.agent == nil)
	if err != nil {
		return builtAdmission{}, err
	}
	if ic.fileCount > 0 && len(req.Config.Body) > 0 && (run.pure || run.cfg.Mode != agentdomain.ModeAgent) {
		return builtAdmission{}, fmt.Errorf("%w: file attachments require agent mode", ErrUnsupportedContent)
	}
	if ic.oversizedPixels != nil && !a.canPullAttachments(run.cfg) {
		return builtAdmission{}, ic.oversizedPixels
	}
	anchorNo, err := a.checkRegenerateAnchor(ctx, in.owner, in.target, run)
	if err != nil {
		return builtAdmission{}, err
	}
	if in.target.Kind == domain.TargetRegenerate && in.target.AtNo == 0 && anchorNo > 0 {
		plan.Target.AtNo = anchorNo
	}
	plan.Config = req.Config
	plan.PureImage = run.pure
	plan.Isolated = run.pure || ic.oversizedPixels != nil || in.isolated
	var (
		presetEnvPolicy   string
		presetDefaultLock bool
	)
	if len(req.Config.Body) > 0 {
		if cfg, decErr := agentapp.DecodeRunConfig(req.Config.Body); decErr == nil {
			presetEnvPolicy = cfg.EnvPolicy
			presetDefaultLock = cfg.EffectiveDefaultLockEnv()
		}
	}
	wantsLockedNewTree := in.envPolicy == agentdomain.EnvPolicyIsolated || presetDefaultLock
	if in.lockEnv != nil {
		wantsLockedNewTree = *in.lockEnv
	}
	wantsIsolatedExisting := in.envPolicy == agentdomain.EnvPolicyIsolated || presetEnvPolicy == agentdomain.EnvPolicyIsolated
	if in.target.Kind == domain.TargetNewTree {
		if wantsLockedNewTree {
			if in.mount != nil && *in.mount != "" {
				return builtAdmission{}, envdomain.ErrIsolatedBoundaryRefused
			}
			plan.Boundary = envdomain.IsolatedBoundary("lock-" + string(at.Tree))
		}
		if err := a.checkInitialBoundary(in.owner, plan.Boundary, plan.InitialEnv); err != nil {
			return builtAdmission{}, err
		}
	} else if wantsIsolatedExisting {
		plan.RequireIsolated = true
	}
	// A pure-image turn runs alone, a pure-image run has no round boundary to
	// deliver at, and a >64M-pixel turn relying on cloud_pull runs isolated
	// under its own config: all wait for a run end and never merge into
	// another run's batch.
	if plan.Isolated || active != nil && pureImage(active.Config) {
		plan.Mode = inboxdomain.Queued
	}
	if d == domain.SendEnqueue || in.queue {
		return builtAdmission{plan: plan, queue: true}, nil
	}
	r, err := domain.Admit(req, at, active, status, a.clock.Now())
	if err != nil {
		return builtAdmission{}, err
	}
	plan.SwitchChannel, plan.Channel = in.switchChannel, in.channel
	plan.Run, plan.WorkItemID, plan.RootBranch = &r, kernel.NewID[string]("w"), r.Lineage.RootBranch
	return builtAdmission{plan: plan, run: &r}, nil
}

func (a *Admission) checkCompactable(ctx context.Context, b kernel.BranchID) error {
	if a.stores.Conversation == nil {
		return nil
	}
	h, err := a.stores.Conversation.ReadMessages(ctx, b)
	if err != nil {
		return err
	}
	path := make([]ldomain.PlanItem, len(h.View.Entries))
	for i, e := range h.View.Entries {
		path[i] = ldomain.PlanItemOf(e)
	}
	if ldomain.PrevCut(path, ldomain.SegmentAt(path, h.Segment), len(path)) < 0 {
		return domain.ErrNothingToCompact
	}
	return nil
}

// configOf is the run's config: a continue checks the branch tail can
// continue, before it takes the slot, and with no selection reuses its last
// run's; anything else resolves the selection.
func (a *Admission) configOf(ctx context.Context, in admission, b kernel.BranchID, active *domain.Record) (domain.ConfigSnapshot, error) {
	if in.config != nil {
		return *in.config, nil
	}
	if in.kind == domain.KindContinue {
		last, err := a.runs.Last(ctx, b)
		if err != nil {
			return domain.ConfigSnapshot{}, err
		}
		// A last run that has not ended holds the slot, even when active
		// was read before it was admitted.
		if active == nil && last != nil && !last.Ended() {
			active = last
		}
		tail, err := a.branches.Tail(ctx, b)
		if err != nil {
			return domain.ConfigSnapshot{}, err
		}
		if err := domain.CanContinue(tail, active); err != nil {
			return domain.ConfigSnapshot{}, err
		}
		if in.agent == nil {
			return a.config.ResolveWithLast(ctx, in.owner, b, last)
		}
	}
	if in.kind == domain.KindCompact && in.agent == nil {
		last, err := a.runs.Last(ctx, b)
		if err != nil {
			return domain.ConfigSnapshot{}, err
		}
		if last != nil && !last.Ended() {
			return domain.ConfigSnapshot{}, domain.ErrSlotBusy
		}
		return a.config.ResolveWithLast(ctx, in.owner, b, last)
	}
	return a.config.Resolve(ctx, in.owner, b, in.agent)
}

func (a *Admission) commitAdmit(ctx context.Context, plan AdmissionPlan, shareTargets []filesapp.FileShareTarget) (AdmitCommitted, error) {
	if len(shareTargets) == 0 {
		return a.stores.Admit(ctx, plan)
	}
	var out AdmitCommitted
	err := a.stores.inTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		c, err := a.stores.admitIn(ctx, l, plan)
		if err != nil {
			return err
		}
		if !c.Replayed {
			if err := a.shareFileIDsInTx(ctx, tx, plan.Owner, shareTargets); err != nil {
				return err
			}
		}
		tx.OnCommit(func() { out = c })
		return nil
	})
	return out, err
}

func (a *Admission) commitQueued(ctx context.Context, plan AdmissionPlan, shareTargets []filesapp.FileShareTarget) (AdmitOutput, error) {
	c, err := a.commitAdmit(ctx, plan, shareTargets)
	if err != nil {
		return AdmitOutput{}, err
	}
	return receipt(plan, c), nil
}

// receipt is a queued admission. On an existing branch the request hash
// names it, so a replay's is the plan's; a new tree is minted again on
// each try, so the Tx reports the replayed item's.
func receipt(plan AdmissionPlan, c AdmitCommitted) AdmitOutput {
	out := AdmitOutput{Tree: plan.Tree, Branch: plan.Branch, Item: c.Item, Queued: true, Replayed: c.Replayed}
	if c.Branch != "" {
		out.Tree, out.Branch = c.Tree, c.Branch
	}
	return out
}

// place mints the run's identity and reads the branch it will write. The
// branch a request names, or the tree it forks, must be owner's
// (domain.CheckOwner), checked before anything else is read for it. Fork
// and NewTree write a branch that does not exist yet.
func (a *Admission) place(ctx context.Context, owner kernel.OwnerID, t domain.AdmitTarget) (domain.Placement, *domain.Record, convdomain.BranchStatus, error) {
	at := domain.Placement{Exec: kernel.NewID[kernel.ExecID]("x")}
	switch t.Kind {
	case domain.TargetExisting:
		st, err := branchStatus(ctx, a.branches, owner, t.Branch)
		if err != nil {
			return at, nil, st, err
		}
		// When Stores.Activity is wired, admitIn checks BranchVisible inside
		// the admission Tx (reusing the same activity read for Flush), so the
		// happy path avoids a separate read-only Tx here; error paths in
		// buildAdmissionPlan still check a.access.Exists so hidden branches
		// never leak pre-Tx validation errors.
		if !st.Deleted && a.access != nil && a.stores.Activity == nil {
			ok, err := a.access.Exists(ctx, owner, t.Branch)
			if err != nil {
				return at, nil, st, err
			}
			if !ok {
				return at, nil, st, convdomain.ErrBranchNotFound
			}
		}
		active, err := a.runs.Active(ctx, t.Branch)
		at.Tree, at.Branch = st.Tree, t.Branch
		return at, active, st, err
	case domain.TargetRegenerate:
		st, err := branchStatus(ctx, a.branches, owner, t.Branch)
		if err != nil {
			return at, nil, st, err
		}
		if st.Deleted {
			return at, nil, st, wire.ErrBranchDeleted
		}
		if a.access != nil {
			ok, err := a.access.Exists(ctx, owner, t.Branch)
			if err != nil {
				return at, nil, st, err
			}
			if !ok {
				return at, nil, st, convdomain.ErrBranchNotFound
			}
		}
		if t.Tree != "" && t.Tree != st.Tree {
			return at, nil, st, fmt.Errorf("%w: tree %s is not branch %s's", domain.ErrForbidden, t.Tree, t.Branch)
		}
		at.Tree, at.Branch = st.Tree, kernel.NewID[kernel.BranchID]("b")
	case domain.TargetFork:
		o, err := a.branches.TreeOwner(ctx, t.Tree)
		if err == nil {
			err = domain.CheckOwner(owner, o)
		}
		if err != nil {
			return at, nil, convdomain.BranchStatus{}, fmt.Errorf("tree %s: %w", t.Tree, err)
		}
		if a.access != nil {
			var treeDeleted bool
			if a.stores.Conversation != nil {
				if err := a.stores.Conversation.View(ctx, func(ctx context.Context, r convapp.Reads) error {
					tr, err := r.Trees().Get(ctx, t.Tree)
					if err != nil {
						return err
					}
					treeDeleted = tr.Deleted()
					return nil
				}); err != nil {
					return at, nil, convdomain.BranchStatus{}, err
				}
			}
			if !treeDeleted {
				ok, err := a.access.TreeExists(ctx, owner, t.Tree)
				if err != nil {
					return at, nil, convdomain.BranchStatus{}, err
				}
				if !ok {
					return at, nil, convdomain.BranchStatus{}, convdomain.ErrBranchNotFound
				}
			}
		}
		at.Tree, at.Branch = t.Tree, kernel.NewID[kernel.BranchID]("b")
	case domain.TargetNewTree:
		at.Tree, at.Branch = kernel.NewID[kernel.TreeID]("t"), kernel.NewID[kernel.BranchID]("b")
	default:
		return at, nil, convdomain.BranchStatus{}, fmt.Errorf("%w: target %q", domain.ErrInvalidRun, t.Kind)
	}
	return at, nil, convdomain.BranchStatus{Tree: at.Tree}, nil
}

// configBranch is the branch whose last run a nil selection reuses: a
// regeneration's source branch, else the branch the run writes.
func configBranch(t domain.AdmitTarget, b kernel.BranchID) kernel.BranchID {
	if t.Kind == domain.TargetRegenerate {
		return t.Branch
	}
	return b
}

func replayed(r *domain.Record) AdmitOutput {
	if r == nil {
		return AdmitOutput{}
	}
	return AdmitOutput{Run: r.ID, Exec: r.Exec(), Tree: r.Tree, Branch: r.Branch, Replayed: true}
}

// requestHashes covers the client input only, never the resolved snapshot:
// stored covers Message as stored (its images by blob key), and sent
// covers Sent when it differs from Message (before inline images were
// stored).
func requestHashes(in admission) (stored, sent []byte, err error) {
	stored, err = hashRequestMessage(in, in.message)
	if err != nil || in.sent == nil || in.sent == in.message {
		return stored, nil, err
	}
	sent, err = hashRequestMessage(in, in.sent)
	if err != nil {
		return nil, nil, err
	}
	if bytes.Equal(sent, stored) {
		sent = nil
	}
	return stored, sent, nil
}

func hashRequestMessage(in admission, m *msg.Message) ([]byte, error) {
	b, err := json.Marshal(struct {
		Kind          domain.RunKind
		Target        domain.AdmitTarget
		Message       *msg.Message
		ClientID      string `json:",omitempty"`
		Agent         *AgentSelection
		InitialEnv    *envapp.InitialBranchEnvInput `json:",omitempty"`
		EnvPolicy     string                        `json:",omitempty"`
		LockEnv       *bool                         `json:",omitempty"`
		SwitchChannel bool                          `json:",omitempty"`
		Channel       string                        `json:",omitempty"`
	}{in.kind, in.target, m, in.clientID, in.agent, in.initialEnv, in.envPolicy, in.lockEnv, in.switchChannel, in.channel})
	if err != nil {
		return nil, fmt.Errorf("run: hash request: %w", err)
	}
	h := sha256.Sum256(b)
	return h[:], nil
}

// branchStatus is b's status; a branch owner does not own is
// domain.ErrForbidden, deleted or not.
func branchStatus(ctx context.Context, r BranchReader, owner kernel.OwnerID, b kernel.BranchID) (convdomain.BranchStatus, error) {
	st, err := r.Status(ctx, b)
	if err != nil {
		return convdomain.BranchStatus{}, err
	}
	if err := domain.CheckOwner(owner, st.Owner); err != nil {
		return convdomain.BranchStatus{}, fmt.Errorf("%w: branch %s", err, b)
	}
	return st, nil
}
