package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// SandboxGate reuses the caller's read snapshot when supplied.
type SandboxGate func(context.Context, store.Snapshot, kernel.OwnerID) (bool, error)

// SandboxPlan is the deployment's sandbox: the Worlds key of its provider,
// empty for none, and whether the deployment authenticates its users (the
// old auth.enabled), which the access rule reads.
type SandboxPlan struct {
	Gate     SandboxGate
	Provider string
	Auth     bool
}

// Runs reports whether the deployment runs a sandbox.
func (p SandboxPlan) Runs() bool { return p.Provider != "" }

// Created identifies the sandbox provisioned by a tool call.
type Created struct {
	ID, WorkDir, Image string
}

// shortIDLen is how much of a sandbox handle the user and the model see,
// the old runner's container IDs.
const shortIDLen = 12

// ShortID is the ID the user and the model see of a sandbox handle.
func ShortID(h string) string { return h[:min(len(h), shortIDLen)] }

// defaultSandbox is the world a branch with no focus works in: one per
// branch, so the branches forked from it share it through the inherited
// focus. Its key is deterministic, so concurrent first operations make one.
func defaultSandbox(b kernel.BranchID) domain.SandboxFocus {
	return domain.SandboxFocus{Key: "branch/" + string(b)}
}

// sandboxSpec is the Ensure spec of a sandbox world: the owner and, as its
// Label, the tree (the old runner's tree_id label).
func sandboxSpec(e *domain.BranchEnv) execenv.Spec {
	return execenv.Spec{Owner: e.Owner(), Label: execenv.Label(e.Tree())}
}

// openSandbox ensures and opens branch e's sandbox world: the focused one,
// or the default. When allowFallback is true, a focused world that is gone,
// or no longer the owner's, is replaced by the default one, as the old runner
// made a new container for a focus it could not use; pinned background calls
// pass allowFallback=false so a missing pinned sandbox fails explicitly
// instead of silently redirecting to the default sandbox. When the world
// opened is not the one the branch last used, the focus moves to it, and the
// caller whose move landed gets the Created note. The opening carries the
// key of the world actually opened, the default one after a fallback.
func (u *ResolveWorld) openSandbox(ctx context.Context, e *domain.BranchEnv, allowFallback bool) (opening, error) {
	if u.lifecycle != nil {
		return u.openSandboxLifecycle(ctx, e, allowFallback)
	}
	from := e.Focus().Sandbox
	f := from
	defKey := defaultSandbox(e.Branch())
	if e.IsIsolated() {
		defKey = domain.SandboxFocus{Key: IsolatedBranchWorldKey(e.Boundary().ID, e.Branch())}
	}
	if f == (domain.SandboxFocus{}) {
		f = defKey
	}
	w, err := u.openFocus(ctx, e, f)
	if allowFallback && errors.Is(err, execenv.ErrNotFound) && f.Key != defKey.Key {
		f = defKey
		w, err = u.openFocus(ctx, e, f)
	}
	if err != nil {
		return opening{}, err
	}
	o := opening{world: w, key: execenv.WorldKey(f.Key)}
	to := domain.SandboxFocus{Key: f.Key, Handle: w.Ref().Handle}
	if to == from {
		return o, nil
	}
	moved, err := u.refocus(ctx, e.Branch(), from, to, "")
	if err != nil || !moved {
		return o, err
	}
	c, err := describeCreated(ctx, u.sandboxInv, w, "")
	if err != nil {
		return opening{}, err
	}
	o.created = &c
	return o, nil
}

func (u *ResolveWorld) openSandboxLifecycle(ctx context.Context, e *domain.BranchEnv, allowFallback bool) (opening, error) {
	req, _, err := u.sandboxAcquireTarget(ctx, e)
	if err != nil {
		if !allowFallback {
			return opening{}, err
		}
		req = u.defaultAcquireReq(ctx, e, true)
	}
	fromWorldID := e.FocusWorldID()
	fromFocus := e.Focus().Sandbox

	var runSpec *RunHoldSpec
	if rs, ok := RunHoldFrom(ctx); ok && rs.HoldKey != "" {
		runSpec = &rs
		req.Hold = &domain.Hold{
			HoldKey:       rs.HoldKey,
			Kind:          domain.HoldRun,
			PreventsSleep: true,
			AttemptID:     rs.AttemptID,
		}
	}

	opened, err := u.lifecycle.AcquireAndOpen(ctx, req)
	if err != nil && allowFallback && (errors.Is(err, domain.ErrWorldReclaimed) || errors.Is(err, execenv.ErrNotFound)) && req.WorldID != "" {
		defReq := u.defaultAcquireReq(ctx, e, true)
		defReq.Hold = req.Hold
		opened, err = u.lifecycle.AcquireAndOpen(ctx, defReq)
	}
	if err != nil {
		return opening{}, err
	}
	if runSpec != nil && runSpec.OnAcquire != nil {
		runSpec.OnAcquire(opened.Row.ID, opened.Release)
	}

	o := opening{
		world:   opened.World,
		key:     execenv.WorldKey(opened.Row.WorldKey),
		worldID: opened.Row.ID,
	}
	to := domain.SandboxFocus{Key: opened.Row.WorldKey, Handle: opened.World.Ref().Handle}
	if to == fromFocus && fromWorldID == opened.Row.ID {
		return o, nil
	}
	moved, err := u.refocus(ctx, e.Branch(), fromFocus, to, opened.Row.ID)
	if err != nil || !moved {
		return o, err
	}
	if opened.Created {
		c, err := describeCreated(ctx, u.sandboxInv, opened.World, opened.Row.ID)
		if err != nil {
			return opening{}, err
		}
		o.created = &c
	}
	return o, nil
}

// sandboxAcquireTarget resolves the focused world or the key the next operation
// will acquire. It never starts a world or modifies the branch.
func (u *ResolveWorld) sandboxAcquireTarget(ctx context.Context, e *domain.BranchEnv) (AcquireReq, domain.World, error) {
	return u.sandboxAcquireTargetAt(ctx, nil, e, true)
}

func (u *ResolveWorld) sandboxAcquireTargetAt(ctx context.Context, sn store.Snapshot, e *domain.BranchEnv, withTitle bool) (AcquireReq, domain.World, error) {
	if id := e.FocusWorldID(); id != "" {
		var (
			row domain.World
			err error
		)
		if sn != nil {
			row, err = u.lifecycle.worlds.GetIn(sn, id)
		} else {
			row, err = u.lifecycle.worlds.Get(ctx, id)
		}
		if errors.Is(err, store.ErrNotFound) || row.Reclaimed() {
			return AcquireReq{}, domain.World{}, ErrTargetGone
		}
		if err != nil {
			return AcquireReq{}, domain.World{}, err
		}
		if err := domain.CheckSandboxWorld(u.mountedScope(e), row, ""); err != nil {
			return AcquireReq{}, domain.World{}, &ErrSandboxDenied{Reason: err}
		}
		return AcquireReq{Owner: e.Owner(), WorldID: row.ID, Boundary: e.Boundary()}, row, nil
	}
	if key := e.Focus().Sandbox.Key; key != "" && !e.IsIsolated() {
		primary := key == PrimaryWorldKey(e.Owner())
		return AcquireReq{
			Owner: e.Owner(), WorldKey: key, Primary: primary,
			Boundary: domain.PersonalBoundary(), Persistent: primary,
		}, domain.World{}, nil
	}
	return u.defaultAcquireReq(ctx, e, withTitle), domain.World{}, nil
}

func (u *ResolveWorld) mountedScope(e *domain.BranchEnv) domain.SandboxScope {
	return domain.SandboxScope{
		Auth: u.plan.Auth, Owner: e.Owner(), Boundary: e.Boundary(),
		MountedWorlds: e.MountedWorlds(),
	}
}

func (u *ResolveWorld) defaultAcquireReq(ctx context.Context, e *domain.BranchEnv, withTitle bool) AcquireReq {
	if e.IsIsolated() {
		name := "临时沙箱"
		if withTitle && u.lifecycle != nil && u.lifecycle.branchAccess != nil {
			if title, err := u.lifecycle.branchAccess.BranchTitle(ctx, e.Owner(), e.Branch()); err == nil && title != "" {
				name = "临时沙箱 · " + title
			}
		}
		return AcquireReq{
			Owner:          e.Owner(),
			WorldKey:       IsolatedBranchWorldKey(e.Boundary().ID, e.Branch()),
			Name:           name,
			SourceTreeID:   e.Tree(),
			SourceBranchID: e.Branch(),
			Boundary:       e.Boundary(),
			Persistent:     false,
		}
	}
	return AcquireReq{
		Owner:      e.Owner(),
		WorldKey:   PrimaryWorldKey(e.Owner()),
		Name:       domain.DefaultWorkspaceName,
		Primary:    true,
		Boundary:   domain.PersonalBoundary(),
		Persistent: true,
	}
}

// openFocus opens f: by key it is ensured (made, started or replaced), and
// a world the provider did not make by key is only opened.
func (u *ResolveWorld) openFocus(ctx context.Context, e *domain.BranchEnv, f domain.SandboxFocus) (execenv.World, error) {
	ref := execenv.Ref{Provider: u.plan.Provider, Handle: f.Handle}
	if f.Key != "" {
		var err error
		if ref, err = u.sandbox.Ensure(ctx, execenv.WorldKey(f.Key), sandboxSpec(e)); err != nil {
			return nil, err
		}
	}
	return u.sandbox.Open(ctx, ref)
}

// refocus moves branch b's sandbox focus from to to, unless the focus
// changed meanwhile (another call moved it, or the agent switched); it
// reports whether this call moved it.
func (u *ResolveWorld) refocus(ctx context.Context, b kernel.BranchID, from, to domain.SandboxFocus, worldID string) (bool, error) {
	moved := false
	err := retryCAS(func() error {
		moved = false
		e, v, err := u.branches.Get(ctx, b)
		if err != nil {
			return err
		}
		if f := e.Focus(); f.Machine != "" || f.Sandbox != from {
			return nil
		}
		if worldID != "" {
			e.FocusWorld(worldID, to)
		} else {
			e.FocusSandbox(to)
		}
		if _, err := u.branches.Save(ctx, e, v); err != nil {
			return err
		}
		u.InvalidateBranch(b)
		moved = true
		return nil
	})
	return moved, err
}

// describeCreated is w as the Created note shows it: the work dir is the
// root its paths resolve against, the image the provider's description.
func describeCreated(ctx context.Context, inv execenv.Inventory, w execenv.World, worldID string) (Created, error) {
	root, err := w.FS().Resolve(ctx, ".")
	if err != nil {
		return Created{}, err
	}
	c := Created{ID: SandboxID(worldID, ShortID(w.Ref().Handle)), WorkDir: root.Path}
	if inv != nil {
		d, err := inv.Describe(ctx, w.Ref())
		if err != nil {
			return Created{}, err
		}
		c.Image = d.Image
	}
	return c, nil
}

// EnvironmentID matches the ID returned by Environment once the call opens a world.
func (w *lazyWorld) EnvironmentID() string {
	c, ok := w.o.(*callOpener)
	if !ok {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.op.world == nil:
		return ""
	case c.op.machine != "":
		return string(c.op.machine)
	}
	return SandboxID(c.op.worldID, ShortID(c.op.world.Ref().Handle))
}

// CreatedIn returns the sandbox world the call's first operation auto-created,
// or nil when it created none or w is not a CallWorld. It never opens w.
func CreatedIn(w execenv.World) *Created {
	l, ok := w.(*lazyWorld)
	if !ok {
		return nil
	}
	return l.Created()
}

// Created is the sandbox world the call's first operation made, nil when
// it made none or w is not a call's world (CallWorld).
func (w *lazyWorld) Created() *Created {
	c, ok := w.o.(*callOpener)
	if !ok {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.op.created
}
