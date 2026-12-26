package loop

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/cloudwego/eino/schema"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/obs"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// TextUnknownTool is the result of a call to a tool the selection lacks.
const TextUnknownTool = "There is no tool with this name."

// TextBackground is the receipt of a call that went to the background
// without one of its own.
const TextBackground = "The tool call continues in the background; its result will arrive later."

// runCall dispatches committed call k and records how it ended. It returns
// the text eino hands the model's state; the next boundary rebuilds the
// messages from history, so a parked call's empty text is never sent.
func (a *attempt) runCall(ctx context.Context, k domain.CallKey) (text string, err error) {
	g, end := a.takeGate(k)
	defer func() {
		if r := recover(); r != nil {
			a.d.log.ErrorContext(ctx, "runCall panic", "run", a.spec.Run, "call", k,
				"panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("runCall panic: %v", r)
		}
		if err != nil {
			a.setBatchErr(err)
		}
		end()
	}()

	if err = a.waitGate(ctx, g); err != nil {
		return "", err
	}

	c, ok, rawTraits, active, closedText, isClosed, preAdopted, timeline := a.callSetup(k)
	if !ok {
		return "", fmt.Errorf("%w: %v", domain.ErrUnknownToolCall, k)
	}
	if isClosed {
		return closedText, nil
	}
	// Adopt the segment before any call in it (including inactive/deferred calls)
	// commits results, so ExpectedSeq cannot drift against AdoptExecs.
	if g != nil {
		if err = a.adoptSegment(ctx, g.seg); err != nil {
			return "", err
		}
	}
	if !active {
		return a.runInactive(ctx, k, c, preAdopted, timeline)
	}

	// A stop can arrive while the segment is taking its leases.
	if err := context.Cause(ctx); err != nil {
		return "", err
	}
	policy, err := a.resolvePathPolicy(ctx)
	if err != nil {
		return "", fmt.Errorf("resolve path policy: %w", err)
	}
	exec := a.exec(k)
	sc := a.callScope(k, c, rawTraits, exec)
	if c.Name == toolsdomain.ToolGenerateImage {
		defer a.endImageGen(k)
	}
	sc.PathPolicy = policy
	o, err := a.invokeTool(ctx, toolrt.Invocation{Scope: sc, Name: c.Name, Args: c.Args})
	if err != nil {
		return "", fmt.Errorf("tool %s: %w", c.Name, err)
	}
	act, err := domain.ClassifyDispatch(k, domain.TraitsOf(rawTraits), domain.DispatchOutcome{IsError: o.IsError, Spill: o.Spill, Deferred: o.Deferred})
	if err != nil {
		return "", err
	}
	// A stopped call's result, its output so far, arrives on a cancelled
	// ctx; it is recorded on a detached one, still fenced by the lease.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	media, err := a.resultMedia(sctx, string(exec), o.Result)
	if err == nil {
		text, err = a.settle(sctx, act, o, media)
	}
	if o.Release != nil && final(err) {
		a.releaseTool(sctx, c.Name, exec, o.Release)
	}
	if err == nil {
		return text, nil
	}
	if o.Deferred != nil && o.Deferred.Kind == tool.DeferBackground {
		a.d.p.Tools.AbortDetached(exec)
	}
	return "", err
}

func (a *attempt) callSetup(k domain.CallKey) (c callInfo, ok bool, rawTraits tool.Traits, active bool, closedText string, isClosed bool, preAdopted bool, timeline []wire.PathEntry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, ok = a.calls[k]
	if !ok {
		return
	}
	closedText, isClosed = a.preClosed[k]
	if isClosed {
		return
	}
	rawTraits, active = a.activeTraits[c.Name]
	if a.declared != nil && !a.declared[c.Name] {
		active = false
	}
	rawTraits = toolsdomain.CallTraits(c.Name, c.Args, rawTraits)
	if !active {
		preAdopted = a.preAdopted[k]
		timeline = a.timeline()
	}
	return
}

func (a *attempt) runInactive(ctx context.Context, k domain.CallKey, c callInfo, preAdopted bool, timeline []wire.PathEntry) (string, error) {
	text := TextUnknownTool
	if domain.FoldContext(timeline).HasTool(c.Name) {
		text = domain.TextToolDisabled
	}
	if preAdopted {
		if err := a.adoptExternal(ctx, []ExecStart{{Key: k, Exec: a.exec(k), Name: c.Name, Call: c.WireID}}); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.resultWrite(k, text, true, nil)
	_, err := a.recordLocked(ctx, w)
	return text, err
}

func (a *attempt) callScope(k domain.CallKey, c callInfo, rawTraits tool.Traits, exec kernel.ExecID) toolrt.Scope {
	a.mu.Lock()
	defer a.mu.Unlock()
	lease, held := a.execLeases[exec]
	world, sendNow := a.world, a.sendNow
	if !callNeedsWorld(c.Name, rawTraits, c.Args) && a.priorEnvSwitchUnresolved(k) {
		world = nil
	}
	sc := toolrt.Scope{Owner: a.spec.Owner, Run: a.spec.Run, RootRun: a.spec.RootRun, ParentRun: a.spec.ParentRun, RunExec: a.spec.Exec, Branch: a.spec.Branch,
		Tree: a.spec.Tree, Exec: exec, Pos: k.Pos(), Call: c.WireID, Model: a.spec.Config.Model, Selection: a.spec.Config.Selection,
		World: envapp.CallWorld(world), Emit: noEmit{}, Files: a.fileContext()}
	if c.Name == toolsdomain.ToolGenerateImage {
		// The run's cap counts the calls in flight beside this one.
		sc.ImageGenUsed = a.imageGenUsedLocked()
		a.inFlightImageGen[k] = true
	}
	if c.Name == toolsdomain.ToolUpdatePlan {
		sc.Todos = toolsdomain.FoldTodosBefore(a.timeline(), k.Node, k.Ordinal)
	}
	// The exec key is not renewed: it follows this process's liveness row, and
	// ctx, derived from the attempt's Hold, ends the call when the process
	// stops itself.
	if held {
		sc.Lease, sc.Emit, sc.YieldNow, sc.Drain = &lease, a.d.p.Execs.Emitter(lease, exec), sendNow, a.in.Drain
	}
	return sc
}

func (a *attempt) releaseTool(ctx context.Context, name string, exec kernel.ExecID, release func(context.Context)) {
	defer func() {
		if r := recover(); r != nil {
			a.d.log.ErrorContext(ctx, "tool release panic", "run", a.spec.Run, "tool", name, "exec", exec,
				"panic", r, "stack", string(debug.Stack()))
		}
	}()
	release(ctx)
}

// final reports whether a call whose result record ended with err is never
// dispatched again: its result committed, or the run's stop or the
// branch's deletion refused it. Any other failure leaves the call to the
// next attempt, which reattaches to its process.
func final(err error) bool {
	return err == nil || errors.Is(err, execdomain.ErrStopped) || errors.Is(err, ErrBranchDeleted)
}

// invokeTool runs the call. A panic in tool code ends only this call, with
// an error result; the process and the calls beside it go on.
func (a *attempt) invokeTool(ctx context.Context, inv toolrt.Invocation) (o toolrt.Outcome, err error) {
	ctx, span := a.d.tracer.Start(ctx, "tool."+inv.Name, obs.SpanKindInternal,
		obs.String("mochy.tool.name", inv.Name),
		obs.String("mochy.exec.id", string(inv.Scope.Exec)),
	)
	defer func() {
		if r := recover(); r != nil {
			a.d.log.ErrorContext(ctx, "tool panic", "run", a.spec.Run, "tool", inv.Name, "exec", inv.Exec,
				"panic", r, "stack", string(debug.Stack()))
			o, err = toolrt.ErrorOutcome(fmt.Errorf("tool %s panicked: %v", inv.Name, r)), nil
		}
		span.SetAttrs(
			obs.Bool("mochy.tool.is_error", o.IsError),
			obs.Bool("mochy.tool.deferred", o.Deferred != nil),
		)
		if err == nil && o.IsError {
			span.Fail("tool_error")
		}
		span.End(err)
	}()
	return a.d.exec(ctx, inv)
}

// imageGenUsedLocked counts committed generate_image tool results already
// recorded for this run plus any concurrent in-flight generate_image calls in
// the current round, giving multi-instance crash-exact per-run cap enforcement.
// Caller holds mu.
func (a *attempt) imageGenUsedLocked() int {
	n := len(a.inFlightImageGen)
	for _, e := range a.entries {
		nd, ok := e.Entry.(wire.Node)
		if !ok || nd.Role != wire.RoleTool || nd.Origin.Run != a.spec.Run {
			continue
		}
		if res, ok := nd.Result(); ok && res.Name == toolsdomain.ToolGenerateImage {
			n++
		}
	}
	return n
}

// endImageGen takes generate_image call k out of flight.
func (a *attempt) endImageGen(k domain.CallKey) {
	a.mu.Lock()
	delete(a.inFlightImageGen, k)
	a.mu.Unlock()
}

// resolvePathPolicy computes the per-run PathPolicy placed on toolrt.Scope.
// Base policy comes from AttemptSpec.PathPolicy (when set) or the Driver's
// PathPolicyResolver (fail-closed on error). For non-hidden runs, live
// env_locked fencing (space:/ readable, space:/ writes denied in ValidateWrite
// and fenced via FOR SHARE in Commit) is merged with base while chaining all
// hooks from both policies.
func (a *attempt) resolvePathPolicy(ctx context.Context) (*toolrt.PathPolicy, error) {
	var (
		base *toolrt.PathPolicy
		err  error
	)
	if a.spec.PathPolicy != nil {
		base = a.spec.PathPolicy
	} else if a.d.pathPolicy != nil {
		base, err = a.d.pathPolicy.ResolvePathPolicy(ctx, toolrt.PathPolicyReq{
			Owner:      a.spec.Owner,
			Tree:       a.spec.Tree,
			Branch:     a.spec.Branch,
			Run:        a.spec.Run,
			SourceKind: a.spec.SourceKind,
			SourceID:   a.spec.SourceID,
			Hidden:     a.spec.Hidden,
		})
		if err != nil {
			return nil, err
		}
	}
	if a.spec.Hidden {
		return base, nil
	}
	overlay := EnvLockPathPolicy(a.spec.Branch, a.d.p.EnvBranches, a.d.p.EnvBinder, a.spec.Isolated)
	return MergePathPolicies(base, overlay), nil
}

// EnvLockPathPolicy builds the live fenced PathPolicy for branch environment
// lock: all space:/ reads remain allowed, while space:/ writes/deletes/pushes
// check live EnvLocked in ValidateWrite and acquire a shared row lock on
// environment_branches (Step 2, before files Step 3) inside Commit(ctx, tx).
// When neither live repo nor binder is wired, staticLocked falls back to a
// static DenyWrite on space:/.
func EnvLockPathPolicy(branch kernel.BranchID, branches envapp.BranchEnvRepo, binder envapp.Binder, staticLocked bool) *toolrt.PathPolicy {
	if branches == nil && binder == nil {
		if !staticLocked {
			return nil
		}
		return &toolrt.PathPolicy{
			DenyWrite: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ""}},
		}
	}
	return &toolrt.PathPolicy{
		ValidateWrite: func(ctx context.Context, ev toolrt.WriteValidation) (string, error) {
			if ev.Space != toolrt.PathSpaceCloud {
				return "", nil
			}
			locked, err := readBranchLocked(ctx, branches, branch, staticLocked)
			if err != nil {
				return "", err
			}
			if locked {
				return "", fmt.Errorf("%w: environment is locked; space:/ is read-only", toolrt.ErrPathDenied)
			}
			return "", nil
		},
		Commit: func(ctx context.Context, tx store.Tx, ev toolrt.WriteCommit, publish func() error) error {
			if ev.Space != toolrt.PathSpaceCloud {
				if publish != nil {
					return publish()
				}
				return nil
			}
			var (
				locked bool
				err    error
			)
			if tx != nil && binder != nil {
				e, lerr := binder(tx).Branches.LockShared(ctx, branch)
				if errors.Is(lerr, store.ErrNotFound) {
					locked = staticLocked
				} else if lerr != nil {
					return lerr
				} else {
					locked = e.EnvLocked()
				}
			} else {
				locked, err = readBranchLocked(ctx, branches, branch, staticLocked)
				if err != nil {
					return err
				}
			}
			if locked {
				return fmt.Errorf("%w: environment is locked; space:/ is read-only", toolrt.ErrPathDenied)
			}
			if publish != nil {
				return publish()
			}
			return nil
		},
	}
}

func readBranchLocked(ctx context.Context, branches envapp.BranchEnvRepo, branch kernel.BranchID, fallback bool) (bool, error) {
	if branches == nil || branch == "" {
		return fallback, nil
	}
	e, _, err := branches.Get(ctx, branch)
	if errors.Is(err, store.ErrNotFound) {
		return fallback, nil
	}
	if err != nil {
		return false, err
	}
	return e.EnvLocked(), nil
}

// MergePathPolicies combines base (e.g. memory's policy) with overlay (e.g.
// live env_locked fencing) without ever weakening or dropping either:
//   - DenyWrite is the union of both policies.
//   - AllowOnly narrows to the intersection when both are non-empty, or takes
//     whichever side restricts paths.
//   - ValidateWrite, Commit, and OnRead are explicitly chained from BOTH
//     policies (overlay runs before base in Commit so Step 2 branch FOR SHARE
//     always precedes Step 3 files locks).
func MergePathPolicies(base, overlay *toolrt.PathPolicy) *toolrt.PathPolicy {
	if base == nil {
		return overlay
	}
	if overlay == nil {
		return base
	}
	out := &toolrt.PathPolicy{
		DenyWrite: make([]toolrt.PathRule, 0, len(base.DenyWrite)+len(overlay.DenyWrite)),
		World:     base.World,
	}
	if out.World == nil {
		out.World = overlay.World
	}
	switch {
	case base.Commit != nil && overlay.Commit != nil:
		bCommit, oCommit := base.Commit, overlay.Commit
		out.Commit = func(ctx context.Context, tx store.Tx, ev toolrt.WriteCommit, publish func() error) error {
			if tx == nil && publish != nil {
				return oCommit(ctx, nil, ev, func() error {
					return bCommit(ctx, nil, ev, publish)
				})
			}
			if err := oCommit(ctx, tx, ev, nil); err != nil {
				return err
			}
			return bCommit(ctx, tx, ev, nil)
		}
	case base.Commit != nil:
		out.Commit = base.Commit
	default:
		out.Commit = overlay.Commit
	}
	switch {
	case base.OnRead != nil && overlay.OnRead != nil:
		bRead, oRead := base.OnRead, overlay.OnRead
		out.OnRead = func(ctx context.Context, ev toolrt.ReadEvent) {
			bRead(ctx, ev)
			oRead(ctx, ev)
		}
	case base.OnRead != nil:
		out.OnRead = base.OnRead
	default:
		out.OnRead = overlay.OnRead
	}
	switch {
	case base.ValidateWrite != nil && overlay.ValidateWrite != nil:
		bVal, oVal := base.ValidateWrite, overlay.ValidateWrite
		out.ValidateWrite = func(ctx context.Context, ev toolrt.WriteValidation) (string, error) {
			w1, err := oVal(ctx, ev)
			if err != nil {
				return "", err
			}
			w2, err := bVal(ctx, ev)
			if err != nil {
				return "", err
			}
			if w1 != "" && w2 != "" {
				return w1 + "\n" + w2, nil
			}
			if w1 != "" {
				return w1, nil
			}
			return w2, nil
		}
	case base.ValidateWrite != nil:
		out.ValidateWrite = base.ValidateWrite
	default:
		out.ValidateWrite = overlay.ValidateWrite
	}
	out.DenyWrite = append(out.DenyWrite, base.DenyWrite...)
	out.DenyWrite = append(out.DenyWrite, overlay.DenyWrite...)

	switch {
	case len(base.AllowOnly) == 0:
		out.AllowOnly = append([]toolrt.PathRule(nil), overlay.AllowOnly...)
	case len(overlay.AllowOnly) == 0:
		out.AllowOnly = append([]toolrt.PathRule(nil), base.AllowOnly...)
	default:
		// Intersect: keep rules allowed by both policies (preserving the more
		// specific prefix so neither policy is ever widened).
		bOnly := &toolrt.PathPolicy{AllowOnly: base.AllowOnly}
		oOnly := &toolrt.PathPolicy{AllowOnly: overlay.AllowOnly}
		for _, r := range base.AllowOnly {
			if oOnly.Check(r.Space, toolrt.PathRead, r.Prefix) == nil {
				out.AllowOnly = append(out.AllowOnly, r)
			}
		}
		for _, r := range overlay.AllowOnly {
			if bOnly.Check(r.Space, toolrt.PathRead, r.Prefix) == nil {
				out.AllowOnly = append(out.AllowOnly, r)
			}
		}
		if len(out.AllowOnly) == 0 {
			// Disjoint allowlists must remain fail-closed rather than collapsing
			// to an empty (allow-all) slice.
			out.AllowOnly = []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: "\x00"}}
		}
	}
	return out
}

// settle records what a dispatched call ended with, o. The file state the
// call observed, its display metadata, its external sources and media,
// the result's stored images, are persisted on its result node; the
// read of a command it made commits with it, and its events are shown
// right before its result.
func (a *attempt) settle(ctx context.Context, act domain.Action, o toolrt.Outcome, media wire.Parts) (string, error) {
	text := textOf(o.Result)
	switch act.Kind {
	case domain.ActAsk:
		return "", a.settleAsk(ctx, act)
	case domain.ActDelegate:
		a.mu.Lock()
		a.dispatched[act.Key] = true
		a.delegs = append(a.delegs, *act.Deferred)
		a.mu.Unlock()
		return "", nil
	case domain.ActBackground:
		if text == "" {
			text = TextBackground
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if act.Kind == domain.ActResult && !act.Outcome.IsError && act.Outcome.Spill == nil && len(media) == 0 {
		text = a.elideSkillResultLocked(act.Key, o, text)
	}
	w := a.resultWrite(act.Key, text, act.Outcome.IsError, act.Outcome.Spill)
	setResult(w.Node, func(r *wire.ToolResult) { r.File = o.File })
	w.Node.Display = mergeDisplay(o.Display, w.Node.Display)
	if len(media) > 0 || a.calls[act.Key].Name == toolsdomain.ToolGenerateImage {
		if resolved := wire.ResolvePendingAttachmentRefs(text, w.Node.ID); resolved != text {
			text = resolved
			setResult(w.Node, func(r *wire.ToolResult) { r.Content = text })
		}
		setResult(w.Node, func(r *wire.ToolResult) {
			if r.Spill != nil {
				cp := *r.Spill
				cp.Path = wire.ResolvePendingAttachmentRefs(cp.Path, w.Node.ID)
				r.Spill = &cp
			}
		})
		if len(w.Node.Display) > 0 {
			if resolved := wire.ResolvePendingAttachmentRefs(string(w.Node.Display), w.Node.ID); resolved != string(w.Node.Display) {
				w.Node.Display = []byte(resolved)
			}
		}
	}
	if act.Kind == domain.ActBackground {
		w.Effect, w.Deferred = EffectBackground, act.Deferred
		w.Node.Display = backgroundDisplay(w.Node.Display, act.Deferred.Exec)
	}
	w.Node.Annotations.Sources = o.Sources
	w.Node.Parts = append(w.Node.Parts, media...)
	w.End = toolsapp.CallOutcome(o)
	w.Events = o.Events
	w.Read = o.Read
	if o.WithdrawNotice != nil {
		c := a.calls[act.Key]
		fb := ResultNode(w.Node.ID, a.spec.Run, c.WireID, c.Name, o.WithdrawNotice.Fallback, true)
		fb.Display = a.resumed[act.Key].Display
		w.WithdrawNotice = &NoticeWithdraw{Item: o.WithdrawNotice.Item, Fallback: &fb}
	}
	rec, err := a.recordLocked(ctx, w)
	if err == nil {
		delete(a.inFlightImageGen, act.Key)
		if len(rec.Nodes) == 1 {
			text = resultText(rec.Nodes[0])
		}
	}
	return text, err
}

// settleAsk records an ActAsk deferral. For Environment, subsequent open
// world-dependent calls in the same batch are atomically closed with
// TextEnvSwitchPending in the same RecordResults transaction so they never run
// against the old environment focus.
func (a *attempt) settleAsk(ctx context.Context, act domain.Action) error {
	a.mu.Lock()
	c := a.calls[act.Key]
	isEnv := c.Name == toolsdomain.ToolEnvironment
	var toClose []domain.CallKey
	var toAdopt []ExecStart
	if isEnv {
		after := false
		for _, k2 := range a.batchKeys {
			if k2 == act.Key {
				after = true
				continue
			}
			if !after {
				continue
			}
			if _, open := a.view.OpenCall(k2); !open {
				continue
			}
			c2 := a.calls[k2]
			raw, active := a.activeTraits[c2.Name]
			if !active || !callNeedsWorld(c2.Name, raw, c2.Args) {
				continue
			}
			toClose = append(toClose, k2)
			if a.preAdopted[k2] {
				toAdopt = append(toAdopt, ExecStart{Key: k2, Exec: a.exec(k2), Name: c2.Name, Call: c2.WireID})
			}
		}
	}
	a.mu.Unlock()

	if len(toAdopt) > 0 {
		if err := a.adoptExternal(ctx, toAdopt); err != nil {
			return err
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	rs := make([]ResultWrite, 0, 1+len(toClose))
	rs = append(rs, ResultWrite{Key: act.Key, Exec: a.exec(act.Key), WireID: c.WireID, Effect: EffectAsk, Deferred: act.Deferred})
	for _, k2 := range toClose {
		rs = append(rs, a.resultWrite(k2, domain.TextEnvSwitchPending, true, nil))
	}
	if _, err := a.recordLocked(ctx, rs...); err != nil {
		return err
	}
	for _, k2 := range toClose {
		a.preClosed[k2] = domain.TextEnvSwitchPending
	}
	return nil
}

// elideSkillResultLocked elides a duplicate activate_skill result against
// committed visible post-segment history. Running under a.mu together with
// recordLocked ensures two identical activate_skill calls in the same round
// serialize so the second observes the first's committed result and elides it.
func (a *attempt) elideSkillResultLocked(k domain.CallKey, o toolrt.Outcome, text string) string {
	if o.IsError || o.Result == nil || len(o.Result.Parts) != 1 || o.Result.Parts[0].Type != schema.ToolPartTypeText {
		return text
	}
	c := a.calls[k]
	if c.Name != toolsdomain.ToolActivateSkill {
		return text
	}
	name := domain.ParseSkillCallName(c.Args)
	if name == "" {
		return text
	}
	return domain.ElideDuplicateSkill(a.timeline(), a.segment, name, text)
}
