package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/mochyai/mochy/internal/store"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

// ErrSandboxDenied is the access rule refusing a sandbox world the caller
// can name; Reason is the rule's (domain.ErrSandboxForeign or
// domain.ErrSandboxOtherSession). A world with no owner reads as
// ErrUnknownEnvironment instead.
type ErrSandboxDenied struct{ Reason error }

func (e *ErrSandboxDenied) Error() string { return "access denied: " + e.Reason.Error() }
func (e *ErrSandboxDenied) Unwrap() error { return e.Reason }

// ErrNoSandbox: the deployment runs no sandbox (the old "container
// sandboxes are not available on this server").
var ErrNoSandbox = errors.New("container sandboxes are not available on this server")

// SandboxView is one sandbox world as the agent and the user see it.
type SandboxView struct {
	NanoCPUs    int64
	MemoryBytes int64
	ID          string // the short ID (or WorldID if no container handle yet)
	WorldID     string
	Name        string
	Owner       kernel.OwnerID
	Tree        kernel.TreeID
	Image       string
	State       string // the provider's word: running, exited, created, stopped
	Status      string
	WorkDir     string
	Network     string
	Created     time.Time

	Trust               domain.Trust
	BoundaryID          string
	Persistent          bool
	IsDefault           bool
	Lifecycle           string
	Profile             domain.Profile
	CapabilityTier      domain.CapabilityTier
	StartupCmd          string
	SourceTreeID        kernel.TreeID
	SourceBranchID      kernel.BranchID
	SourceTitle         string
	LastActiveAt        time.Time
	StoppedAt           time.Time
	ReclaimAt           time.Time
	IdleTimeoutSec      int64
	IdleSleepAt         time.Time
	StoppedRetentionSec int64
	AutoDestroyAt       time.Time
	NeverAutoDestroy    bool
	ActiveHolds         []domain.HoldKind
	CanUpgradeSpec      bool

	ref execenv.Ref
	key execenv.WorldKey
}

// Running reports whether the world runs now.
func (v SandboxView) Running() bool { return v.State == "running" }

func viewOf(d execenv.Description) SandboxView {
	return SandboxView{
		NanoCPUs:    d.NanoCPUs,
		MemoryBytes: d.MemoryBytes,
		ID:          ShortID(d.Ref.Handle), Owner: d.Owner, Tree: kernel.TreeID(d.Label), Image: d.Image,
		State: d.State, Status: d.Status, WorkDir: d.WorkDir, Network: d.Network, Created: d.Created,
		ref: d.Ref, key: d.Key}
}

// ViewOfUserWorld projects a UserWorldView into a SandboxView.
func ViewOfUserWorld(v UserWorldView) SandboxView { return viewOfUserWorld(v) }

func viewOfUserWorld(v UserWorldView) SandboxView {
	id := ShortID(v.World.Handle)
	if id == "" {
		id = v.World.ID
	}
	return SandboxView{
		ID:                  id,
		WorldID:             v.World.ID,
		NanoCPUs:            v.NanoCPUs,
		MemoryBytes:         v.MemoryBytes,
		Name:                v.World.DisplayName(),
		Owner:               v.World.Owner,
		Image:               v.World.Image,
		State:               v.State,
		Status:              v.Status,
		WorkDir:             v.WorkDir,
		Network:             v.World.NetworkMode,
		Created:             v.World.CreatedAt,
		Trust:               v.World.Trust,
		BoundaryID:          v.World.BoundaryID,
		Persistent:          v.World.Persistent,
		IsDefault:           v.World.IsDefault,
		Lifecycle:           v.World.Lifecycle(),
		Profile:             v.World.Profile,
		CapabilityTier:      v.World.CapabilityTier,
		StartupCmd:          v.World.StartupCmd,
		SourceTreeID:        v.World.SourceTreeID,
		SourceBranchID:      v.World.SourceBranchID,
		SourceTitle:         v.SourceTitle,
		LastActiveAt:        v.World.LastActiveAt,
		StoppedAt:           v.World.StoppedAt,
		ReclaimAt:           v.ReclaimAt,
		IdleTimeoutSec:      v.IdleTimeoutSec,
		IdleSleepAt:         v.IdleSleepAt,
		StoppedRetentionSec: v.StoppedRetentionSec,
		AutoDestroyAt:       v.AutoDestroyAt,
		NeverAutoDestroy:    v.NeverAutoDestroy,
		ActiveHolds:         v.ActiveHolds,
		CanUpgradeSpec:      v.CanUpgradeSpec,
		ref:                 execenv.Ref{Provider: v.World.Provider, Handle: v.World.Handle},
		key:                 execenv.WorldKey(v.World.WorldKey),
	}
}

// Sandboxes are the sandbox worlds' use cases for the agent (create,
// switch, list) and the user (sandbox_user.go). Every one checks the access
// rule (domain.CheckSandboxBoundary) before Auth.
type Sandboxes struct {
	plan      SandboxPlan
	p         execenv.Provisioner
	inv       execenv.Inventory
	lifecycle *Lifecycle
	branches  BranchEnvRepo
	trees     CrossSessionRepo
}

// NewSandboxes is nil when the deployment has no sandbox or its provider
// cannot list its worlds.
func NewSandboxes(plan SandboxPlan, w Worlds, r Repos) *Sandboxes {
	p, ok := w[plan.Provider]
	if plan.Provider == "" || !ok {
		return nil
	}
	inv, ok := p.(execenv.Inventory)
	if !ok {
		return nil
	}
	return &Sandboxes{plan: plan, p: p, inv: inv, branches: r.Branches, trees: r.Trees}
}

// WithLifecycle attaches Lifecycle so Create, Switch, Get, and List route
// through environment_worlds and AcquireAndOpen.
func (u *Sandboxes) WithLifecycle(l *Lifecycle) *Sandboxes {
	if u != nil {
		u.lifecycle = l
	}
	return u
}

// agentScope is the access scope of the agent on branch e.
func (u *Sandboxes) agentScope(ctx context.Context, e *domain.BranchEnv) (domain.SandboxScope, error) {
	cross := false
	if !e.IsIsolated() {
		var err error
		cross, err = u.trees.CrossSession(ctx, e.Tree())
		if err != nil {
			return domain.SandboxScope{}, err
		}
	}
	return domain.SandboxScope{
		Auth:          u.plan.Auth,
		Owner:         e.Owner(),
		Tree:          e.Tree(),
		CrossSession:  cross,
		Boundary:      e.Boundary(),
		MountedWorlds: e.MountedWorlds(),
	}, nil
}

// describe is the world id names (a world ID or unique handle prefix), checked
// for s.
func (u *Sandboxes) describe(ctx context.Context, s domain.SandboxScope, id string) (SandboxView, error) {
	if id == "" || strings.ContainsAny(id, "/\\") {
		return SandboxView{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, id)
	}
	if u.lifecycle != nil {
		w, err := u.lifecycle.worlds.Get(ctx, id)
		if err == nil {
			return u.checkedView(ctx, s, w, id)
		}
		if !errors.Is(err, store.ErrNotFound) {
			return SandboxView{}, err
		}
	}
	d, err := u.inv.Describe(ctx, execenv.Ref{Provider: u.plan.Provider, Handle: id})
	if errors.Is(err, execenv.ErrNotFound) {
		return SandboxView{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, id)
	}
	if err != nil {
		return SandboxView{}, err
	}
	if u.lifecycle != nil && d.Key != "" {
		w, err := u.lifecycle.worlds.GetByKey(ctx, u.plan.Provider, string(d.Key))
		if err == nil {
			return u.checkedView(ctx, s, w, id)
		}
		if !errors.Is(err, store.ErrNotFound) {
			return SandboxView{}, err
		}
	}
	switch err := domain.CheckSandboxBoundary(s, d.Owner, kernel.TreeID(d.Label), domain.Boundary{}); {
	case errors.Is(err, domain.ErrSandboxNoOwner):
		return SandboxView{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, id)
	case err != nil:
		return SandboxView{}, &ErrSandboxDenied{Reason: err}
	}
	return viewOf(d), nil
}

func (u *Sandboxes) checkedView(ctx context.Context, s domain.SandboxScope, w domain.World, id string) (SandboxView, error) {
	if w.Reclaimed() {
		return SandboxView{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, id)
	}
	if err := domain.CheckSandboxWorld(s, w, ""); err != nil {
		if errors.Is(err, domain.ErrSandboxNoOwner) {
			return SandboxView{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, id)
		}
		return SandboxView{}, &ErrSandboxDenied{Reason: err}
	}
	v, err := u.lifecycle.viewForWorld(ctx, w)
	if err != nil {
		return SandboxView{}, err
	}
	return viewOfUserWorld(v), nil
}

// Create makes a new sandbox world for p's branch b and focuses it (the
// agent's Environment create action). When Lifecycle is wired, it creates a
// non-persistent isolated world (low friction). When callExec is non-empty,
// its WorldKey is derived deterministically from callExec so a crash replay
// reuses the same sandbox instead of creating a duplicate.
func (u *Sandboxes) Create(ctx context.Context, p kernel.Principal, b kernel.BranchID, callExec kernel.ExecID) (SandboxView, error) {
	if err := u.plan.require(ctx, p.Owner); err != nil {
		return SandboxView{}, err
	}
	e, _, err := ownBranch(ctx, u.branches, p, b)
	if err != nil {
		return SandboxView{}, err
	}
	if u.lifecycle != nil {
		boundary := e.Boundary()
		if !boundary.IsIsolated() {
			bid := string(callExec)
			if bid == "" {
				bid = randomHex(16)
			}
			boundary = domain.IsolatedBoundary(bid)
		}
		var key string
		if callExec != "" {
			key = IsolatedWorldKey(boundary.ID) + "/exec/" + string(callExec)
		} else {
			key = IsolatedWorldKey(boundary.ID) + "/" + randomHex(8)
		}
		name := "临时沙箱"
		if u.lifecycle.branchAccess != nil {
			if title, err := u.lifecycle.branchAccess.BranchTitle(ctx, e.Owner(), e.Branch()); err == nil && title != "" {
				name = "临时沙箱 · " + title
			}
		}
		opened, err := u.lifecycle.AcquireAndOpen(ctx, AcquireReq{
			Owner:          e.Owner(),
			WorldKey:       key,
			Name:           name,
			SourceTreeID:   e.Tree(),
			SourceBranchID: e.Branch(),
			Boundary:       boundary,
			Persistent:     false,
		})
		if err != nil {
			return SandboxView{}, err
		}
		defer opened.Release()
		if err := u.focusWorld(ctx, p, b, opened.Row.ID, domain.SandboxFocus{Key: opened.Row.WorldKey, Handle: opened.World.Ref().Handle}); err != nil {
			return SandboxView{}, err
		}
		uv, err := u.lifecycle.viewForWorld(ctx, opened.Row)
		if err != nil {
			return SandboxView{}, err
		}
		v := viewOfUserWorld(uv)
		if v.WorkDir == "" {
			if t, rerr := opened.World.FS().Resolve(ctx, "."); rerr == nil {
				v.WorkDir = t.Path
			}
		}
		return v, nil
	}
	key := newSandboxKey(callExec)
	if e.IsIsolated() {
		if callExec != "" {
			key = execenv.WorldKey(IsolatedWorldKey(e.Boundary().ID) + "/" + string(callExec))
		} else {
			key = execenv.WorldKey(IsolatedWorldKey(e.Boundary().ID) + "/" + randomHex(12))
		}
	}
	ref, err := u.p.Ensure(ctx, key, sandboxSpec(e))
	if err != nil {
		return SandboxView{}, err
	}
	if err := u.focusWorld(ctx, p, b, "", domain.SandboxFocus{Key: string(key), Handle: ref.Handle}); err != nil {
		return SandboxView{}, err
	}
	d, err := u.inv.Describe(ctx, ref)
	if err != nil {
		return SandboxView{}, err
	}
	return u.withWorkDir(ctx, viewOf(d))
}

func newSandboxKey(callExec kernel.ExecID) execenv.WorldKey {
	if callExec != "" {
		return execenv.WorldKey("new/" + string(callExec))
	}
	return execenv.WorldKey("new/" + kernel.RandomHex(12))
}

// Switch focuses p's branch b on the sandbox world id. The world is not
// started here; the next operation ensures it.
func (u *Sandboxes) Switch(ctx context.Context, p kernel.Principal, b kernel.BranchID, id string) (SandboxView, error) {
	if err := u.plan.require(ctx, p.Owner); err != nil {
		return SandboxView{}, err
	}
	e, _, err := ownBranch(ctx, u.branches, p, b)
	if err != nil {
		return SandboxView{}, err
	}
	s, err := u.agentScope(ctx, e)
	if err != nil {
		return SandboxView{}, err
	}
	v, err := u.describe(ctx, s, id)
	if err != nil {
		return SandboxView{}, err
	}
	f := domain.SandboxFocus{Key: string(v.key), Handle: v.ref.Handle}
	if v.Owner != e.Owner() {
		// Only with auth off: another owner's key would not ensure for
		// this one, so the world is used as it is.
		f.Key = ""
	}
	if err := u.focusWorld(ctx, p, b, v.WorldID, f); err != nil {
		return SandboxView{}, err
	}
	return v, nil
}

func (u *Sandboxes) focusWorld(ctx context.Context, p kernel.Principal, b kernel.BranchID, worldID string, f domain.SandboxFocus) error {
	return changeBranch(ctx, u.branches, p, b, func(e *domain.BranchEnv) (bool, error) {
		if e.Focus() == (domain.Focus{Sandbox: f}) && e.FocusWorldID() == worldID {
			return false, nil
		}
		if worldID != "" {
			e.FocusWorld(worldID, f)
		} else {
			e.FocusSandbox(f)
		}
		return true, nil
	})
}

// Get is the sandbox world id for the agent on p's branch b.
func (u *Sandboxes) Get(ctx context.Context, p kernel.Principal, b kernel.BranchID, id string) (SandboxView, error) {
	if err := u.plan.require(ctx, p.Owner); err != nil {
		return SandboxView{}, err
	}
	e, _, err := ownBranch(ctx, u.branches, p, b)
	if err != nil {
		return SandboxView{}, err
	}
	s, err := u.agentScope(ctx, e)
	if err != nil {
		return SandboxView{}, err
	}
	return u.describe(ctx, s, id)
}

// List is the owner's sandbox worlds for the agent on p's branch b: those
// of its tree, or with all every one of the owner's, which grants the tree
// the owner's other conversations from then on. Isolated branches never grant
// cross-session access and only see worlds in their own boundary.
func (u *Sandboxes) List(ctx context.Context, p kernel.Principal, b kernel.BranchID, all bool) ([]SandboxView, error) {
	if allowed, err := u.plan.Allows(ctx, p.Owner); err != nil || !allowed {
		return []SandboxView{}, err
	}
	e, _, err := ownBranch(ctx, u.branches, p, b)
	if err != nil {
		return nil, err
	}
	if u.lifecycle != nil {
		if all && !e.IsIsolated() {
			if err := u.trees.GrantCrossSession(ctx, e.Tree()); err != nil {
				return nil, err
			}
		}
		var rows []domain.World
		if e.IsIsolated() {
			rows, err = u.lifecycle.worlds.ListByOwner(ctx, e.Owner(), false)
		} else {
			rows, err = u.lifecycle.listOwnedWorlds(ctx, e.Owner())
		}
		if err != nil {
			return nil, err
		}
		out := make([]SandboxView, 0, len(rows))
		for _, w := range rows {
			if e.IsIsolated() {
				if !w.Boundary().Equal(e.Boundary()) && !e.WorldMounted(w.ID) {
					continue
				}
			} else if !all && !w.IsPrimary() && w.ID != e.FocusWorldID() && !(w.Trust == domain.TrustPersonal && w.Persistent) {
				continue
			}
			v, err := u.lifecycle.viewForWorld(ctx, w)
			if err != nil {
				return nil, err
			}
			out = append(out, viewOfUserWorld(v))
		}
		return out, nil
	}
	if e.IsIsolated() {
		ds, err := u.inv.Owned(ctx, e.Owner())
		if err != nil {
			return nil, err
		}
		prefix := IsolatedWorldKey(e.Boundary().ID)
		out := make([]SandboxView, 0)
		for _, d := range ds {
			if strings.HasPrefix(string(d.Key), prefix) {
				out = append(out, viewOf(d))
			}
		}
		return out, nil
	}
	ds, err := u.inv.Owned(ctx, e.Owner())
	if err != nil {
		return nil, err
	}
	if all {
		if err := u.trees.GrantCrossSession(ctx, e.Tree()); err != nil {
			return nil, err
		}
	}
	out := make([]SandboxView, 0, len(ds))
	for _, d := range ds {
		if all || kernel.TreeID(d.Label) == e.Tree() {
			out = append(out, viewOf(d))
		}
	}
	return out, nil
}

// withWorkDir fills v's work dir from the world itself when the provider
// has not probed it yet.
func (u *Sandboxes) withWorkDir(ctx context.Context, v SandboxView) (SandboxView, error) {
	w, err := u.p.Open(ctx, v.ref)
	if err != nil {
		return SandboxView{}, err
	}
	t, err := w.FS().Resolve(ctx, ".")
	if err != nil {
		return SandboxView{}, err
	}
	v.WorkDir = t.Path
	return v, nil
}
