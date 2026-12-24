package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/environment/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/tool"
)

// Errors of the agent's environment use cases. The tool boundary words
// them for the model.
var (
	// ErrUnknownEnvironment: no machine of the caller has the ID. Someone
	// else's, a revoked one and an unknown one read the same.
	ErrUnknownEnvironment = errors.New("environment: no such environment")
	// ErrMountRefused: the call's approval was refused or went unanswered.
	ErrMountRefused = errors.New("environment: mount not approved")
)

// ErrMachineOffline reports a machine that is not connected; Name is its
// stored label.
type ErrMachineOffline struct {
	Machine kernel.MachineID
	Name    string
	// Local: the machine is this server's own host, which only connects
	// in process.
	Local bool
}

func (e *ErrMachineOffline) Error() string {
	return fmt.Sprintf("environment: machine %s is offline", e.Machine)
}

// MachineStatus reads machines with their connection, fail-closed: a
// machine of another owner, an unknown one and any machine for an empty
// owner are machinedomain.ErrNotOwner. machine's Service is one.
type MachineStatus interface {
	GetStatus(ctx context.Context, owner kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error)
	ListMachines(ctx context.Context, p kernel.Principal) ([]machinedomain.StatusView, error)
}

// CallApprovals reads the mount approval the tool call at pos of run asked
// (shared or its own): (zero, ApprovalNone, nil) when it asked none.
// inbox's Questions is one.
type CallApprovals interface {
	CallApproval(ctx context.Context, run kernel.RunID, pos tool.Pos) (inboxdomain.ApprovalRef, inboxdomain.ApprovalState, error)
}

// MachineView is one of the caller's machines as the agent sees it.
// Unasked: use_environment switches to it without asking the user, as it
// is mounted or is the owner's default machine (UseMachine); ListMachines
// fills it.
type MachineView struct {
	Status  machinedomain.StatusView
	Mounted bool
	Unasked bool
}

// Online reports whether the machine is connected now.
func (v MachineView) Online() bool { return v.Status.Presence == machinedomain.PresenceOnline }

// offline is nil while the machine m this view shows is online, else
// *ErrMachineOffline: a machine is used only while it is online.
func (v MachineView) offline(m kernel.MachineID) error {
	if v.Online() {
		return nil
	}
	return &ErrMachineOffline{Machine: m, Name: v.Label(), Local: v.Status.Origin == machinedomain.OriginLocal}
}

// Label is how the user knows the machine.
func (v MachineView) Label() string { return machineLabel(v.Status) }

// ListMachines lists every machine the caller owns, revoked ones left out,
// each marked with whether branch b mounts it and whether use_environment
// switches to it without asking.
type ListMachines struct {
	status   MachineStatus
	branches BranchEnvRepo
	defaults DefaultsRepo
	machines Machines
	sandbox  SandboxPlan
}

func NewListMachines(s MachineStatus, r Repos, m Machines, sb SandboxPlan) *ListMachines {
	return &ListMachines{status: s, branches: r.Branches, defaults: r.Defaults, machines: m, sandbox: sb}
}

func (u *ListMachines) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID) ([]MachineView, error) {
	e, _, err := ownBranch(ctx, u.branches, p, b)
	if err != nil {
		return nil, err
	}
	if e.EnvLocked() && len(e.Mounts()) == 0 {
		return []MachineView{}, nil
	}
	all, err := u.status.ListMachines(ctx, p)
	if err != nil {
		return nil, err
	}
	active := make([]machinedomain.StatusView, 0, len(all))
	owned := make([]domain.MachineInfo, 0, len(all))
	for _, m := range all {
		if m.Presence == machinedomain.PresenceRevoked {
			continue
		}
		if e.EnvLocked() && !e.Mounted(m.ID) {
			continue
		}
		active = append(active, m)
		owned = append(owned, domain.MachineInfo{
			Machine: m.ID,
			Owner:   m.Owner,
			Host:    m.Origin == machinedomain.OriginLocal,
		})
	}
	var def kernel.MachineID
	if !e.EnvLocked() {
		d, _, err := u.sandbox.ownerDefault(ctx, u.defaults, p.Owner, owned, nil)
		if err != nil {
			return nil, err
		}
		def = d.Machine
	}
	out := make([]MachineView, len(active))
	for i, m := range active {
		out[i] = machineView(m, e, def)
	}
	return out, nil
}

// Get is the caller's machine m, ErrUnknownEnvironment when it has none.
func (u *ListMachines) Get(ctx context.Context, p kernel.Principal, b kernel.BranchID, m kernel.MachineID) (MachineView, error) {
	e, _, err := ownBranch(ctx, u.branches, p, b)
	if err != nil {
		return MachineView{}, err
	}
	st, err := ownedStatus(ctx, u.status, p.Owner, m)
	if err != nil {
		return MachineView{}, err
	}
	if e.EnvLocked() {
		if !e.Mounted(m) {
			return MachineView{}, domain.ErrIsolatedBoundaryRefused
		}
		return machineView(st, e, ""), nil
	}
	def, _, err := pairedDefault(ctx, u.machines, u.defaults, p.Owner, u.sandbox)
	if err != nil {
		return MachineView{}, err
	}
	return machineView(st, e, def.Machine), nil
}

// machineView is machine st as branch e sees it, def being the owner's
// default machine.
func machineView(st machinedomain.StatusView, e *domain.BranchEnv, def kernel.MachineID) MachineView {
	mounted := e.Mounted(st.ID)
	return MachineView{Status: st, Mounted: mounted, Unasked: mounted || (st.ID == def && e.AllowsAutoDefault(st.ID))}
}

// ownedStatus is o's machine m, ErrUnknownEnvironment for one o does not
// own or that was revoked.
func ownedStatus(ctx context.Context, s MachineStatus, o kernel.OwnerID, m kernel.MachineID) (machinedomain.StatusView, error) {
	st, err := s.GetStatus(ctx, o, m)
	switch {
	case errors.Is(err, machinedomain.ErrNotOwner):
		return st, fmt.Errorf("%w: %s", ErrUnknownEnvironment, m)
	case err != nil:
		return st, err
	case st.Presence == machinedomain.PresenceRevoked:
		return st, fmt.Errorf("%w: %s", ErrUnknownEnvironment, m)
	}
	return st, nil
}

// requireOnline is o's machine m's offline check (MachineView.offline).
func requireOnline(ctx context.Context, s MachineStatus, o kernel.OwnerID, m kernel.MachineID) error {
	st, err := ownedStatus(ctx, s, o, m)
	if err != nil {
		return err
	}
	return MachineView{Status: st}.offline(m)
}

// UseCall is the agent's use_environment call naming machine m.
type UseCall struct {
	Principal kernel.Principal
	Branch    kernel.BranchID
	Run       kernel.RunID
	Pos       tool.Pos
	Machine   kernel.MachineID
}

// UseOutcome is the machine now focused, or the approval to ask. Mounted
// reports that this call's approval mounted it, which the run tells the
// client; switching to a mounted machine does not.
type UseOutcome struct {
	Focused MachineView
	Mounted bool
	Ask     *inboxdomain.AskIntent
}

// UseMachine switches branch b to machine m for the agent, in order:
// ownership; an offline machine fails without asking; an unmounted one is
// asked for (the call parks on the approval), unless it is the owner's
// default machine, which needs none; only an explicit allow, or the
// default, mounts it, in place of the mounted one, and focuses it.
type UseMachine struct {
	status    MachineStatus
	branches  BranchEnvRepo
	defaults  DefaultsRepo
	machines  Machines
	sandbox   SandboxPlan
	approvals CallApprovals
	apply     *ApplyMountApproval
	clock     kernel.Clock
}

func NewUseMachine(s MachineStatus, r Repos, m Machines, sb SandboxPlan, a CallApprovals, apply *ApplyMountApproval, c kernel.Clock) *UseMachine {
	return &UseMachine{status: s, branches: r.Branches, defaults: r.Defaults, machines: m, sandbox: sb,
		approvals: a, apply: apply, clock: c}
}

func (u *UseMachine) Do(ctx context.Context, c UseCall) (UseOutcome, error) {
	st, err := ownedStatus(ctx, u.status, c.Principal.Owner, c.Machine)
	if err != nil {
		return UseOutcome{}, err
	}
	view := MachineView{Status: st}
	e, _, err := ownBranch(ctx, u.branches, c.Principal, c.Branch)
	if err != nil {
		return UseOutcome{}, err
	}
	if e.EnvLocked() && !e.Mounted(c.Machine) {
		return UseOutcome{}, domain.ErrIsolatedBoundaryRefused
	}
	if err := view.offline(c.Machine); err != nil {
		return UseOutcome{}, err
	}
	ref, state, err := u.approvals.CallApproval(ctx, c.Run, c.Pos)
	if err != nil {
		return UseOutcome{}, err
	}
	switch {
	case state.Status == inboxdomain.ApprovalApproved:
		// The read repair may have applied it first; either way this
		// call's approval mounted the machine.
		err := u.apply.Do(ctx, MountSettle{Ref: domain.ApprovalRef{Run: ref.Run, ToolCallID: ref.ToolCallID},
			Owner: c.Principal.Owner, Branch: c.Branch, Machine: c.Machine})
		if err != nil {
			return UseOutcome{}, err
		}
		out, err := u.focus(ctx, c, view)
		out.Mounted = err == nil
		return out, err
	case e.Mounted(c.Machine):
		return u.focus(ctx, c, view)
	case state.Status == inboxdomain.ApprovalNone, state.Status == inboxdomain.ApprovalPending:
		return u.defaultOrAsk(ctx, c, e, view)
	}
	return UseOutcome{}, fmt.Errorf("%w: %s", ErrMountRefused, state.Status)
}

// defaultOrAsk mounts and focuses c's machine when it is the owner's
// default, and asks for it otherwise.
func (u *UseMachine) defaultOrAsk(ctx context.Context, c UseCall, e *domain.BranchEnv, view MachineView) (UseOutcome, error) {
	def, ok, err := pairedDefault(ctx, u.machines, u.defaults, c.Principal.Owner, u.sandbox)
	if err != nil {
		return UseOutcome{}, err
	}
	if !ok || def.Machine != c.Machine || !e.AllowsAutoDefault(c.Machine) {
		return UseOutcome{Ask: approvalIntent(ctx, u.status, c.Principal.Owner, e, view)}, nil
	}
	if err := mountDefault(ctx, u.status, u.branches, c.Principal, c.Branch, def, u.clock.Now()); err != nil {
		return UseOutcome{}, err
	}
	view.Mounted = true
	return UseOutcome{Focused: view, Mounted: true}, nil
}

// focus focuses c's machine. One the user unmounted again after the
// approval is *ErrMachineUnmounted.
func (u *UseMachine) focus(ctx context.Context, c UseCall, view MachineView) (UseOutcome, error) {
	err := changeBranch(ctx, u.branches, c.Principal, c.Branch, func(e *domain.BranchEnv) (bool, error) {
		if !e.Mounted(c.Machine) {
			return false, &domain.ErrMachineUnmounted{Machine: c.Machine}
		}
		if e.Focus().Machine == c.Machine {
			return false, nil
		}
		return true, e.FocusMachine(c.Machine)
	})
	if err != nil {
		return UseOutcome{}, err
	}
	view.Mounted = true
	return UseOutcome{Focused: view}, nil
}

// approvalIntent is the approval of view's machine for branch e, its card
// naming the mounted machine it would replace.
func approvalIntent(ctx context.Context, status MachineStatus, o kernel.OwnerID, e *domain.BranchEnv, view MachineView) *inboxdomain.AskIntent {
	var current *machinedomain.StatusView
	if ms := e.Mounts(); len(ms) > 0 {
		cur, err := status.GetStatus(ctx, o, ms[0].Machine)
		if err != nil {
			// A mounted machine the caller cannot load still shows by its ID.
			cur = machinedomain.StatusView{ID: ms[0].Machine}
		}
		current = &cur
	}
	p := mountPrompt(view.Status, current)
	return &inboxdomain.AskIntent{Kind: inboxdomain.KindApproval, Approval: &p,
		Subject: &inboxdomain.ApprovalSubject{Kind: inboxdomain.MountMachine, Target: string(view.Status.ID),
			Scope: inboxdomain.ScopeSession, Label: view.Label()}}
}
