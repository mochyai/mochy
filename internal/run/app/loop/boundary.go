package loop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/inject"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// boundary runs the steps that need no model call (Dispatch, Claim) and
// returns the first step that does (with its pure CompiledPlan ready), or
// one that ends the agent.
func (a *attempt) boundary(ctx context.Context) (domain.Step, *domain.CompiledPlan, error) {
	for {
		if ctx.Err() != nil {
			return domain.Step{}, nil, context.Cause(ctx)
		}
		if draining(a.in.Drain) {
			return domain.Step{}, nil, ErrYield
		}
		a.mu.Lock()
		if len(a.view.Open) == 0 && a.deferredFail != nil {
			err := a.deferredFail
			a.deferredFail = nil
			a.mu.Unlock()
			return domain.Step{}, nil, err
		}
		a.mu.Unlock()
		policy, err := a.resolvePathPolicy(ctx)
		if err != nil {
			return domain.Step{}, nil, fmt.Errorf("resolve path policy: %w", err)
		}
		desiredSnaps, activeTraits := a.selectTools(policy)
		a.mu.Lock()
		a.activeTraits = activeTraits
		a.mu.Unlock()

		pending, presets, activeContrib, execEnv, gateErr, err := a.readBoundary(ctx, desiredSnaps)
		if err != nil {
			return domain.Step{}, nil, err
		}
		a.mu.Lock()
		s := a.nextStep(pending)
		if s.Kind == domain.StepDispatch {
			if len(s.Calls) > 0 {
				a.sendNow = a.d.batches.begin(a.spec.Exec, a.spec.Lease.Gen)
			}
			err = a.prepare(ctx, s.Calls, nil, policy)
		}
		a.mu.Unlock()
		switch {
		case err != nil:
			a.endBatch()
			return domain.Step{}, nil, err
		case s.Kind == domain.StepDispatch:
			err = a.runAll(ctx, s.Calls)
			a.endBatch()
		case s.Kind == domain.StepClaim:
			err = a.claim(ctx, s.Claim)
		case s.Kind == domain.StepCall:
			plan, rerr := a.prepareCall(ctx, desiredSnaps, presets, activeContrib, execEnv, gateErr)
			if rerr == nil {
				return s, &plan, nil
			}
			err = rerr
		default:
			return s, nil, nil
		}
		if err != nil && !errors.Is(err, ErrInputsChanged) {
			return domain.Step{}, nil, err
		}
	}
}

func draining(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// nextStep decides the boundary step under a.mu, running proactive compaction
// planning only when NextStep would otherwise issue a model call.
func (a *attempt) nextStep(pending []domain.InputItem) domain.Step {
	s := domain.NextStep(a.view, domain.StepInput{
		Pending:    pending,
		Dispatched: a.dispatched,
		LastStop:   a.lastStop,
		LastFinish: a.lastFinish,
		EmptyTurn:  a.emptyTurn,
		Overflow:   a.overflow,
	})
	if s.Kind == domain.StepCall && !a.isPureImage() && a.spec.Config.CompactionThreshold > 0 {
		path := a.path(len(a.entries))
		if keep := domain.PlanProactiveCompaction(a.timeline(), path, a.segment, a.spec.Config.CompactionThreshold, a.spec.Config.Mode); keep > 0 {
			return domain.Step{Kind: domain.StepCompact, Keep: keep}
		}
	}
	return s
}

// readBoundary reads claimable inbox items and, on the same read-only DB
// snapshot when pending is empty and NextStep is StepCall, live saved-agent
// presets (when Agent is active), active EpochContributors, and the branch
// execution environment. gateErr is non-fatal when gate evaluation fails transiently.
func (a *attempt) readBoundary(ctx context.Context, desiredSnaps []wire.ToolSnapshot) ([]domain.InputItem, []wire.PresetSummary, []inject.EpochContributor, *wire.ExecEnvState, error, error) {
	if a.isPureImage() {
		return nil, nil, nil, nil, nil, nil
	}
	needPresets := a.d.p.Catalog != nil && hasToolSnapshot(desiredSnaps, domain.ToolAgent)
	needEpochGate := len(a.d.epochContrib) > 0
	allowNativeFS := toolsdomain.FSPermissions(a.spec.Config.Selection, a.d.p.CloudSpace != nil).AllowNativeFS
	needExecEnv := !a.spec.Hidden && hasExecEnvSurface(desiredSnaps, allowNativeFS) && a.d.p.EnvBranches != nil && a.d.p.EnvResolver != nil && a.spec.Branch != ""
	if a.d.p.DB == nil {
		pending, err := a.pending(ctx)
		if err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("pending inputs: %w", err)
		}
		var (
			active  []inject.EpochContributor
			execEnv *wire.ExecEnvState
			gateErr error
		)
		if len(pending) == 0 && (needEpochGate || needExecEnv) {
			a.mu.Lock()
			step := a.nextStep(pending)
			a.mu.Unlock()
			if step.Kind == domain.StepCall {
				if needEpochGate {
					active, gateErr = a.activeEpochContributors(ctx, nil)
				}
				if needExecEnv {
					e, _, err := a.d.p.EnvBranches.Get(ctx, a.spec.Branch)
					execEnv = a.describeExecEnv(ctx, e, err)
				}
			}
		}
		return pending, nil, active, execEnv, gateErr, nil
	}
	var (
		pending []domain.InputItem
		presets []wire.PresetSummary
		active  []inject.EpochContributor
		execEnv *wire.ExecEnvState
		envErr  error
		gateErr error
	)
	err := a.d.p.DB.Read(ctx, func(ctx context.Context, sn store.Snapshot) error {
		pending, presets, active, execEnv, envErr, gateErr = nil, nil, nil, nil, nil, nil
		items, err := a.d.p.Inputs.ClaimableAt(sn, a.spec.Branch, inboxdomain.RoundBoundary)
		if err != nil {
			return fmt.Errorf("pending inputs: %w", err)
		}
		pending = inputItemsOf(items)
		if len(pending) > 0 || (!needPresets && !needEpochGate && !needExecEnv) {
			return nil
		}
		a.mu.Lock()
		step := a.nextStep(pending)
		a.mu.Unlock()
		if step.Kind != domain.StepCall {
			return nil
		}
		if needPresets {
			list, err := a.d.p.Catalog.ListPresetsAt(sn, a.spec.Owner)
			if err != nil {
				return fmt.Errorf("list presets: %w", err)
			}
			presets = list
		}
		if needEpochGate {
			active, gateErr = a.activeEpochContributors(ctx, sn)
		}
		if needExecEnv {
			var branchEnv *envdomain.BranchEnv
			branchEnv, _, envErr = a.d.p.EnvBranches.GetIn(sn, a.spec.Branch)
			if envErr == nil && branchEnv != nil {
				var view envapp.ExecutionContext
				view, envErr = a.d.p.EnvResolver.ExecutionContextAt(ctx, sn, branchEnv)
				if envErr == nil {
					execEnv = execEnvStateOf(view, branchEnv.EnvLocked())
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	return pending, presets, active, a.recordExecEnv(ctx, execEnv, envErr), gateErr, nil
}

// prepareCall runs the Reconciler against live runtime state, batches any
// Epoch/Delta, FileNotice, and run-start contributor (TodoReminder) nodes plus
// new CAS tool snapshots into one fenced boundary Tx, then compiles the pure
// model request plan from committed history alone.
func (a *attempt) prepareCall(ctx context.Context, desiredSnaps []wire.ToolSnapshot, presets []wire.PresetSummary, activeContrib []inject.EpochContributor, execEnv *wire.ExecEnvState, gateErr error) (domain.CompiledPlan, error) {
	if a.isPureImage() {
		a.mu.Lock()
		path := a.path(len(a.entries))
		a.mu.Unlock()
		mc := domain.PlanModel(path, nil, domain.CurrentEpoch(path))
		return domain.CompiledPlan{Body: mc.Body}, nil
	}
	var skills []wire.SkillSummary
	var unresolvedSkills []string
	if hasToolSnapshot(desiredSnaps, toolsdomain.ToolActivateSkill) {
		var err error
		skills, unresolvedSkills, err = a.liveSkills(ctx)
		if err != nil {
			return domain.CompiledPlan{}, err
		}
	}
	var imageModels []wire.ImageModelSummary
	var imageModelsLoaded bool
	if hasToolSnapshot(desiredSnaps, toolsdomain.ToolGenerateImage) {
		var err error
		imageModels, imageModelsLoaded, err = a.liveImageModels(ctx)
		if err != nil {
			return domain.CompiledPlan{}, err
		}
	}
	var cloudSpace wire.CloudSpaceState
	if domain.HasActiveCloudSurface(desiredSnaps) {
		var err error
		cloudSpace, err = a.liveCloudSpace(ctx)
		if err != nil {
			return domain.CompiledPlan{}, err
		}
	} else if a.d.hostScope != "" {
		cloudSpace = wire.CloudSpaceState{HostScope: a.d.hostScope}
	}
	webMonth := a.d.clock.Now().Format("January 2006")

	a.mu.Lock()
	timeline := a.timeline()
	seg := a.segment
	snaps := maps.Clone(a.snapshots)
	a.mu.Unlock()

	folded := domain.FoldContext(timeline)
	if len(unresolvedSkills) > 0 {
		skills = mergeUnresolvedSkills(skills, folded.Skills, unresolvedSkills)
	}
	if !imageModelsLoaded && hasToolSnapshot(desiredSnaps, toolsdomain.ToolGenerateImage) {
		imageModels = folded.ImageModels
	}
	gateFailed := len(a.d.epochContrib) > 0 && gateErr != nil
	readOnly := !hasToolSnapshot(desiredSnaps, toolsdomain.ToolWrite) && !hasToolSnapshot(desiredSnaps, toolsdomain.ToolEdit)
	var memScope domain.MemoryScope
	if gateFailed {
		// Transient gate failure in readBoundary: preserve the entire folded
		// memory scope so preset/tool switches do not trigger a spurious rebake,
		// while HideMemory omits memory until settings can be verified again.
		memScope = folded.Memory
	} else {
		memScope = domain.ResolveMemoryScope(
			a.spec.Config.Mode, folded, len(activeContrib) > 0, a.spec.Config.MemorySections, readOnly,
		)
	}
	fsPerms := toolsdomain.FSPermissions(a.spec.Config.Selection, a.d.p.CloudSpace != nil)
	var callExecEnv *wire.ExecEnvState
	if !a.spec.Hidden && hasExecEnvSurface(desiredSnaps, fsPerms.AllowNativeFS) {
		callExecEnv = execEnv
	}
	env := wire.EnvState{
		Skills:      skills,
		SavedAgents: presets,
		ImageModels: imageModels,
		CloudSpace:  cloudSpace,
		ExecEnv:     callExecEnv,
		WebMonth:    webMonth,
	}
	memScope.ApplyTo(&env)
	recIn := domain.ReconcileInput{
		Entries:           timeline,
		Segment:           seg,
		Mode:              a.spec.Config.Mode,
		Snapshots:         snaps,
		DesiredTools:      desiredSnaps,
		Instructions:      a.spec.Config.Instructions,
		ModelInstructions: a.spec.Config.ModelInstructions,
		Env:               env,
		ReadCloudOff:      !fsPerms.AllowSpaceFS,
		Policy:            a.d.rebake,
	}
	reason, open := domain.NeedsEpoch(folded, recIn)
	var skillsErr error
	if open && seg != nil && hasToolSnapshot(desiredSnaps, toolsdomain.ToolActivateSkill) {
		recIn.CompactedSkills, skillsErr = a.loadCompactedSkills(ctx, timeline, seg)
	}
	var res domain.ReconcileResult
	switch {
	case !open:
		res = domain.PlanDelta(folded, recIn)
	case skillsErr != nil && folded.SegmentID == seg.ID && reason != wire.EpochReasonCompatVersion:
		// Only the current epoch shows, and it already carries this
		// segment's recovered skills: opening one on a partial load would
		// drop the bodies the store failed to return. Keep it for this
		// call and decide again at the next boundary, emitting only a
		// ModelInstructions Delta if supplemental model instructions
		// changed (never recording env state that would silence the
		// pending rebake). A compat epoch cannot wait, as the declared
		// schemas no longer match the tools; if memory was disabled,
		// CompileContext hides MemoryFragments for this call without
		// dropping the epoch's recovered skills.
		res = domain.PlanModelInstructionsDelta(folded, recIn.ModelInstructions)
	default:
		switch {
		case gateFailed:
			// Settings could not be verified: open without memory so recovery
			// rebakes cleanly once settings are readable again.
			domain.MemoryScope{}.ApplyTo(&recIn.Env)
			reason, open = domain.NeedsEpoch(folded, recIn)
		case memScope.Enabled:
			names := make([]string, 0, len(desiredSnaps))
			for _, sn := range desiredSnaps {
				names = append(names, sn.Name)
			}
			var memFailed bool
			recIn.MemoryFragments, memFailed = a.epochFragments(ctx, a.d.p.CloudSpace != nil, names, recIn.Env, activeContrib)
			if memFailed {
				// A contributor failed transiently: clear persisted memory scope
				// so recovery retries later, and re-check NeedsEpoch so a
				// sustained outage reuses an existing memory-free Epoch instead
				// of rebaking every turn.
				domain.MemoryScope{}.ApplyTo(&recIn.Env)
				reason, open = domain.NeedsEpoch(folded, recIn)
			}
		}
		if !open {
			res = domain.PlanDelta(folded, recIn)
		} else {
			if a.d.p.Tools != nil {
				recIn.LookupFallback = a.d.p.Tools.Snapshot
			}
			res = domain.OpenEpoch(folded, reason, recIn)
		}
	}

	var extra []wire.Entry
	if res.Kind != domain.ReconcileNoop && res.Entry != nil {
		extra = append(extra, res.Entry)
	}
	if noticeNode, ok := a.checkFileNotices(ctx); ok {
		extra = append(extra, noticeNode)
	}
	contribNodes := a.boundaryContrib(ctx, res.Folded.ActiveTools(), timeline)
	extra = append(extra, NodeEntries(contribNodes)...)

	if len(extra) > 0 || len(res.NewSnapshots) > 0 {
		a.mu.Lock()
		w := a.write()
		a.mu.Unlock()
		got, err := a.d.w.CommitBoundary(ctx, w, domain.ClaimPlan{}, extra, res.NewSnapshots, nil)
		if err != nil {
			return domain.CompiledPlan{}, fmt.Errorf("commit boundary: %w", err)
		}
		a.mu.Lock()
		a.head = got.Head
		a.pendingContrib = nil
		a.mergeSnapshots(res.NewSnapshots)
		if err := a.applyAll(got.Entries); err != nil {
			a.mu.Unlock()
			return domain.CompiledPlan{}, err
		}
		if d, ok := wire.ContextDeltaOf(res.Entry); res.Kind == domain.ReconcileEpoch || ok && d.SetInstructions != nil {
			a.emitContextState(res.Folded.InstructionsHash, res.Folded.EpochHasMemory)
		}
		if res.Kind == domain.ReconcileDelta {
			a.emitSkillNotice(got.Entries)
		}
		a.mu.Unlock()
	}

	a.mu.Lock()
	plan, err := domain.CompileContext(domain.CompileInput{
		Entries:    a.timeline(),
		Segment:    a.segment,
		Snapshots:  a.snapshots,
		Mode:       a.spec.Config.Mode,
		HideMemory: a.shouldHideMemory(res.Folded, memScope, gateErr),
	})
	a.mu.Unlock()
	if err != nil {
		return domain.CompiledPlan{}, fmt.Errorf("compile context: %w", err)
	}
	a.warmImageSizes(ctx, &plan)
	return plan, nil
}

func hasExecEnvSurface(snaps []wire.ToolSnapshot, allowNativeFS bool) bool {
	for _, s := range snaps {
		switch s.Name {
		case toolsdomain.ToolExecCommand, toolsdomain.ToolEnvironment, toolsdomain.ToolPreview, toolsdomain.ToolMonitor:
			return true
		case toolsdomain.ToolRead, toolsdomain.ToolWrite, toolsdomain.ToolEdit, toolsdomain.ToolDelete,
			toolsdomain.ToolGlob, toolsdomain.ToolGrep, toolsdomain.ToolTree, toolsdomain.ToolCopy, toolsdomain.ToolMove:
			if allowNativeFS {
				return true
			}
		}
	}
	return false
}

func (a *attempt) describeExecEnv(ctx context.Context, e *envdomain.BranchEnv, err error) *wire.ExecEnvState {
	if e == nil && err == nil {
		return nil
	}
	var next *wire.ExecEnvState
	if err == nil {
		next, err = a.execEnvState(ctx, e)
	}
	return a.recordExecEnv(ctx, next, err)
}

func (a *attempt) recordExecEnv(ctx context.Context, next *wire.ExecEnvState, err error) *wire.ExecEnvState {
	if next == nil && err == nil {
		return nil
	}
	if err == nil {
		a.mu.Lock()
		a.execEnv = next.Clone()
		a.mu.Unlock()
		return next
	}
	if !errors.Is(err, store.ErrNotFound) {
		a.d.log.WarnContext(ctx, "loop: read execution environment failed; keeping previous state",
			"branch", a.spec.Branch, "err", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.execEnv.Clone()
}

func (a *attempt) execEnvState(ctx context.Context, e *envdomain.BranchEnv) (*wire.ExecEnvState, error) {
	view, err := a.d.p.EnvResolver.ExecutionContext(ctx, e)
	if err != nil {
		return nil, err
	}
	return execEnvStateOf(view, e.EnvLocked()), nil
}

func execEnvStateOf(view envapp.ExecutionContext, locked bool) *wire.ExecEnvState {
	target := view.Target
	out := &wire.ExecEnvState{
		FocusID: target.ID, FocusName: target.Name, FocusKind: target.Kind, Predicted: view.Predicted,
		OS: target.OS, Arch: target.Arch, Shell: target.Shell, WorkDir: target.WorkDir, Image: target.Image,
		CreateKind: view.CreateKind, EnvLocked: locked, NoSandbox: view.NoSandbox,
	}
	for _, ref := range view.Approved {
		out.Mounted = append(out.Mounted, wire.MountedEnv{Kind: ref.Kind, ID: ref.ID, Name: ref.Name})
	}
	return out
}

func mergeUnresolvedSkills(resolved, folded []wire.SkillSummary, unresolved []string) []wire.SkillSummary {
	out := slices.Clone(resolved)
	for _, f := range folded {
		if slices.Contains(unresolved, f.Name) &&
			!slices.ContainsFunc(out, func(s wire.SkillSummary) bool { return s.Name == f.Name }) {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b wire.SkillSummary) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// runAll dispatches calls on goroutines governed by the batch's segmented
// concurrency barrier (prepare/waitGate), matching eino's tool dispatch.
func (a *attempt) runAll(ctx context.Context, keys []domain.CallKey) error {
	var wg sync.WaitGroup
	errs := make([]error, len(keys))
	for i, k := range keys {
		wg.Go(func() {
			_, errs[i] = a.runCall(ctx, k)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// claim appends the pending inputs in one fenced Tx.
func (a *attempt) claim(ctx context.Context, p domain.ClaimPlan) error {
	if len(p.Items) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ages := domain.MonitorTaskAge(a.timeline(), a.segment)
	got, err := a.d.w.ClaimInputs(ctx, a.write(), p, nil, ages)
	if err != nil {
		return fmt.Errorf("claim inputs: %w", err)
	}
	a.head = got.Head
	return a.applyAll(got.Entries)
}

// boundaryContrib asks boundary contributors with FirstOfRun=true at the
// run's first boundary, and with FirstOfRun=false at a later boundary where
// user turns grew since the last ask. A boundary retried on ErrInputsChanged
// reuses the cached nodes instead of asking twice.
func (a *attempt) boundaryContrib(ctx context.Context, activeTools []wire.ToolRef, timeline []wire.PathEntry) []wire.Node {
	if len(a.d.contrib) == 0 {
		return nil
	}
	users := countUserTurns(timeline)
	a.mu.Lock()
	first, seen := a.view.First(), a.contribSeen
	cached := slices.Clone(a.pendingContrib)
	a.mu.Unlock()
	switch {
	case seen < 0 && !first, seen >= 0 && first:
		// An attempt resuming past round 1 takes the turns so far as seen;
		// so does a retried first boundary for the turns it claimed, which
		// arrived before the first model call.
		a.mu.Lock()
		a.contribSeen = users
		a.mu.Unlock()
		return cached
	case !first && users <= seen:
		return cached
	}
	nodes := a.contribute(ctx, first, activeToolNames(activeTools), timeline)
	a.mu.Lock()
	a.contribSeen = users
	a.pendingContrib = nodes
	a.mu.Unlock()
	return nodes
}

func countUserTurns(timeline []wire.PathEntry) int {
	n := 0
	for _, e := range timeline {
		nd, ok := e.Entry.(wire.Node)
		if ok && !nd.Superseded && nd.Role == wire.RoleUser && !wire.IsNotice(nd.Display) {
			n++
		}
	}
	return n
}

// contribute asks every injector for in-place boundary nodes. A contributor
// that fails is logged and skipped.
func (a *attempt) contribute(ctx context.Context, firstOfRun bool, toolNames []string, timeline []wire.PathEntry) []wire.Node {
	var segUpTo wire.NodeRef
	a.mu.Lock()
	if a.segment != nil {
		segUpTo = a.segment.UpTo
	}
	a.mu.Unlock()
	req := inject.Req{Owner: a.spec.Owner, Tree: a.spec.Tree, Branch: a.spec.Branch, Run: a.spec.Run, RunExec: a.spec.Exec,
		FirstOfRun: firstOfRun, Mode: a.spec.Config.Mode, Tools: toolNames, Entries: timeline, SegmentUpTo: segUpTo}
	var contrib []wire.Node
	for _, c := range a.d.contrib {
		ns, err := c.Contribute(ctx, req)
		if err != nil {
			a.d.log.WarnContext(ctx, "contributor failed; skipped", "run", a.spec.Run, "err", err)
			continue
		}
		for _, n := range ns {
			if n.ID == "" {
				n.ID = a.d.newNode()
			}
			n.Origin.Run = a.spec.Run
			contrib = append(contrib, n)
		}
	}
	return contrib
}
