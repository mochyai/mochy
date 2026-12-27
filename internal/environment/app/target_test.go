//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// probe wraps a provider to watch and steer OpenTarget: it records the key
// of every Ensure; fail is what Ensure returns instead when set; moved,
// when non-zero, is the world Ensure reports under any key, as a provider
// that replaced the world behind the key; a stopped world refuses to start
// processes until an Ensure of its key starts it again.
type probe struct {
	Provisioner
	mu      sync.Mutex
	ensures []execenv.WorldKey
	fail    error
	moved   execenv.Ref
	stopped map[string]bool // by handle
}

func newProbe(p Provisioner) *probe { return &probe{Provisioner: p, stopped: map[string]bool{}} }

func (p *probe) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	p.mu.Lock()
	p.ensures = append(p.ensures, key)
	fail, moved := p.fail, p.moved
	p.mu.Unlock()
	switch {
	case fail != nil:
		return execenv.Ref{}, fail
	case moved != (execenv.Ref{}):
		return moved, nil
	}
	ref, err := p.Provisioner.Ensure(ctx, key, spec)
	if err == nil {
		p.mu.Lock()
		delete(p.stopped, ref.Handle)
		p.mu.Unlock()
	}
	return ref, err
}

func (p *probe) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	w, err := p.Provisioner.Open(ctx, ref)
	if err != nil {
		return nil, err
	}
	return probeWorld{World: w, p: p}, nil
}

func (p *probe) stop(h string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopped[h] = true
}

func (p *probe) ensured() []execenv.WorldKey {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]execenv.WorldKey(nil), p.ensures...)
}

type probeWorld struct {
	execenv.World
	p *probe
}

func (w probeWorld) Process() execenv.Process {
	return probeProcess{Process: w.World.Process(), p: w.p, h: w.Ref().Handle}
}

type probeProcess struct {
	execenv.Process
	p *probe
	h string
}

func (x probeProcess) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	x.p.mu.Lock()
	stopped := x.p.stopped[x.h]
	x.p.mu.Unlock()
	if stopped {
		return fmt.Errorf("%w: the world is not running", execenv.ErrUnavailable)
	}
	return x.Process.Start(ctx, key, c)
}

// resolveCall resolves the target of a new call on branch b of h, as the
// call's first operation, and returns the call's world with it.
func resolveCall(t *testing.T, h *harness, b kernel.BranchID) (execenv.World, CallTarget) {
	t.Helper()
	ctx := context.Background()
	w, err := h.resolve.Do(ctx, b)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	cw := CallWorld(w)
	tg, err := ResolveCallTarget(ctx, cw)
	if err != nil {
		t.Fatalf("ResolveCallTarget: %v", err)
	}
	return cw, tg
}

// runs starts a command in w and checks it ran there.
func runs(t *testing.T, w execenv.World, key execenv.StartKey) {
	t.Helper()
	ctx := context.Background()
	cmd := execenv.Cmd{Argv: []string{"sh", "-c", "printf ok"}, Env: []string{"PATH=/bin:/usr/bin"}}
	if err := w.Process().Start(ctx, key, cmd); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if exit, err := w.Process().Wait(ctx, key); err != nil || exit.Code != 0 {
		t.Fatalf("Wait = %+v, %v", exit, err)
	}
	if c, err := w.Process().Read(ctx, key, 0, 100); err != nil || string(c.Data) != "ok" {
		t.Fatalf("Read = %q, %v", c.Data, err)
	}
	if err := w.Process().Release(ctx, key); err != nil {
		t.Fatal(err)
	}
}

// Resolving is the call's first operation: it mounts and focuses the
// default machine as that operation would, and the call's later operations
// stay in the world it resolved without ensuring it again.
func TestResolveCallTargetMachine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	cw, tg := resolveCall(t, h, root)
	if tg.Ref == (execenv.Ref{}) || tg.Machine != laptop || tg.WorldKey != "" {
		t.Fatalf("target = %+v, want m1's world", tg)
	}
	if f := h.branches.snap(t, root).Focus; f.Machine != laptop {
		t.Fatalf("focus = %+v, want m1 focused by resolving", f)
	}
	if cw.Ref() != tg.Ref {
		t.Fatalf("call world %v, target %v", cw.Ref(), tg.Ref)
	}
	again, err := ResolveCallTarget(ctx, cw)
	if err != nil || again != tg {
		t.Fatalf("second resolve = %+v, %v", again, err)
	}
	runs(t, cw, "k1")
	if h.worlds.ensures != 1 {
		t.Fatalf("ensures = %d, want 1 for the whole call", h.worlds.ensures)
	}
}

// On a deployment with a sandbox, resolving makes the branch's default
// world, notes it, and keeps its key; a world the agent made keeps its own.
func TestResolveCallTargetSandbox(t *testing.T) {
	t.Parallel()
	h := newSandboxHarness(t, true)
	cw, tg := resolveCall(t, h.harness, root)
	f := h.branches.snap(t, root).Focus.Sandbox
	if tg.Ref == (execenv.Ref{}) || tg.Machine != "" || tg.WorldKey != execenv.WorldKey(defaultSandbox(root).Key) || tg.Ref.Handle != f.Handle {
		t.Fatalf("target = %+v, focus %+v", tg, f)
	}
	if cw.(*lazyWorld).Created() == nil {
		t.Fatal("the call that made the world did not note it")
	}
	if _, err := h.sb.Create(context.Background(), me, root, "exec-1"); err != nil {
		t.Fatal(err)
	}
	_, made := resolveCall(t, h.harness, root)
	f = h.branches.snap(t, root).Focus.Sandbox
	if made.WorldKey == "" || made.WorldKey == tg.WorldKey || string(made.WorldKey) != f.Key || made.Ref.Handle != f.Handle {
		t.Fatalf("target = %+v, focus %+v, want the made world's key", made, f)
	}
}

// A focused world not made by key that is gone falls back to the branch's
// default world; the target carries the key actually opened, not the
// focus read before.
func TestResolveCallTargetKeyAfterFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	other := h.inv.add(t, owner, tree)
	if _, err := h.sb.Switch(ctx, me, root, other); err != nil {
		t.Fatal(err)
	}
	if err := h.inv.Destroy(ctx, execenv.Ref{Provider: fake.ProviderID, Handle: other}); err != nil {
		t.Fatal(err)
	}
	_, tg := resolveCall(t, h.harness, root)
	if tg.WorldKey != execenv.WorldKey(defaultSandbox(root).Key) || tg.Ref.Handle == other {
		t.Fatalf("target = %+v, want the default world", tg)
	}
}

// Resolving fails as the first operation would, and writes nothing then.
func TestResolveCallTargetErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	h.status.offline[laptop] = true
	w, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	saves := h.branches.saves
	var offline *ErrMachineOffline
	if _, err := ResolveCallTarget(ctx, CallWorld(w)); !errors.As(err, &offline) || offline.Machine != laptop {
		t.Fatalf("offline default machine: %v", err)
	}
	if h.branches.saves != saves {
		t.Fatal("a failed resolve wrote the branch")
	}

	// A world that is not a call's is already open: its Ref is the target;
	// one with no Ref has nowhere to point.
	if _, err := ResolveCallTarget(ctx, w); !errors.Is(err, execenv.ErrUnsupported) {
		t.Fatalf("an unopened branch world: %v", err)
	}
	open, err := h.worlds.Open(ctx, mustEnsure(t, h.worlds, "plain"))
	if err != nil {
		t.Fatal(err)
	}
	if tg, err := ResolveCallTarget(ctx, open); err != nil || tg != (CallTarget{Ref: open.Ref()}) {
		t.Fatalf("an open world = %+v, %v", tg, err)
	}
}

func mustEnsure(t *testing.T, p Provisioner, key execenv.WorldKey) execenv.Ref {
	t.Helper()
	ref, err := p.Ensure(context.Background(), key, execenv.Spec{Owner: owner})
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// A stored target does not follow the branch's focus: a sandbox target
// still opens its own world after the agent made and focused another, and
// a machine target its machine after the focus moved to a sandbox while
// the machine stayed mounted.
func TestOpenTargetIgnoresLaterFocus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	_, tg := resolveCall(t, h.harness, root)
	if _, err := h.sb.Create(ctx, me, root, "exec-1"); err != nil {
		t.Fatal(err)
	}
	if _, now := resolveCall(t, h.harness, root); now.Ref == tg.Ref {
		t.Fatal("the focus did not move")
	}
	w, err := h.resolve.OpenTarget(ctx, root, tg)
	if err != nil || w.Ref() != tg.Ref {
		t.Fatalf("OpenTarget = %v, %v; want %v", w, err, tg.Ref)
	}
	at, err := w.FS().Resolve(ctx, "seen.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.FS().Write(ctx, at, []byte("here"), execenv.Any()); err != nil {
		t.Fatal(err)
	}
	own, err := h.inv.Open(ctx, tg.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := own.FS().Read(ctx, at, 0, 10); err != nil || string(got) != "here" {
		t.Fatalf("the stored world reads %q, %v", got, err)
	}

	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	_, mt := resolveCall(t, h.harness, root)
	if mt.Machine != laptop {
		t.Fatalf("target = %+v, want m1", mt)
	}
	if _, err := h.sb.Create(ctx, me, root, "exec-2"); err != nil {
		t.Fatal(err)
	}
	if s := h.branches.snap(t, root); s.Focus.Machine != "" || len(s.Mounts) != 1 {
		t.Fatalf("branch = %+v, want a sandbox focus with m1 still mounted", s)
	}
	saves := h.branches.saves
	mw, err := h.resolve.OpenTarget(ctx, root, mt)
	if err != nil {
		t.Fatalf("OpenTarget m1: %v", err)
	}
	runs(t, mw, "k1")
	if h.branches.saves != saves {
		t.Fatal("OpenTarget wrote the branch")
	}
}

// A machine target is gone once the branch no longer mounts the machine,
// whether the user unmounted it or another was mounted in its place, and
// once the machine is revoked; OpenTarget never writes the branch.
func TestOpenTargetMachineGone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	h := newHarness(t)
	_, tg := resolveCall(t, h, root)
	if err := NewDetachMount(h.repos(), allowAllAccess()).Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}
	saves := h.branches.saves
	if _, err := h.resolve.OpenTarget(ctx, root, tg); !errors.Is(err, ErrTargetGone) {
		t.Fatalf("unmounted: %v", err)
	}
	if h.branches.saves != saves {
		t.Fatal("OpenTarget wrote the branch")
	}

	h = newHarness(t)
	h.machines["m2"] = domain.MachineInfo{Machine: "m2", Owner: owner}
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	_, tg = resolveCall(t, h, root)
	if tg.Machine != laptop {
		t.Fatalf("target = %+v, want m1", tg)
	}
	if err := h.apply.Do(ctx, h.settle(root, "m2")); err != nil {
		t.Fatal(err)
	}
	// Multi-mount keeps m1 mounted even when m2 is also mounted; detaching m1 makes it gone.
	if _, err := h.resolve.OpenTarget(ctx, root, tg); err != nil {
		t.Fatalf("still-mounted m1 after mounting m2: %v", err)
	}
	if err := NewDetachMount(h.repos(), allowAllAccess()).Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := h.resolve.OpenTarget(ctx, root, tg); !errors.Is(err, ErrTargetGone) {
		t.Fatalf("detached m1: %v, want ErrTargetGone", err)
	}

	h = newHarness(t)
	_, tg = resolveCall(t, h, root)
	h.worlds.gone = true
	saves = h.branches.saves
	if _, err := h.resolve.OpenTarget(ctx, root, tg); !errors.Is(err, ErrTargetGone) || !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("revoked: %v", err)
	}
	if s := h.branches.snap(t, root); h.branches.saves != saves || len(s.Mounts) != 1 {
		t.Fatalf("branch = %+v after a revoked target, want it untouched", s)
	}
}

// An offline machine is offline, not gone: the error matches
// execenv.ErrOffline, so the caller can wait for it to come back.
func TestOpenTargetMachineOffline(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	_, tg := resolveCall(t, h, root)
	p := newProbe(h.resolve.machine)
	p.fail = fmt.Errorf("%w: %w: m1 is away", execenv.ErrOffline, execenv.ErrUnavailable)
	h.resolve.machine = p
	_, err := h.resolve.OpenTarget(ctx, root, tg)
	var offline *ErrMachineOffline
	if !errors.Is(err, execenv.ErrOffline) || errors.Is(err, ErrTargetGone) || errors.As(err, &offline) {
		t.Fatalf("offline: %v", err)
	}
	p.fail = nil
	w, err := h.resolve.OpenTarget(ctx, root, tg)
	if err != nil {
		t.Fatalf("back online: %v", err)
	}
	runs(t, w, "k1")
}

// A stopped sandbox world is started by ensuring its key, as the call's
// own opening would, and the check runs in it.
func TestOpenTargetStartsStoppedSandbox(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	_, tg := resolveCall(t, h.harness, root)
	p := newProbe(h.resolve.sandbox)
	h.resolve.sandbox = p
	p.stop(tg.Ref.Handle)
	stopped, err := p.Open(ctx, tg.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := stopped.Process().Start(ctx, "k0", execenv.Cmd{Argv: []string{"true"}}); !errors.Is(err, execenv.ErrUnavailable) {
		t.Fatalf("a stopped world started a process: %v", err)
	}
	w, err := h.resolve.OpenTarget(ctx, root, tg)
	if err != nil || w.Ref() != tg.Ref {
		t.Fatalf("OpenTarget = %v, %v", w, err)
	}
	if got := p.ensured(); len(got) != 1 || got[0] != tg.WorldKey {
		t.Fatalf("ensures = %v, want one of %q", got, tg.WorldKey)
	}
	runs(t, w, "k1")
}

// A sandbox world that was removed is gone and is not made anew, even when
// the next call already made a new world under the same key; a key that
// now names another world means the stored one was replaced.
func TestOpenTargetSandboxGone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	_, tg := resolveCall(t, h.harness, root)
	p := newProbe(h.resolve.sandbox)
	h.resolve.sandbox = p
	if err := h.inv.Destroy(ctx, tg.Ref); err != nil {
		t.Fatal(err)
	}
	focus, saves := h.branches.snap(t, root).Focus, h.branches.saves
	if _, err := h.resolve.OpenTarget(ctx, root, tg); !errors.Is(err, ErrTargetGone) {
		t.Fatalf("removed: %v", err)
	}
	if got := p.ensured(); len(got) != 0 {
		t.Fatalf("ensures = %v; a removed world was made anew", got)
	}
	if h.branches.saves != saves || h.branches.snap(t, root).Focus != focus {
		t.Fatal("OpenTarget wrote the branch")
	}

	h.resolve.sandbox = h.inv
	if _, healed := resolveCall(t, h.harness, root); healed.WorldKey != tg.WorldKey || healed.Ref == tg.Ref {
		t.Fatalf("healed = %+v, want a new world under %q", healed, tg.WorldKey)
	}
	if _, err := h.resolve.OpenTarget(ctx, root, tg); !errors.Is(err, ErrTargetGone) {
		t.Fatalf("replaced after removal: %v", err)
	}

	_, live := resolveCall(t, h.harness, root)
	p = newProbe(h.inv)
	p.moved = mustEnsure(t, h.inv, "elsewhere")
	h.resolve.sandbox = p
	if _, err := h.resolve.OpenTarget(ctx, root, live); !errors.Is(err, ErrTargetGone) {
		t.Fatalf("replaced while the old one still opens: %v", err)
	}
}

// A sandbox world not made by key is only opened, never ensured; a removed
// one is gone.
func TestOpenTargetKeylessSandbox(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	other := h.inv.add(t, owner, tree)
	if _, err := h.sb.Switch(ctx, me, root, other); err != nil {
		t.Fatal(err)
	}
	_, tg := resolveCall(t, h.harness, root)
	if tg.WorldKey != "" || tg.Ref.Handle != other {
		t.Fatalf("target = %+v, want the switched-to world without a key", tg)
	}
	p := newProbe(h.inv)
	h.resolve.sandbox = p
	w, err := h.resolve.OpenTarget(ctx, root, tg)
	if err != nil || w.Ref() != tg.Ref || len(p.ensured()) != 0 {
		t.Fatalf("OpenTarget = %v, %v, ensures %v", w, err, p.ensured())
	}
	if err := h.inv.Destroy(ctx, tg.Ref); err != nil {
		t.Fatal(err)
	}
	if _, err := h.resolve.OpenTarget(ctx, root, tg); !errors.Is(err, ErrTargetGone) {
		t.Fatalf("removed: %v", err)
	}
}

// Errors that do not say the target is gone pass through: a sandbox
// provider out of reach, a deployment that no longer runs sandboxes
// (gone), and a branch that cannot be read.
func TestOpenTargetOtherErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	_, tg := resolveCall(t, h.harness, root)
	p := newProbe(h.inv)
	p.fail = fmt.Errorf("%w: the daemon does not answer", execenv.ErrUnavailable)
	h.resolve.sandbox = p
	if _, err := h.resolve.OpenTarget(ctx, root, tg); !errors.Is(err, execenv.ErrUnavailable) || errors.Is(err, ErrTargetGone) || errors.Is(err, execenv.ErrOffline) {
		t.Fatalf("unreachable: %v", err)
	}

	m := newHarness(t)
	if _, err := m.resolve.OpenTarget(ctx, root, tg); !errors.Is(err, ErrTargetGone) {
		t.Fatalf("no sandbox in the deployment: %v", err)
	}
	if _, err := m.resolve.OpenTarget(ctx, "nosuch", tg); !errors.Is(err, store.ErrNotFound) || errors.Is(err, ErrTargetGone) {
		t.Fatalf("unknown branch: %v", err)
	}
}

type countingInventory struct {
	*inventory
	describes int
}

func (c *countingInventory) Describe(ctx context.Context, ref execenv.Ref) (execenv.Description, error) {
	c.describes++
	return c.inventory.Describe(ctx, ref)
}

func TestMatchesIsolatedWorldKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		key      execenv.WorldKey
		boundary string
		want     bool
	}{
		{"isolated/abc", "abc", true},
		{"isolated/abc/b1", "abc", true},
		{"isolated/abc/exec/e1", "abc", true},
		{"isolated/abcd", "abc", false},
		{"isolated/abcd/b1", "abc", false},
		{"primary/alice", "abc", false},
		{"", "abc", false},
	}
	for _, tc := range cases {
		if got := matchesIsolatedWorldKey(tc.key, tc.boundary); got != tc.want {
			t.Errorf("matchesIsolatedWorldKey(%q, %q) = %v, want %v", tc.key, tc.boundary, got, tc.want)
		}
	}
}

func TestReopenSandboxIsolatedNoWakeSingleDescribe(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	ci := &countingInventory{inventory: h.inv}
	h.resolve.sandbox = ci
	h.resolve.sandboxInv = ci

	// Create an isolated branch with boundary "abc" and two sandboxes:
	// one in "abc" (running) and one in "abcd" (prefix collision trap).
	bABC := kernel.BranchID("b-iso-abc")
	eABC, err := domain.NewBranchEnvWithBoundary(bABC, owner, tree, domain.IsolatedBoundary("abc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.branches.Save(ctx, eABC, 0); err != nil {
		t.Fatal(err)
	}

	refABC, err := h.inv.Ensure(ctx, execenv.WorldKey("isolated/abc/"+string(bABC)), execenv.Spec{Owner: owner, Label: execenv.Label(tree)})
	if err != nil {
		t.Fatal(err)
	}
	refABCD, err := h.inv.Ensure(ctx, execenv.WorldKey("isolated/abcd/"+string(bABC)), execenv.Spec{Owner: owner, Label: execenv.Label(tree)})
	if err != nil {
		t.Fatal(err)
	}

	// Sibling boundary "abcd" must be refused by boundary "abc" in a single Describe.
	ci.describes = 0
	if _, err := h.resolve.OpenTarget(ctx, bABC, CallTarget{Ref: refABCD, NoWake: true}); !errors.Is(err, domain.ErrIsolatedBoundaryRefused) {
		t.Fatalf("OpenTarget(abcd from abc) = %v, want ErrIsolatedBoundaryRefused", err)
	}
	if ci.describes != 1 {
		t.Fatalf("describes on boundary mismatch = %d, want 1", ci.describes)
	}

	// Matching running world with NoWake succeeds in a single Describe.
	ci.describes = 0
	if w, err := h.resolve.OpenTarget(ctx, bABC, CallTarget{Ref: refABC, NoWake: true}); err != nil || w.Ref() != refABC {
		t.Fatalf("OpenTarget(abc running, NoWake) = %v, %v", w, err)
	}
	if ci.describes != 1 {
		t.Fatalf("describes on running isolated NoWake = %d, want 1", ci.describes)
	}

	// Matching stopped world with NoWake returns ErrWorldSleeping in a single Describe.
	h.inv.stops[refABC.Handle] = true
	ci.describes = 0
	if _, err := h.resolve.OpenTarget(ctx, bABC, CallTarget{Ref: refABC, NoWake: true}); !errors.Is(err, domain.ErrWorldSleeping) {
		t.Fatalf("OpenTarget(abc stopped, NoWake) = %v, want ErrWorldSleeping", err)
	}
	if ci.describes != 1 {
		t.Fatalf("describes on stopped isolated NoWake = %d, want 1", ci.describes)
	}

	// Sandboxes.List on isolated branch "abc" must not include "abcd".
	listed, err := h.sb.List(ctx, me, bABC, false)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != ShortID(refABC.Handle) {
		t.Fatalf("List(abc) = %+v, want only %s", listed, ShortID(refABC.Handle))
	}
}
