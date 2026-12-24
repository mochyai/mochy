package app

import (
	"cmp"
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// CurrentKind is what a branch's next operation runs on.
type CurrentKind string

const (
	CurrentMachine CurrentKind = "machine"
	CurrentSandbox CurrentKind = "sandbox"
)

// Current is where a branch's next operation runs. Kind is "" when there
// is nowhere yet: no focus, no sandbox, no held machine mounted and no
// default machine, or a focused machine since unmounted. ID is the
// machine, or the sandbox world's short ID; it is "" for a sandbox world
// its first operation makes.
type Current struct {
	Kind            CurrentKind
	ID              string
	WorldID         string
	Lifecycle       string
	Predicted       bool
	Boundary        domain.Boundary
	EnvLocked       bool
	MountedMachines []kernel.MachineID
	MountedWorlds   []string
}

// Current is where caller p's branch b runs its next operation, read
// without changing anything (next).
func (u *ResolveWorld) Current(ctx context.Context, p kernel.Principal, b kernel.BranchID) (Current, error) {
	e, _, err := ownBranch(ctx, u.branches, p, b)
	if err != nil {
		return Current{}, err
	}
	ms := e.Mounts()
	mountedMachines := make([]kernel.MachineID, 0, len(ms))
	for _, m := range ms {
		mountedMachines = append(mountedMachines, m.Machine)
	}
	base := Current{
		Boundary:        e.Boundary(),
		EnvLocked:       e.EnvLocked(),
		MountedMachines: mountedMachines,
		MountedWorlds:   e.MountedWorlds(),
	}
	n, err := u.next(ctx, e)
	var unmounted *domain.ErrMachineUnmounted
	switch {
	case errors.Is(err, ErrSandboxLocked), errors.Is(err, domain.ErrNoFocus), errors.Is(err, domain.ErrIsolationRequiresSandbox), errors.As(err, &unmounted):
		return base, nil
	case err != nil:
		return Current{}, err
	case n.sandbox:
		target, createKind, predicted, err := u.describeSandboxTarget(ctx, e)
		if err != nil {
			return Current{}, err
		}
		if target.ID == "" && target.Kind == "" && createKind == "" {
			return base, nil
		}
		base.Kind = CurrentSandbox
		base.Lifecycle = cmp.Or(target.Kind, createKind)
		base.Predicted = predicted
		if u.lifecycle != nil {
			base.WorldID = target.ID
			if base.WorldID == "" {
				base.ID = ShortID(e.Focus().Sandbox.Handle)
			}
		} else {
			base.ID = target.ID
		}
		return base, nil
	}
	base.Kind = CurrentMachine
	base.ID = string(n.machine)
	base.Predicted = n.pin != nil && !e.Mounted(n.machine)
	return base, nil
}

// SandboxID keeps the agent's target stable across container replacements.
// Older environments only have a short handle.
func SandboxID(worldID, shortHandle string) string {
	if worldID != "" {
		return worldID
	}
	return shortHandle
}
