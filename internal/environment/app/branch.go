package app

import (
	"context"
	"errors"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

// ownBranch reads b for p. A branch of another owner is ErrForeignOwner,
// which entry points report like a missing branch.
func ownBranch(ctx context.Context, r BranchEnvRepo, p kernel.Principal, b kernel.BranchID) (*domain.BranchEnv, int64, error) {
	e, v, err := r.Get(ctx, b)
	if err != nil {
		return nil, 0, err
	}
	if e.Owner() != p.Owner {
		return nil, 0, domain.ErrForeignOwner
	}
	return e, v, nil
}

// ownVisibleBranch is ownBranch of a branch access lists for p: the
// environment row knows neither a deleted nor a hidden branch, so the
// owner-facing routes ask access, which answers both as foreign.
func ownVisibleBranch(ctx context.Context, r BranchEnvRepo, access *actapp.BranchAccess, p kernel.Principal, b kernel.BranchID) (*domain.BranchEnv, int64, error) {
	e, v, err := ownBranch(ctx, r, p, b)
	if err != nil {
		return nil, 0, err
	}
	ok, err := access.Exists(ctx, p.Owner, b)
	if err != nil {
		return nil, 0, err
	}
	if !ok {
		return nil, 0, domain.ErrForeignOwner
	}
	return e, v, nil
}

func changeBranchWith(ctx context.Context, r BranchEnvRepo, load func() (*domain.BranchEnv, int64, error), fn func(e *domain.BranchEnv) (bool, error)) error {
	return retryCAS(func() error {
		e, v, err := load()
		if err != nil {
			return err
		}
		changed, err := fn(e)
		if err != nil || !changed {
			return err
		}
		_, err = r.Save(ctx, e, v)
		return err
	})
}

// changeBranch applies fn to p's branch b and saves it when fn reports a
// change, redoing both on a version conflict.
func changeBranch(ctx context.Context, r BranchEnvRepo, p kernel.Principal, b kernel.BranchID, fn func(e *domain.BranchEnv) (bool, error)) error {
	return changeBranchWith(ctx, r, func() (*domain.BranchEnv, int64, error) {
		return ownBranch(ctx, r, p, b)
	}, fn)
}

func changeVisibleBranch(ctx context.Context, r BranchEnvRepo, access *actapp.BranchAccess, p kernel.Principal, b kernel.BranchID, fn func(e *domain.BranchEnv) (bool, error)) error {
	return changeBranchWith(ctx, r, func() (*domain.BranchEnv, int64, error) {
		return ownVisibleBranch(ctx, r, access, p, b)
	}, fn)
}

// GetBranchEnv returns p's view of branch b. When given Machines it filters
// revoked, reassigned, or unknown machines out of Mounts so callers see only
// mounts p may still use.
type GetBranchEnv struct {
	branches BranchEnvRepo
	access   *actapp.BranchAccess
	machines Machines
}

func NewGetBranchEnv(r Repos, access *actapp.BranchAccess, ms ...Machines) *GetBranchEnv {
	var m Machines
	if len(ms) > 0 {
		m = ms[0]
	}
	return &GetBranchEnv{branches: r.Branches, access: access, machines: m}
}

func (u *GetBranchEnv) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID) (domain.BranchEnvSnapshot, error) {
	e, _, err := ownVisibleBranch(ctx, u.branches, u.access, p, b)
	if err != nil {
		return domain.BranchEnvSnapshot{}, err
	}
	s := e.Snapshot()
	if u.machines == nil || len(s.Mounts) == 0 {
		return s, nil
	}
	var active []domain.Mount
	for _, m := range s.Mounts {
		if _, err := ownedMachine(ctx, u.machines, p, m.Machine); errors.Is(err, domain.ErrForeignOwner) {
			continue
		} else if err != nil {
			return domain.BranchEnvSnapshot{}, err
		}
		active = append(active, m)
	}
	s.Mounts = active
	return s, nil
}

// SetFocus sets branch b's focus: a mounted machine, a sandbox world, or None.
type SetFocus struct {
	branches  BranchEnvRepo
	access    *actapp.BranchAccess
	lifecycle *Lifecycle
}

func NewSetFocus(r Repos, access *actapp.BranchAccess) *SetFocus {
	return &SetFocus{branches: r.Branches, access: access}
}

// WithLifecycle attaches Lifecycle so SetFocus.DoWorld can validate and focus
// persisted sandbox worlds.
func (u *SetFocus) WithLifecycle(l *Lifecycle) *SetFocus {
	u.lifecycle = l
	return u
}

func (u *SetFocus) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID, f domain.Focus) error {
	return changeVisibleBranch(ctx, u.branches, u.access, p, b, func(e *domain.BranchEnv) (bool, error) {
		if e.Focus() == f && (f.Machine != "" || e.FocusWorldID() == "") {
			return false, nil
		}
		if f.None() {
			e.ClearFocus()
			return true, nil
		}
		return true, e.FocusMachine(f.Machine)
	})
}

// DoWorld focuses branch b on sandbox world worldID (or clears machine focus to
// use the default sandbox when worldID is empty).
func (u *SetFocus) DoWorld(ctx context.Context, p kernel.Principal, b kernel.BranchID, worldID string) error {
	if worldID == "" {
		if u.lifecycle != nil {
			if err := u.lifecycle.plan.require(ctx, p.Owner); err != nil {
				return err
			}
		}
		return u.Do(ctx, p, b, domain.Focus{})
	}
	if u.lifecycle == nil {
		return ErrNoSandbox
	}
	w, err := u.lifecycle.resolveOwnedWorld(ctx, p, worldID)
	if err != nil {
		return err
	}
	return changeVisibleBranch(ctx, u.branches, u.access, p, b, func(e *domain.BranchEnv) (bool, error) {
		scope := domain.SandboxScope{
			Auth:          u.lifecycle.plan.Auth,
			Owner:         p.Owner,
			Boundary:      e.Boundary(),
			MountedWorlds: e.MountedWorlds(),
		}
		if err := domain.CheckSandboxWorld(scope, w, ""); err != nil {
			return false, &ErrSandboxDenied{Reason: err}
		}
		sf := domain.SandboxFocus{Key: w.WorldKey, Handle: w.Handle}
		if e.Focus() == (domain.Focus{Sandbox: sf}) && e.FocusWorldID() == w.ID {
			return false, nil
		}
		e.FocusWorld(w.ID, sf)
		return true, nil
	})
}

// MountMachine is the owner mounting a machine by hand, which is consent
// itself, so no approval is asked. It leaves the focus unchanged and is
// allowed even while the branch environment is locked.
type MountMachine struct {
	branches BranchEnvRepo
	access   *actapp.BranchAccess
	machines Machines
	clock    kernel.Clock
}

func NewMountMachine(r Repos, access *actapp.BranchAccess, m Machines, c kernel.Clock) *MountMachine {
	return &MountMachine{branches: r.Branches, access: access, machines: m, clock: c}
}

func (u *MountMachine) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID, m kernel.MachineID) error {
	if _, _, err := ownVisibleBranch(ctx, u.branches, u.access, p, b); err != nil {
		return err
	}
	info, err := machineInfo(ctx, u.machines, m)
	if err != nil {
		return err
	}
	return changeVisibleBranch(ctx, u.branches, u.access, p, b, func(e *domain.BranchEnv) (bool, error) {
		return e.AttachApproved(info, u.clock.Now())
	})
}

// MountWorld adds a sandbox world to branch b's authorized mounted-worlds set.
// Allowed even while the branch environment is locked.
type MountWorld struct {
	branches  BranchEnvRepo
	access    *actapp.BranchAccess
	lifecycle *Lifecycle
}

func NewMountWorld(r Repos, access *actapp.BranchAccess, l *Lifecycle) *MountWorld {
	return &MountWorld{branches: r.Branches, access: access, lifecycle: l}
}

func (u *MountWorld) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID, worldID string) error {
	if u.lifecycle == nil {
		return ErrNoSandbox
	}
	if _, _, err := ownVisibleBranch(ctx, u.branches, u.access, p, b); err != nil {
		return err
	}
	w, err := u.lifecycle.resolveOwnedWorld(ctx, p, worldID)
	if err != nil {
		return err
	}
	return changeVisibleBranch(ctx, u.branches, u.access, p, b, func(e *domain.BranchEnv) (bool, error) {
		return e.MountWorld(w.ID), nil
	})
}

// DetachMount unmounts a machine from branch b.
type DetachMount struct {
	branches BranchEnvRepo
	access   *actapp.BranchAccess
	status   MachineStatus
	sandbox  bool
}

func NewDetachMount(r Repos, access *actapp.BranchAccess) *DetachMount {
	return &DetachMount{branches: r.Branches, access: access}
}

// WithSandbox configures whether the deployment runs a sandbox so Detach can
// fall back to it when the last mounted machine is removed.
func (u *DetachMount) WithSandbox(sb SandboxPlan) *DetachMount {
	u.sandbox = sb.Runs()
	return u
}

// WithStatus configures live machine presence so removing the focused machine
// skips offline machines when picking fallback focus.
func (u *DetachMount) WithStatus(s MachineStatus) *DetachMount {
	u.status = s
	return u
}

func (u *DetachMount) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID, m kernel.MachineID) error {
	var online map[kernel.MachineID]bool
	if u.status != nil {
		online = onlineMachineMap(ctx, u.status, p)
	}
	return changeVisibleBranch(ctx, u.branches, u.access, p, b, func(e *domain.BranchEnv) (bool, error) {
		wasFocused := e.Focus().Machine == m
		if err := e.Detach(m, u.sandbox); err != nil {
			return false, err
		}
		if wasFocused && online != nil {
			if err := pickOnlineFallbackFocus(e, online); err != nil {
				return false, err
			}
		}
		return true, nil
	})
}

func onlineMachineMap(ctx context.Context, s MachineStatus, p kernel.Principal) map[kernel.MachineID]bool {
	views, err := s.ListMachines(ctx, p)
	if err != nil {
		return nil
	}
	out := make(map[kernel.MachineID]bool, len(views))
	for _, v := range views {
		if v.Presence == machinedomain.PresenceOnline {
			out[v.ID] = true
		}
	}
	return out
}

// pickOnlineFallbackFocus advances focus off an offline machine chosen by
// BranchEnv.Detach so fallback focus lands on the first online mount, then
// first mounted world, then clears focus (base sandbox or none).
func pickOnlineFallbackFocus(e *domain.BranchEnv, online map[kernel.MachineID]bool) error {
	if len(e.Mounts()) == 0 && len(e.MountedWorlds()) == 0 {
		return nil
	}
	cur := e.Focus().Machine
	if cur == "" || online[cur] {
		return nil
	}
	for _, mt := range e.Mounts() {
		if online[mt.Machine] {
			return e.FocusMachine(mt.Machine)
		}
	}
	if ws := e.MountedWorlds(); len(ws) > 0 {
		e.FocusWorld(ws[0], domain.SandboxFocus{})
		return nil
	}
	e.ClearFocus()
	return nil
}

// Clear unmounts every machine branch b currently mounts; when none is
// mounted it is a no-op with no store write.
func (u *DetachMount) Clear(ctx context.Context, p kernel.Principal, b kernel.BranchID) error {
	return changeVisibleBranch(ctx, u.branches, u.access, p, b, func(e *domain.BranchEnv) (bool, error) {
		ms := e.Mounts()
		if len(ms) == 0 {
			return false, nil
		}
		for _, m := range ms {
			if err := e.Detach(m.Machine, u.sandbox); err != nil {
				return false, err
			}
		}
		return true, nil
	})
}

// DetachWorld removes a sandbox world from branch b's mounted-worlds set.
type DetachWorld struct {
	branches  BranchEnvRepo
	access    *actapp.BranchAccess
	lifecycle *Lifecycle
	status    MachineStatus
	sandbox   bool
}

func NewDetachWorld(r Repos, access *actapp.BranchAccess, l *Lifecycle) *DetachWorld {
	return &DetachWorld{branches: r.Branches, access: access, lifecycle: l}
}

// WithSandbox configures whether the deployment runs a sandbox.
func (u *DetachWorld) WithSandbox(sb SandboxPlan) *DetachWorld {
	u.sandbox = sb.Runs()
	return u
}

// WithStatus configures live machine presence so removing the focused world
// skips offline machines when picking fallback focus.
func (u *DetachWorld) WithStatus(s MachineStatus) *DetachWorld {
	u.status = s
	return u
}

func (u *DetachWorld) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID, worldID string) error {
	targetID := normalizeID(worldID)
	if u.lifecycle != nil && targetID != "" {
		if w, err := u.lifecycle.resolveOwnedWorld(ctx, p, targetID); err == nil {
			targetID = w.ID
		}
	}
	var online map[kernel.MachineID]bool
	if u.status != nil {
		online = onlineMachineMap(ctx, u.status, p)
	}
	return changeVisibleBranch(ctx, u.branches, u.access, p, b, func(e *domain.BranchEnv) (bool, error) {
		wasFocused := e.FocusWorldID() == targetID
		if err := e.DetachWorld(targetID); err != nil {
			return false, err
		}
		if wasFocused && online != nil {
			if err := pickOnlineFallbackFocus(e, online); err != nil {
				return false, err
			}
		}
		return true, nil
	})
}

// SetBranchLock toggles live environment lock on branch b.
type SetBranchLock struct {
	branches BranchEnvRepo
	access   *actapp.BranchAccess
}

func NewSetBranchLock(r Repos, access *actapp.BranchAccess) *SetBranchLock {
	return &SetBranchLock{branches: r.Branches, access: access}
}

func (u *SetBranchLock) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID, locked bool) (domain.BranchEnvSnapshot, error) {
	var snap domain.BranchEnvSnapshot
	err := changeVisibleBranch(ctx, u.branches, u.access, p, b, func(e *domain.BranchEnv) (bool, error) {
		changed := e.SetEnvLocked(locked)
		snap = e.Snapshot()
		return changed, nil
	})
	return snap, err
}

// SessionMachine is the old per-conversation machine slot: the one machine
// branch b mounts. Mounting replaces the mounted one and unmounting ("")
// keeps the focus; neither moves it nor tells the agent, whose next call
// reads the change. A branch or machine the caller does not own, an unknown
// or revoked machine included, is ErrForeignOwner.
type SessionMachine struct {
	branches  BranchEnvRepo
	access    *actapp.BranchAccess
	machines  Machines
	lifecycle *Lifecycle
	clock     kernel.Clock
	sandbox   bool
}

func NewSessionMachine(r Repos, access *actapp.BranchAccess, m Machines, c kernel.Clock) *SessionMachine {
	return &SessionMachine{branches: r.Branches, access: access, machines: m, clock: c}
}

func (u *SessionMachine) WithSandbox(sb SandboxPlan) *SessionMachine {
	u.sandbox = sb.Runs()
	return u
}

func (u *SessionMachine) WithLifecycle(l *Lifecycle) *SessionMachine {
	u.lifecycle = l
	return u
}

// Get is the machine b mounts, "" when none or when it was revoked or
// changed owner since.
func (u *SessionMachine) Get(ctx context.Context, p kernel.Principal, b kernel.BranchID) (kernel.MachineID, error) {
	e, _, err := ownVisibleBranch(ctx, u.branches, u.access, p, b)
	if errors.Is(err, store.ErrNotFound) {
		return "", domain.ErrForeignOwner
	}
	if err != nil {
		return "", err
	}
	ms := e.Mounts()
	if len(ms) == 0 {
		return "", nil
	}
	if _, err := u.owned(ctx, p, ms[0].Machine); errors.Is(err, domain.ErrForeignOwner) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return ms[0].Machine, nil
}

// Set mounts m on b, or unmounts what b mounts when m is "".
func (u *SessionMachine) Set(ctx context.Context, p kernel.Principal, b kernel.BranchID, m kernel.MachineID) error {
	var info domain.MachineInfo
	if m != "" {
		var err error
		if info, err = u.owned(ctx, p, m); err != nil {
			return err
		}
	}
	err := changeVisibleBranch(ctx, u.branches, u.access, p, b, func(e *domain.BranchEnv) (bool, error) {
		if m != "" {
			return e.AttachApproved(info, u.clock.Now())
		}
		ms := e.Mounts()
		if len(ms) == 0 {
			return false, nil
		}
		for i := len(ms) - 1; i >= 0; i-- {
			if err := e.Detach(ms[i].Machine, u.sandbox); err != nil {
				return false, err
			}
		}
		return true, nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return domain.ErrForeignOwner
	}
	return err
}

// owned is p's machine m; any other is ErrForeignOwner.
func (u *SessionMachine) owned(ctx context.Context, p kernel.Principal, m kernel.MachineID) (domain.MachineInfo, error) {
	return ownedMachine(ctx, u.machines, p, m)
}

func ownedMachine(ctx context.Context, ms Machines, p kernel.Principal, m kernel.MachineID) (domain.MachineInfo, error) {
	info, err := machineInfo(ctx, ms, m)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return info, domain.ErrForeignOwner
	case err != nil:
		return info, err
	case info.Owner == "" || info.Owner != p.Owner || info.Revoked:
		return info, domain.ErrForeignOwner
	}
	return info, nil
}

// SendMount is a mount change a message carries, applied in the
// admission's Tx: Detach unmounts, otherwise Info is mounted. Prepare it
// with SessionMachine.Prepare before the Tx.
type SendMount struct {
	Detach bool
	Info   domain.MachineInfo
}

// Prepare checks the mount a message asks for before anything is written:
// m mounts it, "" unmounts. A machine p cannot use is ErrForeignOwner.
func (u *SessionMachine) Prepare(ctx context.Context, p kernel.Principal, m kernel.MachineID) (SendMount, error) {
	if m == "" {
		return SendMount{Detach: true}, nil
	}
	info, err := u.owned(ctx, p, m)
	return SendMount{Info: info}, err
}

// ApplySendMount applies s to child's row in the admission Tx r is bound
// to and returns the post-mount BranchEnv so admission needs no extra SELECT.
func ApplySendMount(ctx context.Context, r BranchEnvRepo, child kernel.BranchID, s SendMount, at time.Time, hasSandbox ...bool) (*domain.BranchEnv, error) {
	e, v, err := r.Get(ctx, child)
	if err != nil {
		return nil, err
	}
	changed := false
	if !s.Detach {
		changed, err = e.AttachApproved(s.Info, at)
	} else if ms := e.Mounts(); len(ms) > 0 {
		changed, err = true, e.Detach(ms[0].Machine, hasSandbox...)
	}
	if err != nil || !changed {
		return e, err
	}
	if _, err = r.Save(ctx, e, v); err != nil {
		return nil, err
	}
	return e, nil
}
