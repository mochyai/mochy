package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// With a locked sandbox only an explicit choice can authorize a computer,
// including the local host. Reuse a known access decision when available.
// An explicit computer choice never needs a sandbox lookup.
func (p SandboxPlan) ownerDefault(ctx context.Context, r DefaultsRepo, o kernel.OwnerID, owned []domain.MachineInfo, allowed *bool) (domain.MachineInfo, bool, error) {
	if len(owned) == 0 || (!p.Runs() && len(owned) == 1) {
		m, ok := domain.DefaultMachine("", false, owned, p.Runs())
		return m, ok, nil
	}
	id, set, err := r.Default(ctx, o)
	if err != nil {
		return domain.MachineInfo{}, false, err
	}
	m, ok := domain.DefaultMachine(id, set, owned, p.Runs())
	if ok && !set && p.Runs() {
		if allowed == nil {
			ok, err = p.Allows(ctx, o)
		} else {
			ok = *allowed
		}
		if !ok || err != nil {
			return domain.MachineInfo{}, false, err
		}
	}
	return m, ok, nil
}

// pairedDefault is ownerDefault among o's paired machines: the machine
// use_environment mounts without asking, which UseMachine does and
// ListMachines tells.
func pairedDefault(ctx context.Context, ms Machines, r DefaultsRepo, o kernel.OwnerID, plan SandboxPlan) (domain.MachineInfo, bool, error) {
	owned, err := paired(ctx, ms, o)
	if err != nil {
		return domain.MachineInfo{}, false, err
	}
	return plan.ownerDefault(ctx, r, o, owned, nil)
}

// mountDefault mounts p's default machine m on branch b, in place of the
// mounted one, and focuses it, as an approval would but without one: the
// owner chose m, or it is this server's own host or their only machine
// (domain.DefaultMachine). An offline m is *ErrMachineOffline and is not
// mounted.
func mountDefault(ctx context.Context, s MachineStatus, r BranchEnvRepo, p kernel.Principal, b kernel.BranchID, m domain.MachineInfo, at time.Time) error {
	if err := requireOnline(ctx, s, p.Owner, m.Machine); err != nil {
		return err
	}
	return changeBranch(ctx, r, p, b, func(e *domain.BranchEnv) (bool, error) {
		if !e.AllowsAutoDefault(m.Machine) {
			if e.EnvLocked() {
				return false, domain.ErrIsolatedBoundaryRefused
			}
			return false, &domain.ErrMachineUnmounted{Machine: m.Machine}
		}
		return true, e.ApplyApproval(m, at)
	})
}

// DefaultView is an owner's effective default machine and this server's
// own host among their machines; "" is none for either. A picker shows the
// host as a choice of its own, so that working on the host and a choice of
// none are told apart. Sandbox is availability for this owner. SandboxLocked
// distinguishes a denied owner from a deployment without a sandbox.
type DefaultView struct {
	Machine       kernel.MachineID
	Host          kernel.MachineID
	Sandbox       bool
	SandboxLocked bool
}

// OwnerDefault reads and updates a caller's default machine.
type OwnerDefault struct {
	defaults DefaultsRepo
	machines Machines
	plan     SandboxPlan
	clock    kernel.Clock
}

func NewOwnerDefault(r Repos, m Machines, sb SandboxPlan, c kernel.Clock) *OwnerDefault {
	return &OwnerDefault{defaults: r.Defaults, machines: m, plan: sb, clock: c}
}

// Get is the caller's effective default machine (domain.DefaultMachine) and
// this server's own host.
func (u *OwnerDefault) Get(ctx context.Context, p kernel.Principal) (DefaultView, error) {
	owned, err := paired(ctx, u.machines, p.Owner)
	if err != nil {
		return DefaultView{}, err
	}
	allowed, err := u.plan.Allows(ctx, p.Owner)
	if err != nil {
		return DefaultView{}, err
	}
	m, _, err := u.plan.ownerDefault(ctx, u.defaults, p.Owner, owned, &allowed)
	if err != nil {
		return DefaultView{}, err
	}
	v := DefaultView{Machine: m.Machine, Sandbox: allowed, SandboxLocked: u.plan.Runs() && !allowed}
	for _, o := range owned {
		if o.Host {
			v.Host = o.Machine
		}
	}
	return v, nil
}

// Set sets the caller's default machine; "" records a choice of none. A
// machine the caller does not own, unknown or revoked included, is
// ErrForeignOwner.
func (u *OwnerDefault) Set(ctx context.Context, p kernel.Principal, m kernel.MachineID) error {
	if m != "" {
		if _, err := ownedMachine(ctx, u.machines, p, m); err != nil {
			return err
		}
	}
	return u.defaults.SetDefault(ctx, p.Owner, m, u.clock.Now())
}
