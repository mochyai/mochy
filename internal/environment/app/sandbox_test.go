//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
)

// inventory is the fake provider with the Inventory a sandbox provider
// has: it remembers what each Ensure made.
type inventory struct {
	*fake.Provisioner
	mu     sync.Mutex
	worlds map[string]execenv.Description // by handle
	stops  map[string]bool                // handles that do not run
}

func newInventory(t *testing.T) *inventory {
	return &inventory{Provisioner: fake.NewBackend(t.TempDir()).New(), worlds: map[string]execenv.Description{}, stops: map[string]bool{}}
}

func (p *inventory) driver() execenv.Driver {
	return execenv.Driver{
		Provisioner:   p,
		Inventory:     p,
		Suspender:     p,
		VolumeCleaner: p,
		Dialer:        p,
		DaemonInfo:    p,
	}
}

func (p *inventory) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	ref, err := p.Provisioner.Ensure(ctx, key, spec)
	if err != nil {
		return ref, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.worlds[ref.Handle] = execenv.Description{Ref: ref, Owner: spec.Owner, Label: spec.Label, Key: key, Image: "img"}
	return ref, nil
}

func (p *inventory) Describe(ctx context.Context, ref execenv.Ref) (execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for h, d := range p.worlds {
		if strings.HasPrefix(h, ref.Handle) {
			if _, err := p.Inspect(ctx, d.Ref); err != nil {
				return execenv.Description{}, err
			}
			d.State = "running"
			if p.stops[h] {
				d.State = "exited"
			}
			return d, nil
		}
	}
	return execenv.Description{}, execenv.ErrNotFound
}

func (p *inventory) Owned(ctx context.Context, o kernel.OwnerID) ([]execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []execenv.Description
	for _, d := range p.worlds {
		if _, err := p.Inspect(ctx, d.Ref); err == nil && d.Owner == o {
			out = append(out, d)
		}
	}
	return out, nil
}

// add records a world made outside Ensure with owner and tree labels.
func (p *inventory) add(t *testing.T, o kernel.OwnerID, tree kernel.TreeID) string {
	t.Helper()
	ref, err := p.Provisioner.Ensure(context.Background(), execenv.WorldKey("outside-"+string(o)+"-"+string(tree)), execenv.Spec{Owner: "someone"})
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.worlds[ref.Handle] = execenv.Description{Ref: ref, Owner: o, Label: execenv.Label(tree)}
	return ref.Handle
}

var _ execenv.Inventory = (*inventory)(nil)

// memTrees is an in-memory CrossSessionRepo.
type memTrees struct {
	mu      sync.Mutex
	granted map[kernel.TreeID]bool
}

func (m *memTrees) CrossSession(_ context.Context, t kernel.TreeID) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.granted[t], nil
}

func (m *memTrees) GrantCrossSession(_ context.Context, t kernel.TreeID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.granted[t] = true
	return nil
}

type sandboxHarness struct {
	*harness
	inv *inventory
	sb  *Sandboxes
}

// newSandboxHarness is newHarness on a deployment with a sandbox.
func newSandboxHarness(t *testing.T, auth bool) *sandboxHarness {
	t.Helper()
	h := newHarness(t)
	inv := newInventory(t)
	r := Repos{Branches: h.branches, Trees: &memTrees{granted: map[kernel.TreeID]bool{}}, Defaults: h.defaults}
	plan := SandboxPlan{Provider: fake.ProviderID, Auth: auth}
	w := Worlds{MachineProvider: execenv.Driver{Provisioner: h.worlds}, fake.ProviderID: inv.driver()}
	var err error
	if h.resolve, err = NewResolveWorld(r, w, plan, h.machines, h.status, h.clock); err != nil {
		t.Fatal(err)
	}
	return &sandboxHarness{harness: h, inv: inv, sb: NewSandboxes(plan, w, r)}
}

// call runs one tool call's first operation on branch b and returns its
// world and what it made.
func (h *sandboxHarness) call(t *testing.T, b kernel.BranchID) (execenv.World, *Created) {
	t.Helper()
	ctx := context.Background()
	w, err := h.resolve.Do(ctx, b)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	cw := CallWorld(w)
	if _, err := cw.FS().Resolve(ctx, "x"); err != nil {
		t.Fatalf("first operation: %v", err)
	}
	return cw, cw.(*lazyWorld).Created()
}

// A branch with no focus gets its default world on its first operation;
// that call notes it, later calls do not; a forked branch shares it.
func TestSandboxAutoCreatedOnFirstOperation(t *testing.T) {
	t.Parallel()
	h := newSandboxHarness(t, true)
	w, c := h.call(t, root)
	if c == nil || c.ID != ShortID(w.Ref().Handle) || c.WorkDir == "" || c.Image != "img" {
		t.Fatalf("Created = %+v, want the new world", c)
	}
	f := h.branches.snap(t, root).Focus
	if f.Sandbox != (domain.SandboxFocus{Key: "branch/" + string(root), Handle: w.Ref().Handle}) || f.Machine != "" {
		t.Fatalf("focus = %+v", f)
	}
	if _, c := h.call(t, root); c != nil {
		t.Fatalf("second call noted %+v", c)
	}
	if _, err := InheritFocus(context.Background(), h.branches, owner, tree, root, "b2"); err != nil {
		t.Fatal(err)
	}
	if w2, c := h.call(t, "b2"); c != nil || w2.Ref() != w.Ref() {
		t.Fatalf("forked branch: %v %+v, want the parent's world", w2.Ref(), c)
	}
}

// Concurrent first operations make one world and one note.
func TestSandboxConcurrentFirstOperations(t *testing.T) {
	t.Parallel()
	h := newSandboxHarness(t, true)
	var mu sync.Mutex
	var notes int
	refs := map[execenv.Ref]bool{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			w, c := h.call(t, root)
			mu.Lock()
			defer mu.Unlock()
			refs[w.Ref()] = true
			if c != nil {
				notes++
			}
		})
	}
	wg.Wait()
	if len(refs) != 1 || notes != 1 {
		t.Fatalf("%d worlds, %d notes; want 1, 1", len(refs), notes)
	}
}

// A focused world that broke (gone) is replaced by the next call, which
// notes the new one.
func TestSandboxFocusHeals(t *testing.T) {
	t.Parallel()
	h := newSandboxHarness(t, true)
	w, _ := h.call(t, root)
	if err := h.inv.Destroy(context.Background(), w.Ref()); err != nil {
		t.Fatal(err)
	}
	w2, c := h.call(t, root)
	if c == nil || w2.Ref() == w.Ref() || h.branches.snap(t, root).Focus.Sandbox.Handle != w2.Ref().Handle {
		t.Fatalf("after the world broke: %v %+v", w2.Ref(), c)
	}
	// A switched-to world without a key that is gone falls back to the
	// branch's default; the branch's world changed, so the call notes it.
	other := h.inv.add(t, owner, tree)
	if _, err := h.sb.Switch(context.Background(), me, root, other); err != nil {
		t.Fatal(err)
	}
	if err := h.inv.Destroy(context.Background(), execenv.Ref{Provider: fake.ProviderID, Handle: other}); err != nil {
		t.Fatal(err)
	}
	if w3, c := h.call(t, root); c == nil || w3.Ref() != w2.Ref() {
		t.Fatalf("fallback: %v %+v, want the default world again", w3.Ref(), c)
	}
}

// use_environment with no ID makes a world and focuses it; the call after
// works there and notes nothing.
func TestSandboxCreateFocuses(t *testing.T) {
	t.Parallel()
	h := newSandboxHarness(t, true)
	v, err := h.sb.Create(context.Background(), me, root, "exec-1")
	if err != nil || v.WorkDir == "" || v.Image != "img" {
		t.Fatalf("Create = %+v, %v", v, err)
	}
	if w, c := h.call(t, root); c != nil || ShortID(w.Ref().Handle) != v.ID {
		t.Fatalf("after Create: %v %+v, want %s", w.Ref(), c, v.ID)
	}
	// Replaying Create with the same callExec reuses the deterministic WorldKey.
	v2, err := h.sb.Create(context.Background(), me, root, "exec-1")
	if err != nil || v2.ID != v.ID {
		t.Fatalf("replay Create = %+v, %v; want same ID %s", v2, err, v.ID)
	}
	// A distinct callExec creates a separate sandbox.
	v3, err := h.sb.Create(context.Background(), me, root, "exec-2")
	if err != nil || v3.ID == v.ID {
		t.Fatalf("distinct Create = %+v, %v; want new ID != %s", v3, err, v.ID)
	}
}

// Switch, Get and List follow the old access rule: another owner's world
// is refused, a world with no owner is unknown, another conversation's is
// refused until the agent listed all of them, and with auth off any world
// may be used.
func TestSandboxAccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	mine, other, theirs, ownerless := h.inv.add(t, owner, tree), h.inv.add(t, owner, "t-other"), h.inv.add(t, "o2", tree), h.inv.add(t, "", tree)
	var denied *ErrSandboxDenied
	if _, err := h.sb.Switch(ctx, me, root, theirs[:12]); !errors.As(err, &denied) || !errors.Is(err, domain.ErrSandboxForeign) {
		t.Fatalf("another owner's: %v", err)
	}
	if _, err := h.sb.Get(ctx, me, root, ownerless); !errors.Is(err, ErrUnknownEnvironment) {
		t.Fatalf("no owner: %v", err)
	}
	if _, err := h.sb.Get(ctx, me, root, "nosuch"); !errors.Is(err, ErrUnknownEnvironment) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := h.sb.Switch(ctx, me, root, other); !errors.Is(err, domain.ErrSandboxOtherSession) {
		t.Fatalf("another session's: %v", err)
	}
	vs, err := h.sb.List(ctx, me, root, false)
	if err != nil || len(vs) != 1 || vs[0].ID != ShortID(mine) {
		t.Fatalf("session list = %+v, %v", vs, err)
	}
	if vs, err := h.sb.List(ctx, me, root, true); err != nil || len(vs) != 2 {
		t.Fatalf("all = %+v, %v", vs, err)
	}
	if v, err := h.sb.Switch(ctx, me, root, other); err != nil || v.ID != ShortID(other) {
		t.Fatalf("after listing all: %+v, %v", v, err)
	}
	off := newSandboxHarness(t, false)
	theirs = off.inv.add(t, "o2", "t-other")
	if _, err := off.sb.Switch(ctx, me, root, theirs); err != nil {
		t.Fatalf("auth off: %v", err)
	}
	if f := off.branches.snap(t, root).Focus.Sandbox; f.Key != "" || f.Handle != theirs {
		t.Fatalf("auth off focus = %+v, want the world as it is", f)
	}
}

// The user's paths: machines and worlds listed, another owner's world
// refused, browsing and the terminal only on a running world.
func TestUserEnvironments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	u := NewUserEnvironments(h.sb, h.status)
	mine, theirs := h.inv.add(t, owner, "t-any"), h.inv.add(t, "o2", tree)
	env, err := u.Get(ctx, me, mine[:12])
	if err != nil || env.Sandbox == nil || env.Sandbox.ID != ShortID(mine) {
		t.Fatalf("Get = %+v, %v", env, err)
	}
	if env, err := u.Get(ctx, me, string(laptop)); err != nil || env.Machine == nil {
		t.Fatalf("Get machine = %+v, %v", env, err)
	}
	if _, err := u.Get(ctx, me, theirs); !errors.Is(err, domain.ErrSandboxForeign) {
		t.Fatalf("another owner's: %v", err)
	}
	if _, err := u.Browser(ctx, me, string(laptop)); !errors.Is(err, execenv.ErrUnsupported) {
		t.Fatalf("a machine's browser: %v", err)
	}
	h.inv.stops[mine] = true
	if _, err := u.Browser(ctx, me, mine); !errors.Is(err, ErrSandboxNotRunning) {
		t.Fatalf("a stopped world's browser: %v", err)
	}
	if _, _, err := u.OpenTerminal(ctx, me, mine, 24, 80); !errors.Is(err, ErrSandboxNotRunning) {
		t.Fatalf("a stopped world's terminal: %v", err)
	}
	if _, _, err := u.Upload(ctx, me, mine, "../a.txt", strings.NewReader("x")); !errors.Is(err, ErrSandboxNotRunning) {
		t.Fatalf("upload to a stopped world: %v", err)
	}
	h.inv.stops[mine] = false
	name, p, err := u.Upload(ctx, me, mine, "../My File (1).txt", strings.NewReader("hello"))
	if err != nil || name != "My_File__1_.txt" || !strings.HasSuffix(p, "/My_File__1_.txt") {
		t.Fatalf("Upload = %q %q, %v", name, p, err)
	}
	if name, _, err := u.Upload(ctx, me, mine, "...", strings.NewReader("x")); err != nil || name != "uploaded_file" {
		t.Fatalf("an empty name: %q, %v", name, err)
	}
}

// Port of the old terminal limits: three per owner, two per world, a hundred
// in all; a release frees one place, a second release nothing.
func TestTerminalLimits(t *testing.T) {
	t.Parallel()
	l := NewTerminalLimits()
	r1, err := l.acquire("a", "w1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.acquire("a", "w1"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.acquire("b", "w1"); !errors.Is(err, ErrTerminalLimit) {
		t.Fatalf("third on a world: %v", err)
	}
	if _, err := l.acquire("a", "w2"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.acquire("a", "w3"); !errors.Is(err, ErrTerminalLimit) {
		t.Fatalf("fourth of an owner: %v", err)
	}
	r1()
	r1()
	if _, err := l.acquire("b", "w1"); err != nil {
		t.Fatalf("after a release: %v", err)
	}
	if _, err := l.acquire("c", "w1"); !errors.Is(err, ErrTerminalLimit) {
		t.Fatalf("a second release freed another place: %v", err)
	}
	all := NewTerminalLimits()
	for i := range terminalsInAll {
		if _, err := all.acquire(string(rune('a'+i%26))+strings.Repeat("x", i), "w"+strings.Repeat("y", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := all.acquire("new", "new"); !errors.Is(err, ErrTerminalLimit) {
		t.Fatalf("past %d in all: %v", terminalsInAll, err)
	}
}

// A call's world names the environment its first operation opened, as
// query_environments lists it: a sandbox world's short id, a machine's id;
// nothing before that operation.
func TestCallWorldEnvironmentID(t *testing.T) {
	t.Parallel()
	h := newSandboxHarness(t, true)
	w, _ := h.call(t, root)
	if got := w.(*lazyWorld).EnvironmentID(); got != ShortID(w.Ref().Handle) || got == "" {
		t.Fatalf("sandbox EnvironmentID = %q, want %q", got, ShortID(w.Ref().Handle))
	}

	m := newHarness(t)
	bw, err := m.resolve.Do(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	cw := CallWorld(bw).(*lazyWorld)
	if got := cw.EnvironmentID(); got != "" {
		t.Fatalf("before the first operation EnvironmentID = %q", got)
	}
	if _, err := cw.FS().Resolve(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if got := cw.EnvironmentID(); got != string(laptop) {
		t.Fatalf("machine EnvironmentID = %q, want %q", got, laptop)
	}
	if got := bw.(*lazyWorld).EnvironmentID(); got != "" {
		t.Fatalf("a branch world (not a call's) EnvironmentID = %q", got)
	}
}
