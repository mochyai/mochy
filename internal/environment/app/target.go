package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// ErrTargetGone is a stored CallTarget that can never run again for its
// branch: the machine was unmounted from the branch or revoked, or the
// sandbox world was removed or replaced by another one.
var ErrTargetGone = errors.New("environment: target gone")

// CallTarget is where a call's world opened, kept to open that same world
// again later: Ref is the concrete world, Machine the machine it is on (""
// for a sandbox world), WorldKey the key a sandbox world was ensured by (""
// for a machine, or a sandbox world not made by key).
type CallTarget struct {
	Ref      execenv.Ref
	Machine  kernel.MachineID
	WorldKey execenv.WorldKey
	// WorldID pins sandbox targets by immutable environment_worlds.id when known.
	WorldID string
	// NoWake refuses waking a stopped sandbox world (returning domain.ErrWorldSleeping)
	// so background/monitor cleanup paths use DeferRelease instead of waking containers.
	NoWake bool
}

// ResolveCallTarget opens w, a call's world (CallWorld), exactly as the
// call's first operation would: focusing the mounted or default machine, or
// making the default sandbox world, under the same authorization as
// exec_command's first operation. It returns where the world opened; a
// later focus change does not move it. A world that is not a call's world
// is already open, and its Ref is the target.
func ResolveCallTarget(ctx context.Context, w execenv.World) (CallTarget, error) {
	if l, ok := w.(*lazyWorld); ok {
		if c, ok := l.o.(*callOpener); ok {
			o, err := c.opening(ctx)
			if err != nil {
				return CallTarget{}, err
			}
			return CallTarget{Ref: o.world.Ref(), Machine: o.machine, WorldKey: o.key, WorldID: o.worldID}, nil
		}
	}
	ref := w.Ref()
	if ref == (execenv.Ref{}) {
		return CallTarget{}, fmt.Errorf("%w: the world has no address", execenv.ErrUnsupported)
	}
	return CallTarget{Ref: ref}, nil
}

// OpenTarget opens t again for branch b without writing the branch. A
// machine must still be mounted on b and not revoked; it is reopened by its
// key, and an offline one is an error matching execenv.ErrOffline. A sandbox
// world must still exist and pass caller-branch boundary authorization (even
// when Auth is false); when t.NoWake is true and the world is stopped,
// domain.ErrWorldSleeping is returned without waking the container.
func (u *ResolveWorld) OpenTarget(ctx context.Context, b kernel.BranchID, t CallTarget) (execenv.World, error) {
	e, _, err := u.branches.Get(ctx, b)
	if err != nil {
		return nil, err
	}
	if t.Machine != "" {
		return u.reopenMachine(ctx, e, t.Machine)
	}
	if !t.NoWake {
		if err := u.plan.require(ctx, e.Owner()); err != nil {
			return nil, err
		}
	}
	return u.reopenSandbox(ctx, e, t)
}

// reopenMachine is openMachine without its writes: a revoked machine is
// reported gone instead of unmounted, and offline stays execenv.ErrOffline.
func (u *ResolveWorld) reopenMachine(ctx context.Context, e *domain.BranchEnv, m kernel.MachineID) (execenv.World, error) {
	if !e.Mounted(m) {
		return nil, ErrTargetGone
	}
	ref, err := u.machine.Ensure(ctx, MachineKey(m), machineSpec(e.Owner()))
	if err != nil {
		return nil, gone(err)
	}
	w, err := u.machine.Open(ctx, ref)
	if err != nil {
		return nil, gone(err)
	}
	return w, nil
}

func matchesIsolatedWorldKey(key execenv.WorldKey, boundaryID string) bool {
	prefix := IsolatedWorldKey(boundaryID)
	s := string(key)
	return s == prefix || strings.HasPrefix(s, prefix+"/")
}

func (u *ResolveWorld) reopenSandbox(ctx context.Context, e *domain.BranchEnv, t CallTarget) (execenv.World, error) {
	if u.sandbox == nil {
		if e.IsIsolated() {
			return nil, domain.ErrIsolationRequiresSandbox
		}
		return nil, ErrTargetGone
	}
	if u.lifecycle != nil {
		return u.reopenSandboxLifecycle(ctx, e, t)
	}
	if e.IsIsolated() || t.NoWake {
		if inv, ok := u.sandbox.(execenv.Inventory); ok {
			desc, err := inv.Describe(ctx, t.Ref)
			if err != nil {
				return nil, gone(err)
			}
			// Without a Lifecycle worlds table, verify the isolated key prefix matches.
			if e.IsIsolated() && !matchesIsolatedWorldKey(desc.Key, e.Boundary().ID) {
				return nil, domain.ErrIsolatedBoundaryRefused
			}
			if t.NoWake && desc.State != "" && desc.State != "running" {
				return nil, domain.ErrWorldSleeping
			}
		}
	}
	w, err := u.sandbox.Open(ctx, t.Ref)
	if err != nil {
		return nil, gone(err)
	}
	if t.WorldKey == "" || t.NoWake {
		return w, nil
	}
	ref, err := u.sandbox.Ensure(ctx, t.WorldKey, sandboxSpec(e))
	switch {
	case err != nil:
		return nil, gone(err)
	case ref.Handle != t.Ref.Handle:
		return nil, ErrTargetGone
	}
	return w, nil
}

func (u *ResolveWorld) reopenSandboxLifecycle(ctx context.Context, e *domain.BranchEnv, t CallTarget) (execenv.World, error) {
	var (
		row domain.World
		err error
	)
	switch {
	case t.WorldID != "":
		row, err = u.lifecycle.worlds.Get(ctx, t.WorldID)
	case t.WorldKey != "":
		row, err = u.lifecycle.worlds.GetByKey(ctx, u.plan.Provider, string(t.WorldKey))
	case t.Ref.Handle != "" && u.lifecycle.inv != nil:
		var desc execenv.Description
		desc, err = u.lifecycle.inv.Describe(ctx, t.Ref)
		if err == nil {
			row, err = u.lifecycle.AdoptDescription(ctx, desc)
		}
	default:
		return nil, ErrTargetGone
	}
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, execenv.ErrNotFound) {
			return nil, ErrTargetGone
		}
		return nil, err
	}
	if row.Reclaimed() {
		return nil, ErrTargetGone
	}
	scope := domain.SandboxScope{
		Auth:          u.plan.Auth,
		Owner:         e.Owner(),
		Boundary:      e.Boundary(),
		MountedWorlds: e.MountedWorlds(),
	}
	if err := domain.CheckSandboxWorld(scope, row, ""); err != nil {
		return nil, err
	}
	opened, err := u.lifecycle.AcquireAndOpen(ctx, AcquireReq{
		Owner:    e.Owner(),
		WorldID:  row.ID,
		Boundary: e.Boundary(),
		NoWake:   t.NoWake,
	})
	if err != nil {
		if errors.Is(err, domain.ErrWorldReclaimed) || errors.Is(err, execenv.ErrNotFound) {
			return nil, ErrTargetGone
		}
		return nil, err
	}
	return opened.World, nil
}

// gone is err with a world that no longer exists read as ErrTargetGone.
func gone(err error) error {
	if errors.Is(err, execenv.ErrNotFound) {
		return fmt.Errorf("%w: %w", ErrTargetGone, err)
	}
	return err
}
