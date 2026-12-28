package domain

import (
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// BranchEnv is one branch's focus, trust boundary, live env_locked state, and
// approved mounts (0..N machines and 0..N sandbox worlds). Owner and Tree are
// fixed at creation; EnvLocked and Boundary toggle orthogonally via
// SetEnvLocked while preserving already-mounted machines and worlds.
type BranchEnv struct {
	branch            kernel.BranchID
	owner             kernel.OwnerID
	tree              kernel.TreeID
	boundary          Boundary
	envLocked         bool
	focus             Focus
	focusWorldID      string
	mounts            []Mount
	mountedWorlds     []string
	unmountedMachines []kernel.MachineID
}

// BranchEnvSnapshot is the persisted form of a BranchEnv.
type BranchEnvSnapshot struct {
	Branch            kernel.BranchID
	Owner             kernel.OwnerID
	Tree              kernel.TreeID
	Boundary          Boundary
	EnvLocked         bool
	Focus             Focus
	FocusWorldID      string
	Mounts            []Mount
	MountedWorlds     []string
	UnmountedMachines []kernel.MachineID
}

// NewBranchEnv starts the root branch of a new personal tree: no focus, no mounts.
func NewBranchEnv(b kernel.BranchID, o kernel.OwnerID, t kernel.TreeID) *BranchEnv {
	return &BranchEnv{branch: b, owner: o, tree: t}
}

// NewBranchEnvWithBoundary starts the root branch of a new tree with an
// explicit trust boundary. Isolated boundaries start with EnvLocked enabled.
func NewBranchEnvWithBoundary(b kernel.BranchID, o kernel.OwnerID, t kernel.TreeID, boundary Boundary) (*BranchEnv, error) {
	if !boundary.Valid() {
		return nil, ErrInvalidBoundary
	}
	e := NewBranchEnv(b, o, t)
	e.boundary = boundary
	e.envLocked = boundary.IsIsolated()
	return e, nil
}

// Inherit starts child with parent's owner, tree, boundary, lock state, focus,
// and every mount and revocation record.
func Inherit(parent *BranchEnv, child kernel.BranchID) *BranchEnv {
	return &BranchEnv{
		branch:            child,
		owner:             parent.owner,
		tree:              parent.tree,
		boundary:          parent.boundary,
		envLocked:         parent.EnvLocked(),
		focus:             parent.focus,
		focusWorldID:      parent.focusWorldID,
		mounts:            slices.Clone(parent.mounts),
		mountedWorlds:     slices.Clone(parent.mountedWorlds),
		unmountedMachines: slices.Clone(parent.unmountedMachines),
	}
}

// RestoreBranchEnv rebuilds a BranchEnv from its snapshot.
func RestoreBranchEnv(s BranchEnvSnapshot) *BranchEnv {
	return &BranchEnv{
		branch:            s.Branch,
		owner:             s.Owner,
		tree:              s.Tree,
		boundary:          s.Boundary,
		envLocked:         s.EnvLocked || s.Boundary.IsIsolated(),
		focus:             s.Focus,
		focusWorldID:      s.FocusWorldID,
		mounts:            slices.Clone(s.Mounts),
		mountedWorlds:     slices.Clone(s.MountedWorlds),
		unmountedMachines: slices.Clone(s.UnmountedMachines),
	}
}

func (e *BranchEnv) Snapshot() BranchEnvSnapshot {
	return BranchEnvSnapshot{
		Branch:            e.branch,
		Owner:             e.owner,
		Tree:              e.tree,
		Boundary:          e.boundary,
		EnvLocked:         e.EnvLocked(),
		Focus:             e.focus,
		FocusWorldID:      e.focusWorldID,
		Mounts:            slices.Clone(e.mounts),
		MountedWorlds:     slices.Clone(e.mountedWorlds),
		UnmountedMachines: slices.Clone(e.unmountedMachines),
	}
}

func (e *BranchEnv) Branch() kernel.BranchID               { return e.branch }
func (e *BranchEnv) Owner() kernel.OwnerID                 { return e.owner }
func (e *BranchEnv) Tree() kernel.TreeID                   { return e.tree }
func (e *BranchEnv) Boundary() Boundary                    { return e.boundary }
func (e *BranchEnv) EnvLocked() bool                       { return e.envLocked || e.boundary.IsIsolated() }
func (e *BranchEnv) IsIsolated() bool                      { return e.EnvLocked() }
func (e *BranchEnv) Focus() Focus                          { return e.focus }
func (e *BranchEnv) FocusWorldID() string                  { return e.focusWorldID }
func (e *BranchEnv) Mounts() []Mount                       { return slices.Clone(e.mounts) }
func (e *BranchEnv) MountedWorlds() []string               { return slices.Clone(e.mountedWorlds) }
func (e *BranchEnv) UnmountedMachines() []kernel.MachineID { return slices.Clone(e.unmountedMachines) }

// Mounted reports whether m is mounted on the branch.
func (e *BranchEnv) Mounted(m kernel.MachineID) bool { return e.index(m) >= 0 }

// WorldMounted reports whether worldID is in the branch's mounted world set.
func (e *BranchEnv) WorldMounted(worldID string) bool {
	return worldID != "" && slices.Contains(e.mountedWorlds, worldID)
}

// WasUnmounted reports whether the user explicitly detached m from this branch.
func (e *BranchEnv) WasUnmounted(m kernel.MachineID) bool {
	return m != "" && slices.Contains(e.unmountedMachines, m)
}

// RecordUnmounted marks m as explicitly removed on this branch so auto-default
// never silently mounts it unless the user mounts m again.
func (e *BranchEnv) RecordUnmounted(m kernel.MachineID) bool {
	if m == "" || e.Mounted(m) || e.WasUnmounted(m) {
		return false
	}
	e.unmountedMachines = append(e.unmountedMachines, m)
	return true
}

// AllowsAutoDefault reports whether m may be auto-mounted as the owner's
// default machine without asking the user again.
func (e *BranchEnv) AllowsAutoDefault(m kernel.MachineID) bool {
	return !e.EnvLocked() && !e.WasUnmounted(m)
}

func (e *BranchEnv) index(m kernel.MachineID) int {
	return slices.IndexFunc(e.mounts, func(x Mount) bool { return x.Machine == m })
}

func (e *BranchEnv) syntheticLockBoundaryID() string {
	if e.tree != "" {
		return "lock-" + string(e.tree)
	}
	return "lock-" + string(e.branch)
}

func (e *BranchEnv) isSyntheticLockBoundary() bool {
	return e.boundary.IsIsolated() && e.boundary.ID == e.syntheticLockBoundaryID()
}

// SetEnvLocked toggles live environment lock while keeping Boundary.Valid().
// Locking preserves any existing isolated boundary ID or allocates
// IsolatedBoundary("lock-"+tree) when coming from TrustPersonal, and keeps
// already-mounted machines and the currently focused world authorized.
// Unlocking clears envLocked and restores PersonalBoundary() only for the
// synthetic live lock boundary; an explicit persisted isolated boundary cannot
// be downgraded to personal.
func (e *BranchEnv) SetEnvLocked(locked bool) bool {
	if locked {
		if e.envLocked && e.boundary.IsIsolated() {
			return false
		}
		e.envLocked = true
		if !e.boundary.IsIsolated() {
			e.boundary = IsolatedBoundary(e.syntheticLockBoundaryID())
		}
		if e.focusWorldID != "" {
			e.MountWorld(e.focusWorldID)
		}
		return true
	}
	if !e.envLocked && !e.boundary.IsIsolated() {
		return false
	}
	if e.boundary.IsIsolated() && !e.isSyntheticLockBoundary() {
		return false
	}
	e.envLocked = false
	e.boundary = PersonalBoundary()
	return true
}

// AttachApproved mounts an approved machine into the branch's 0..N mount set
// and clears any prior explicit unmount record for m. It is allowed for
// explicit user manual mounts even when EnvLocked is true. The focus is not
// moved. It reports whether anything changed.
func (e *BranchEnv) AttachApproved(m MachineInfo, at time.Time) (bool, error) {
	switch {
	case m.Owner != e.owner:
		return false, ErrForeignOwner
	case m.Revoked:
		return false, ErrMachineRevoked
	}
	changed := false
	if idx := slices.Index(e.unmountedMachines, m.Machine); idx >= 0 {
		e.unmountedMachines = slices.Delete(e.unmountedMachines, idx, idx+1)
		changed = true
	}
	if e.Mounted(m.Machine) {
		return changed, nil
	}
	e.mounts = append(e.mounts, Mount{Machine: m.Machine, AttachedAt: at})
	return true, nil
}

// ApplyApproval applies an agent-path approval: it mounts the machine into the
// branch's mount set and focuses it, since the agent asked for it to work
// there. Locked branches refuse agent-path approvals for unmounted machines.
func (e *BranchEnv) ApplyApproval(m MachineInfo, at time.Time) error {
	if e.EnvLocked() && !e.Mounted(m.Machine) {
		return ErrIsolatedBoundaryRefused
	}
	if _, err := e.AttachApproved(m, at); err != nil {
		return err
	}
	e.focus = Focus{Machine: m.Machine}
	e.focusWorldID = ""
	return nil
}

// Detach unmounts m and records it in unmounted_machines so auto-default never
// silently remounts it. When m was focused, focus falls back to: (1) the next
// remaining mounted machine, (2) the next remaining mounted world, (3) base
// sandbox (clear focus) when hasSandbox is true, or (4) keeps Focus{Machine: m}
// on sandboxless deployments with 0 remaining mounts so operations fail closed
// with *ErrMachineUnmounted.
func (e *BranchEnv) Detach(m kernel.MachineID, hasSandbox ...bool) error {
	if !e.Mounted(m) {
		return ErrMountNotActive
	}
	i := e.index(m)
	e.mounts = slices.Delete(e.mounts, i, i+1)
	if !e.WasUnmounted(m) {
		e.unmountedMachines = append(e.unmountedMachines, m)
	}
	if e.focus.Machine == m {
		sb := len(hasSandbox) > 0 && hasSandbox[0]
		switch {
		case len(e.mounts) > 0:
			e.focus = Focus{Machine: e.mounts[0].Machine}
			e.focusWorldID = ""
		case len(e.mountedWorlds) > 0:
			e.focus = Focus{}
			e.focusWorldID = e.mountedWorlds[0]
		case sb:
			e.focus = Focus{}
			e.focusWorldID = ""
		default:
			// Keep Focus{Machine: m} on sandboxless deployments with 0 mounts.
			e.focusWorldID = ""
		}
	}
	return nil
}

// MountWorld idempotently authorizes worldID on this branch.
func (e *BranchEnv) MountWorld(worldID string) bool {
	if worldID == "" || e.WorldMounted(worldID) {
		return false
	}
	e.mountedWorlds = append(e.mountedWorlds, worldID)
	return true
}

// DetachWorld removes worldID from the branch's mounted world set. If worldID
// was focused, focus falls back to the next mounted machine, next mounted
// world, or none.
func (e *BranchEnv) DetachWorld(worldID string) error {
	idx := slices.Index(e.mountedWorlds, worldID)
	if idx < 0 && e.focusWorldID != worldID {
		return ErrMountNotActive
	}
	if idx >= 0 {
		e.mountedWorlds = slices.Delete(e.mountedWorlds, idx, idx+1)
	}
	if e.focusWorldID == worldID {
		switch {
		case len(e.mounts) > 0:
			e.focus = Focus{Machine: e.mounts[0].Machine}
			e.focusWorldID = ""
		case len(e.mountedWorlds) > 0:
			e.focus = Focus{}
			e.focusWorldID = e.mountedWorlds[0]
		default:
			e.focus = Focus{}
			e.focusWorldID = ""
		}
	}
	return nil
}

// RevokeMachine drops m after its pairing was revoked; a focus on it
// becomes None. It reports whether anything changed.
func (e *BranchEnv) RevokeMachine(m kernel.MachineID) bool {
	if !e.Mounted(m) {
		return false
	}
	i := e.index(m)
	e.mounts = slices.Delete(e.mounts, i, i+1)
	if e.focus.Machine == m {
		e.focus = Focus{}
	}
	return true
}

// FocusMachine focuses a mounted machine. Already-mounted machines remain
// focusable even when EnvLocked is true; unmounted machines are refused.
func (e *BranchEnv) FocusMachine(m kernel.MachineID) error {
	if !e.Mounted(m) {
		if e.EnvLocked() {
			return ErrIsolatedBoundaryRefused
		}
		return ErrMountNotActive
	}
	e.focus = Focus{Machine: m}
	e.focusWorldID = ""
	return nil
}

func (e *BranchEnv) ClearFocus() {
	e.focus = Focus{}
	e.focusWorldID = ""
}

// FocusSandbox focuses a sandbox world; mounts are unchanged, so mounted
// machines stay mounted for a later switch back.
func (e *BranchEnv) FocusSandbox(f SandboxFocus) {
	e.focus = Focus{Sandbox: f}
	e.focusWorldID = ""
}

// FocusWorld pins the branch focus to a sandbox world by its immutable world ID
// along with its SandboxFocus metadata and ensures worldID is in MountedWorlds.
func (e *BranchEnv) FocusWorld(worldID string, f SandboxFocus) {
	e.focus = Focus{Sandbox: f}
	e.focusWorldID = worldID
	if worldID != "" {
		e.MountWorld(worldID)
	}
}

// Target resolves the focus to the machine to run on. A focused machine
// that is no longer mounted is *ErrMachineUnmounted; a sandbox focus or none
// is ErrNoFocus.
func (e *BranchEnv) Target() (kernel.MachineID, error) {
	switch {
	case e.focus.Machine == "":
		return "", ErrNoFocus
	case !e.Mounted(e.focus.Machine):
		return "", &ErrMachineUnmounted{Machine: e.focus.Machine}
	}
	return e.focus.Machine, nil
}
