package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// ErrInvalidInitialEnv reports a malformed initial environment specification on
// a new conversation tree (for example focusing an unmounted machine or an
// unknown focus kind).
var ErrInvalidInitialEnv = errors.New("environment: invalid initial branch environment")

// InitialFocus names the starting focus of a new tree's root branch: "none"
// (or empty), "machine" with MachineID, or "sandbox" with optional WorldID.
type InitialFocus struct {
	Kind      string           `json:"kind"`
	MachineID kernel.MachineID `json:"machine_id,omitempty"`
	WorldID   string           `json:"world_id,omitempty"`
}

// InitialBranchEnvInput is the client-supplied initial environment set
// (0..N machines, 0..N sandbox worlds, explicitly removed machines, and 1
// focus) applied atomically when a new conversation tree is admitted.
type InitialBranchEnvInput struct {
	MachineIDs          []kernel.MachineID `json:"machine_ids,omitempty"`
	WorldIDs            []string           `json:"world_ids,omitempty"`
	UnmountedMachineIDs []kernel.MachineID `json:"unmounted_machine_ids,omitempty"`
	Focus               *InitialFocus      `json:"focus,omitempty"`
}

// InitialBranchEnv is a validated, pre-resolved initial root BranchEnv plan
// ready to write inside the admission Tx with no extra queries.
type InitialBranchEnv struct {
	Machines     []domain.MachineInfo
	WorldIDs     []string
	Unmounted    []kernel.MachineID
	FocusMachine kernel.MachineID
	FocusWorld   *domain.World
}

// PrepareInitial validates and resolves in before the admission Tx opens.
func (u *SessionMachine) PrepareInitial(ctx context.Context, p kernel.Principal, in InitialBranchEnvInput) (InitialBranchEnv, error) {
	var out InitialBranchEnv
	seenMachines := make(map[kernel.MachineID]bool, len(in.MachineIDs))
	for _, m := range in.MachineIDs {
		if m == "" || seenMachines[m] {
			continue
		}
		info, err := u.owned(ctx, p, m)
		if err != nil {
			return InitialBranchEnv{}, err
		}
		seenMachines[m] = true
		out.Machines = append(out.Machines, info)
	}

	seenWorlds := make(map[string]domain.World, len(in.WorldIDs))
	for _, raw := range in.WorldIDs {
		wid := strings.TrimSpace(raw)
		if wid == "" {
			continue
		}
		if u.lifecycle == nil {
			return InitialBranchEnv{}, ErrNoSandbox
		}
		if _, ok := seenWorlds[wid]; ok {
			continue
		}
		w, err := u.lifecycle.resolveOwnedWorld(ctx, p, wid)
		if err != nil {
			return InitialBranchEnv{}, err
		}
		if _, dup := seenWorlds[w.ID]; !dup {
			seenWorlds[w.ID] = w
			out.WorldIDs = append(out.WorldIDs, w.ID)
		}
		if wid != w.ID {
			seenWorlds[wid] = w
		}
	}

	seenUnmounted := make(map[kernel.MachineID]bool, len(in.UnmountedMachineIDs))
	for _, m := range in.UnmountedMachineIDs {
		if m == "" || seenMachines[m] || seenUnmounted[m] {
			continue
		}
		seenUnmounted[m] = true
		out.Unmounted = append(out.Unmounted, m)
	}

	if in.Focus != nil {
		kind := strings.TrimSpace(in.Focus.Kind)
		wid := strings.TrimSpace(in.Focus.WorldID)
		switch kind {
		case "", "none":
			if in.Focus.MachineID != "" || wid != "" {
				return InitialBranchEnv{}, fmt.Errorf("%w: none focus cannot carry machine_id or world_id", ErrInvalidInitialEnv)
			}
		case "machine":
			if in.Focus.MachineID == "" || wid != "" {
				return InitialBranchEnv{}, fmt.Errorf("%w: machine focus requires machine_id only", ErrInvalidInitialEnv)
			}
			if !seenMachines[in.Focus.MachineID] {
				return InitialBranchEnv{}, fmt.Errorf("%w: focused machine %s is not mounted", ErrInvalidInitialEnv, in.Focus.MachineID)
			}
			out.FocusMachine = in.Focus.MachineID
		case "sandbox":
			if in.Focus.MachineID != "" {
				return InitialBranchEnv{}, fmt.Errorf("%w: sandbox focus cannot carry machine_id", ErrInvalidInitialEnv)
			}
			if u.lifecycle == nil {
				return InitialBranchEnv{}, ErrNoSandbox
			}
			if wid == "" {
				if err := u.lifecycle.plan.require(ctx, p.Owner); err != nil {
					return InitialBranchEnv{}, err
				}
			} else {
				w, ok := seenWorlds[wid]
				if !ok {
					var err error
					w, err = u.lifecycle.resolveOwnedWorld(ctx, p, wid)
					if err != nil {
						return InitialBranchEnv{}, err
					}
					seenWorlds[wid] = w
					if _, dup := seenWorlds[w.ID]; !dup {
						seenWorlds[w.ID] = w
						out.WorldIDs = append(out.WorldIDs, w.ID)
					}
				}
				out.FocusWorld = &w
			}
		default:
			return InitialBranchEnv{}, fmt.Errorf("%w: unknown focus kind %q", ErrInvalidInitialEnv, kind)
		}
	}
	return out, nil
}

// CheckInitialBoundary enforces sandbox world scope on a prepared InitialBranchEnv
// once the new tree's trust boundary is known, before opening the admission Tx.
func (u *SessionMachine) CheckInitialBoundary(owner kernel.OwnerID, boundary domain.Boundary, init *InitialBranchEnv) error {
	if init == nil || init.FocusWorld == nil || u.lifecycle == nil {
		return nil
	}
	scope := domain.SandboxScope{
		Auth:          u.lifecycle.plan.Auth,
		Owner:         owner,
		Boundary:      boundary,
		MountedWorlds: slices.Clone(init.WorldIDs),
	}
	if err := domain.CheckSandboxWorld(scope, *init.FocusWorld, ""); err != nil {
		return &ErrSandboxDenied{Reason: err}
	}
	return nil
}

// InheritFocus is the admission write: it creates child's row, copying
// parent's focus, boundary and mounts, or a fresh personal root row when parent
// is empty, and returns child's effective BranchEnv. An existing child row is
// kept as it is, since admission runs again on a branch that already has one.
// r must be bound to the admission transaction.
func InheritFocus(ctx context.Context, r BranchEnvRepo, owner kernel.OwnerID, tree kernel.TreeID, parent, child kernel.BranchID) (*domain.BranchEnv, error) {
	e, _, err := r.Get(ctx, child)
	switch {
	case err == nil:
		return e, nil
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	if parent != "" {
		p, _, err := r.Get(ctx, parent)
		if err != nil {
			return nil, err
		}
		e = domain.Inherit(p, child)
	} else {
		e = domain.NewBranchEnv(child, owner, tree)
	}
	if _, err = r.Save(ctx, e, 0); err != nil {
		return nil, err
	}
	return e, nil
}

// InitBranchEnv creates child's BranchEnv row inside the admission transaction,
// optionally applying a pre-validated InitialBranchEnv onto a new root branch
// in the same single INSERT without extra queries.
func InitBranchEnv(ctx context.Context, r BranchEnvRepo, owner kernel.OwnerID, tree kernel.TreeID, parent, child kernel.BranchID, boundary domain.Boundary, init *InitialBranchEnv, at time.Time) (*domain.BranchEnv, error) {
	if parent != "" || (!boundary.IsIsolated() && init == nil) {
		if parent == "" && !boundary.Valid() {
			return nil, domain.ErrInvalidBoundary
		}
		return InheritFocus(ctx, r, owner, tree, parent, child)
	}
	if !boundary.Valid() {
		return nil, domain.ErrInvalidBoundary
	}
	e, _, err := r.Get(ctx, child)
	switch {
	case err == nil:
		return e, nil
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	if boundary.IsIsolated() {
		e, err = domain.NewBranchEnvWithBoundary(child, owner, tree, boundary)
		if err != nil {
			return nil, err
		}
	} else {
		e = domain.NewBranchEnv(child, owner, tree)
	}
	if init != nil {
		for _, info := range init.Machines {
			if _, err := e.AttachApproved(info, at); err != nil {
				return nil, err
			}
		}
		for _, wid := range init.WorldIDs {
			e.MountWorld(wid)
		}
		for _, mid := range init.Unmounted {
			e.RecordUnmounted(mid)
		}
		switch {
		case init.FocusMachine != "":
			if err := e.FocusMachine(init.FocusMachine); err != nil {
				return nil, err
			}
		case init.FocusWorld != nil:
			w := *init.FocusWorld
			e.FocusWorld(w.ID, domain.SandboxFocus{Key: w.WorldKey, Handle: w.Handle})
		default:
			e.ClearFocus()
		}
	}
	if _, err = r.Save(ctx, e, 0); err != nil {
		return nil, err
	}
	return e, nil
}
