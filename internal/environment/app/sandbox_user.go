package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
)

var (
	// ErrSandboxNotRunning: the world exists but does not run, so it has
	// no file browser, terminal or upload (the old container_not_running).
	ErrSandboxNotRunning = errors.New("container is not running")
	// ErrTerminalLimit: too many terminals are open (the old 429).
	ErrTerminalLimit = errors.New("too many active terminal sessions")
)

// Environment is one entry of the user's environment list: a sandbox world
// or one of their machines, exactly one of the two set.
type Environment struct {
	Sandbox *SandboxView
	Machine *machinedomain.StatusView
}

// UserEnvironments are the user's own paths onto their environments (the
// old /v1/containers routes): not confined to one conversation, so the
// tree half of the access rule does not apply. A machine is accessed through its owner's paired connection.
type UserEnvironments struct {
	machine   execenv.Provisioner
	limits    *TerminalLimits
	sb        *Sandboxes // nil without a sandbox
	lifecycle *Lifecycle // nil in legacy setups without worlds table
	status    MachineStatus
}

func NewUserEnvironments(sb *Sandboxes, s MachineStatus) *UserEnvironments {
	var lc *Lifecycle
	if sb != nil {
		lc = sb.lifecycle
	}
	return &UserEnvironments{sb: sb, lifecycle: lc, status: s, limits: NewTerminalLimits()}
}

// WithMachines enables direct owner access, independently of agent mounts.
func (u *UserEnvironments) WithMachines(provider execenv.Provisioner) *UserEnvironments {
	u.machine = provider
	return u
}

// WithLifecycle attaches Lifecycle so user environment routes use
// environment_worlds, auto-wake hibernated worlds, and hold io/terminal holds.
func (u *UserEnvironments) WithLifecycle(l *Lifecycle) *UserEnvironments {
	u.lifecycle = l
	if u.sb != nil {
		u.sb.WithLifecycle(l)
	}
	return u
}

// Lifecycle returns the wired Lifecycle coordinator, or nil if absent.
func (u *UserEnvironments) Lifecycle() *Lifecycle { return u.lifecycle }

func (u *UserEnvironments) scope(p kernel.Principal) domain.SandboxScope {
	return domain.SandboxScope{Auth: u.sb.plan.Auth, Owner: p.Owner}
}

// List is p's sandbox worlds, then p's machines (revoked ones left out).
func (u *UserEnvironments) List(ctx context.Context, p kernel.Principal) ([]Environment, error) {
	var out []Environment
	if u.lifecycle != nil {
		views, err := u.lifecycle.ListUserWorlds(ctx, p)
		if err != nil {
			return nil, err
		}
		for _, wv := range views {
			v := viewOfUserWorld(wv)
			out = append(out, Environment{Sandbox: &v})
		}
	} else if u.sb != nil {
		allowed, err := u.sb.plan.Allows(ctx, p.Owner)
		if err != nil {
			return nil, err
		}
		if allowed {
			ds, err := u.sb.inv.Owned(ctx, p.Owner)
			if err != nil {
				return nil, err
			}
			for _, d := range ds {
				v := viewOf(d)
				out = append(out, Environment{Sandbox: &v})
			}
		}
	}
	ms, err := u.status.ListMachines(ctx, p)
	if err != nil {
		return nil, err
	}
	for i := range ms {
		if ms[i].Presence != machinedomain.PresenceRevoked {
			out = append(out, Environment{Machine: &ms[i]})
		}
	}
	return out, nil
}

// Get is p's environment id: one of p's machines, else a sandbox world.
func (u *UserEnvironments) Get(ctx context.Context, p kernel.Principal, id string) (Environment, error) {
	st, err := ownedStatus(ctx, u.status, p.Owner, kernel.MachineID(id))
	if err == nil {
		return Environment{Machine: &st}, nil
	}
	if !errors.Is(err, ErrUnknownEnvironment) {
		return Environment{}, err
	}
	if u.lifecycle != nil {
		wv, err := u.lifecycle.GetUserWorld(ctx, p, id)
		if err != nil {
			return Environment{}, err
		}
		v := viewOfUserWorld(wv)
		return Environment{Sandbox: &v}, nil
	}
	if u.sb == nil {
		return Environment{}, err
	}
	if err := u.sb.plan.require(ctx, p.Owner); err != nil {
		return Environment{}, err
	}
	v, err := u.sb.describe(ctx, u.scope(p), id)
	if err != nil {
		return Environment{}, err
	}
	return Environment{Sandbox: &v}, nil
}

// openUserSandbox wakes and holds a sandbox already resolved by Get.
func (u *UserEnvironments) openUserSandbox(ctx context.Context, p kernel.Principal, v SandboxView, holdKind domain.HoldKind, needOpen bool) (execenv.World, SandboxView, func(), error) {
	if u.lifecycle != nil && v.WorldID != "" {
		var hold *domain.Hold
		if holdKind != "" {
			hold = &domain.Hold{
				HoldKey:       string(holdKind) + ":" + randomHex(8),
				Kind:          holdKind,
				PreventsSleep: true,
				AttemptID:     randomHex(8),
			}
		}
		opened, err := u.lifecycle.AcquireAndOpen(ctx, AcquireReq{
			Owner:    p.Owner,
			WorldID:  v.WorldID,
			Boundary: domain.Boundary{Trust: v.Trust, ID: v.BoundaryID},
			Hold:     hold,
		})
		if err != nil {
			return nil, SandboxView{}, nil, err
		}
		v.ref = opened.World.Ref()
		v.ID = ShortID(v.ref.Handle)
		return opened.World, v, opened.Release, nil
	}
	ref := v.ref
	if !v.Running() {
		if v.key == "" {
			return nil, SandboxView{}, nil, ErrSandboxNotRunning
		}
		woken, err := u.sb.p.Ensure(ctx, v.key, execenv.Spec{Owner: v.Owner, Label: execenv.Label(v.Tree)})
		if err != nil {
			return nil, SandboxView{}, nil, err
		}
		ref = woken
		v.ref = woken
	}
	if !needOpen {
		return nil, v, func() {}, nil
	}
	w, err := u.sb.p.Open(ctx, ref)
	if err != nil {
		return nil, SandboxView{}, nil, err
	}
	return w, v, func() {}, nil
}

// userWorld opens the selected machine or sandbox for file operations.
func (u *UserEnvironments) userWorld(ctx context.Context, p kernel.Principal, id string, hold domain.HoldKind) (execenv.World, string, func(), error) {
	e, err := u.Get(ctx, p, id)
	if err != nil {
		return nil, "", nil, err
	}
	if m := e.Machine; m != nil {
		ref, err := u.machineRef(ctx, p, m)
		if err != nil {
			return nil, "", nil, err
		}
		w, err := u.machine.Open(ctx, ref)
		return w, "", func() {}, err
	}
	w, v, release, err := u.openUserSandbox(ctx, p, *e.Sandbox, hold, true)
	return w, v.WorldID, release, err
}

func (u *UserEnvironments) machineRef(ctx context.Context, p kernel.Principal, m *machinedomain.StatusView) (execenv.Ref, error) {
	if u.machine == nil {
		return execenv.Ref{}, execenv.ErrUnsupported
	}
	if m.Presence != machinedomain.PresenceOnline {
		return execenv.Ref{}, execenv.ErrOffline
	}
	return u.machine.Ensure(ctx, MachineKey(m.ID), machineSpec(p.Owner))
}

// Browser provides access to the owner's files. Only managed worlds need an IO hold.
func (u *UserEnvironments) Browser(ctx context.Context, p kernel.Principal, id string) (execenv.Browser, error) {
	w, worldID, release, err := u.userWorld(ctx, p, id, "")
	if err != nil {
		return nil, err
	}
	defer release()
	b, err := w.Browser(ctx)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, fmt.Errorf("%w: file browser", execenv.ErrUnsupported)
	}
	if u.lifecycle == nil || worldID == "" {
		return b, nil
	}
	return &heldBrowser{b: b, lc: u.lifecycle, worldID: worldID}, nil
}

type heldBrowser struct {
	b       execenv.Browser
	lc      *Lifecycle
	worldID string
}

func (h *heldBrowser) ListFiles(ctx context.Context, path string, scanLimit int) ([]execenv.BrowseEntry, bool, error) {
	hold := domain.Hold{
		WorldID:       h.worldID,
		HoldKey:       "io:ls:" + randomHex(8),
		Kind:          domain.HoldIO,
		PreventsSleep: true,
		AttemptID:     randomHex(8),
	}
	if _, err := h.lc.AcquireHold(ctx, h.worldID, hold); err != nil {
		return nil, false, err
	}
	defer func() {
		if _, rerr := h.lc.ReleaseHold(ctx, h.worldID, hold.HoldKey, hold.AttemptID); rerr != nil {
			h.lc.log.WarnContext(context.WithoutCancel(ctx), "environment: release browser ls hold failed", "world_id", h.worldID, "err", rerr)
		}
	}()
	return h.b.ListFiles(ctx, path, scanLimit)
}

func (h *heldBrowser) OpenFile(ctx context.Context, path string) (execenv.BrowseFile, error) {
	return h.openWithHold(ctx, func() (execenv.BrowseFile, error) {
		return h.b.OpenFile(ctx, path)
	})
}

func (h *heldBrowser) OpenFileRange(ctx context.Context, path string, offset, length int64) (execenv.BrowseFile, error) {
	return h.openWithHold(ctx, func() (execenv.BrowseFile, error) {
		return h.b.OpenFileRange(ctx, path, offset, length)
	})
}

func (h *heldBrowser) openWithHold(ctx context.Context, open func() (execenv.BrowseFile, error)) (execenv.BrowseFile, error) {
	hold := domain.Hold{
		WorldID:       h.worldID,
		HoldKey:       "io:file:" + randomHex(8),
		Kind:          domain.HoldIO,
		PreventsSleep: true,
		AttemptID:     randomHex(8),
	}
	if _, err := h.lc.AcquireHold(ctx, h.worldID, hold); err != nil {
		return execenv.BrowseFile{}, err
	}
	f, err := open()
	if err != nil {
		if _, rerr := h.lc.ReleaseHold(ctx, h.worldID, hold.HoldKey, hold.AttemptID); rerr != nil {
			h.lc.log.WarnContext(context.WithoutCancel(ctx), "environment: release browser open hold failed", "world_id", h.worldID, "err", rerr)
		}
		return execenv.BrowseFile{}, err
	}
	var once sync.Once
	f.ReadCloser = &heldReadCloser{
		ReadCloser: f.ReadCloser,
		onClose: func() {
			once.Do(func() {
				if _, rerr := h.lc.ReleaseHold(context.WithoutCancel(ctx), h.worldID, hold.HoldKey, hold.AttemptID); rerr != nil {
					h.lc.log.WarnContext(context.WithoutCancel(ctx), "environment: release browser close hold failed", "world_id", h.worldID, "err", rerr)
				}
			})
		},
	}
	return f, nil
}

type heldReadCloser struct {
	io.ReadCloser
	onClose func()
}

func (h *heldReadCloser) Close() error {
	err := h.ReadCloser.Close()
	h.onClose()
	return err
}

// TerminalSession retains the access check for the environment actually
// opened. A machine session has no sandbox plan.
type TerminalSession struct {
	term  execenv.Terminal
	plan  SandboxPlan
	owner kernel.OwnerID
}

func (s *TerminalSession) Read(p []byte) (int, error)  { return s.term.Read(p) }
func (s *TerminalSession) Write(p []byte) (int, error) { return s.term.Write(p) }
func (s *TerminalSession) Close() error                { return s.term.Close() }
func (s *TerminalSession) Resize(ctx context.Context, rows, cols uint16) error {
	return s.term.Resize(ctx, rows, cols)
}
func (s *TerminalSession) Waiter() execenv.TerminalWaiter { return s.term.Waiter() }

func (s *TerminalSession) CheckAccess(ctx context.Context) error {
	return s.plan.require(ctx, s.owner)
}

// OpenTerminal shares per-user and per-environment limits across providers.
func (u *UserEnvironments) OpenTerminal(ctx context.Context, p kernel.Principal, id string, rows, cols uint16) (*TerminalSession, func(), error) {
	env, err := u.Get(ctx, p, id)
	if err != nil {
		return nil, nil, err
	}
	spec := execenv.TermSpec{Rows: rows, Cols: cols}
	var ref execenv.Ref
	var provider execenv.Provisioner
	var limitKey string
	releaseHold := func() {}
	if m := env.Machine; m != nil {
		ref, err = u.machineRef(ctx, p, m)
		if err != nil {
			return nil, nil, err
		}
		provider = u.machine
		limitKey = "machine:" + string(m.ID)
	} else {
		_, v, release, err := u.openUserSandbox(ctx, p, *env.Sandbox, domain.HoldTerminal, false)
		if err != nil {
			return nil, nil, err
		}
		provider, ref, releaseHold = u.sb.p, v.ref, release
		limitKey = v.WorldID
		if limitKey == "" {
			limitKey = ref.Handle
		}
	}
	releaseLimit, err := u.limits.acquire(string(p.Owner), limitKey)
	if err != nil {
		releaseHold()
		return nil, nil, err
	}
	t, err := provider.AttachTerminal(ctx, ref, spec)
	if err != nil {
		releaseLimit()
		releaseHold()
		return nil, nil, err
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			releaseLimit()
			releaseHold()
		})
	}
	session := &TerminalSession{term: t, owner: p.Owner}
	if env.Sandbox != nil {
		session.plan = u.sb.plan
	}
	return session, release, nil
}

// uploadedFile is an upload's name when nothing is left of its own.
const uploadedFile = "uploaded_file"

// Upload writes data as name in the work dir of the selected environment
// (auto-waking stopped worlds and holding an io hold during the transfer).
func (u *UserEnvironments) Upload(ctx context.Context, p kernel.Principal, id, name string, data io.Reader) (string, string, error) {
	name = filesdomain.CleanName(name)
	if name == "" {
		name = uploadedFile
	}
	w, _, releaseHold, err := u.userWorld(ctx, p, id, domain.HoldIO)
	if err != nil {
		return "", "", err
	}
	defer releaseHold()
	t, err := w.FS().Resolve(ctx, name)
	if err != nil {
		return "", "", err
	}
	b, err := io.ReadAll(data)
	if err != nil {
		return "", "", err
	}
	if _, err := w.FS().Write(ctx, t, b, execenv.Any()); err != nil {
		return "", "", err
	}
	return name, t.Path, nil
}

// The old terminal limits: per user, per world and in all.
const (
	terminalsPerOwner = 3
	terminalsPerWorld = 2
	terminalsInAll    = 100
)

// TerminalLimits counts the open terminals of this process, as the old
// server counted its own.
type TerminalLimits struct {
	mu     sync.Mutex
	owners map[string]int
	worlds map[string]int
	inAll  int
}

func NewTerminalLimits() *TerminalLimits {
	return &TerminalLimits{owners: map[string]int{}, worlds: map[string]int{}}
}

// acquire takes a place for owner's terminal on world; release, called
// once or more, frees it.
func (l *TerminalLimits) acquire(owner, world string) (func(), error) {
	if owner == "" {
		owner = "anonymous"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inAll >= terminalsInAll || l.owners[owner] >= terminalsPerOwner || l.worlds[world] >= terminalsPerWorld {
		return nil, ErrTerminalLimit
	}
	l.inAll++
	l.owners[owner]++
	l.worlds[world]++
	var once sync.Once
	return func() { once.Do(func() { l.release(owner, world) }) }, nil
}

func (l *TerminalLimits) release(owner, world string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inAll--
	if l.owners[owner]--; l.owners[owner] == 0 {
		delete(l.owners, owner)
	}
	if l.worlds[world]--; l.worlds[world] == 0 {
		delete(l.worlds, world)
	}
}
