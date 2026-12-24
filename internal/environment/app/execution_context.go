package app

import (
	"cmp"
	"context"
	"errors"
	"log/slog"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

type EnvironmentRef struct {
	Kind    string
	ID      string
	Name    string
	OS      string
	Arch    string
	Shell   string
	WorkDir string
	Image   string
}

type ExecutionContext struct {
	Target     EnvironmentRef
	Predicted  bool
	CreateKind string
	Approved   []EnvironmentRef
	NoSandbox  bool
}

// ExecutionContext describes the next machine operation and already approved
// mounts. Reads only: it does not probe providers, focus, mount, or start anything.
func (u *ResolveWorld) ExecutionContext(ctx context.Context, e *domain.BranchEnv) (ExecutionContext, error) {
	return u.ExecutionContextAt(ctx, nil, e)
}

// ExecutionContextAt is ExecutionContext bound to caller snapshot sn when sn is
// non-nil, so boundary reads avoid opening extra database transactions.
func (u *ResolveWorld) ExecutionContextAt(ctx context.Context, sn store.Snapshot, e *domain.BranchEnv) (ExecutionContext, error) {
	n, cachedMachines, err := u.nextAt(ctx, sn, e)
	out := ExecutionContext{NoSandbox: !n.sandbox}
	var unmounted *domain.ErrMachineUnmounted
	switch {
	case errors.Is(err, ErrSandboxLocked), errors.Is(err, domain.ErrNoFocus), errors.Is(err, domain.ErrIsolationRequiresSandbox), errors.As(err, &unmounted):
	case err != nil:
		return out, err
	case n.sandbox:
		out.Target, out.CreateKind, out.Predicted, err = u.describeSandboxTargetAt(ctx, sn, e)
		if err != nil {
			return out, err
		}
	case n.machine != "":
		out.Target, err = u.describeMachineAt(ctx, sn, e.Owner(), n.machine, cachedMachines)
		if err != nil {
			return out, err
		}
		if out.Target.ID != "" {
			out.Predicted = n.pin != nil && !e.Mounted(n.machine)
		}
	}
	for _, m := range e.Mounts() {
		ref := out.Target
		if ref.Kind != "user_machine" || ref.ID != string(m.Machine) {
			ref, err = u.describeMachineAt(ctx, sn, e.Owner(), m.Machine, cachedMachines)
			if err != nil {
				return out, err
			}
		}
		if ref.ID != "" {
			out.Approved = append(out.Approved, ref)
		}
	}
	mounted := e.MountedWorlds()
	if e.Focus().Machine != "" && u.sandbox != nil {
		out.NoSandbox = !u.visibleAlongsideComputer(ctx, sn, e.Owner(), len(mounted) != 0)
	}
	if !out.NoSandbox && u.lifecycle != nil {
		for _, id := range mounted {
			if out.Target.Kind != "user_machine" && id == out.Target.ID {
				out.Approved = append(out.Approved, out.Target)
				continue
			}
			var row domain.World
			if sn != nil {
				row, err = u.lifecycle.worlds.GetIn(sn, id)
			} else {
				row, err = u.lifecycle.worlds.Get(ctx, id)
			}
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return out, err
			}
			if !row.Reclaimed() && domain.CheckSandboxWorld(u.mountedScope(e), row, "") == nil {
				out.Approved = append(out.Approved, worldRef(row))
			}
		}
	}
	return out, nil
}

// A computer-only turn needs no policy lookup. Listing cloud alternatives
// uses the same snapshot as the mounts, and never blocks the computer.
func (u *ResolveWorld) visibleAlongsideComputer(ctx context.Context, sn store.Snapshot, owner kernel.OwnerID, mounted bool) bool {
	if !mounted {
		return true
	}
	if u.lifecycle == nil || u.lifecycle.worlds == nil {
		return false
	}
	allowed, err := u.plan.allowsAt(ctx, sn, owner)
	if err != nil {
		slog.WarnContext(ctx, "environment: checking mounted workspaces", "err", err)
		return false
	}
	return allowed
}

func ownedMachinesAt(ctx context.Context, sn store.Snapshot, ms Machines, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	if sn != nil {
		if at, ok := ms.(interface {
			OwnedMachinesAt(context.Context, store.Snapshot, kernel.OwnerID) ([]*machinedomain.Machine, error)
		}); ok {
			return at.OwnedMachinesAt(ctx, sn, o)
		}
	}
	return ms.OwnedMachines(ctx, o)
}

func machineAt(ctx context.Context, sn store.Snapshot, ms Machines, id kernel.MachineID) (*machinedomain.Machine, error) {
	if sn != nil {
		if at, ok := ms.(interface {
			MachineAt(context.Context, store.Snapshot, kernel.MachineID) (*machinedomain.Machine, error)
		}); ok {
			return at.MachineAt(ctx, sn, id)
		}
	}
	return ms.Machine(ctx, id)
}

func (u *ResolveWorld) describeMachineAt(ctx context.Context, sn store.Snapshot, owner kernel.OwnerID, id kernel.MachineID, cached map[kernel.MachineID]*machinedomain.Machine) (EnvironmentRef, error) {
	m, ok := cached[id]
	if !ok {
		var err error
		m, err = machineAt(ctx, sn, u.machines, id)
		if errors.Is(err, store.ErrNotFound) {
			return EnvironmentRef{}, nil
		}
		if err != nil {
			return EnvironmentRef{}, err
		}
	}
	if m == nil || m.Revoked() || m.Owner() != owner {
		return EnvironmentRef{}, nil
	}
	meta, caps := m.Metadata(), m.Capabilities()
	return EnvironmentRef{
		Kind: "user_machine", ID: string(id), Name: m.Name(),
		OS: cmp.Or(caps.OS, meta.OS), Arch: cmp.Or(caps.Arch, meta.Arch),
		Shell: meta.Shell, WorkDir: meta.WorkDir,
	}, nil
}

func worldRef(row domain.World) EnvironmentRef {
	return EnvironmentRef{
		Kind: row.Lifecycle(), ID: row.ID, Name: row.DisplayName(),
		WorkDir: row.HomeDir, Image: row.Image,
	}
}

func (u *ResolveWorld) describeSandboxTarget(ctx context.Context, e *domain.BranchEnv) (EnvironmentRef, string, bool, error) {
	return u.describeSandboxTargetAt(ctx, nil, e)
}

func (u *ResolveWorld) describeSandboxTargetAt(ctx context.Context, sn store.Snapshot, e *domain.BranchEnv) (EnvironmentRef, string, bool, error) {
	// Deployments wire the lifecycle store. The legacy provider path has
	// only the last known handle, so it cannot promise a new instance.
	if u.lifecycle == nil {
		return EnvironmentRef{Kind: domain.LifecycleEphemeralSandbox, ID: ShortID(e.Focus().Sandbox.Handle)}, "", false, nil
	}
	req, row, err := u.sandboxAcquireTargetAt(ctx, sn, e, false)
	var denied *ErrSandboxDenied
	switch {
	case errors.Is(err, ErrTargetGone), errors.As(err, &denied):
		// Some tools pin the selected target and cannot fall back.
		return EnvironmentRef{}, "", false, nil
	case err != nil:
		return EnvironmentRef{}, "", false, err
	case row.ID != "":
		return worldRef(row), "", false, nil
	}

	if req.Primary {
		if sn != nil {
			row, err = u.lifecycle.worlds.DefaultPrimaryIn(sn, req.Owner)
		} else {
			row, err = u.lifecycle.worlds.DefaultPrimary(ctx, req.Owner)
		}
	} else {
		if sn != nil {
			row, err = u.lifecycle.worlds.GetByKeyIn(sn, u.plan.Provider, req.WorldKey)
		} else {
			row, err = u.lifecycle.worlds.GetByKey(ctx, u.plan.Provider, req.WorldKey)
		}
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		if req.Primary {
			return EnvironmentRef{}, domain.LifecyclePersistentWorkspace, false, nil
		}
		if !req.Boundary.IsIsolated() {
			// Acquisition can adopt a provider-only world for an old key.
			return EnvironmentRef{Kind: domain.LifecycleEphemeralSandbox}, "", false, nil
		}
		return EnvironmentRef{}, domain.LifecycleEphemeralSandbox, false, nil
	case err != nil:
		return EnvironmentRef{}, "", false, err
	default:
		return worldRef(row), "", !e.WorldMounted(row.ID), nil
	}
}
