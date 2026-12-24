//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestResolveMountsAndOpensMachineLazily(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	saves := h.branches.saves
	w, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if s := h.branches.snap(t, root); len(s.Mounts) != 0 || !s.Focus.None() || h.branches.saves != saves {
		t.Fatalf("branch = %+v after resolving alone, want it unchanged", s)
	}
	if w.Ref() != (execenv.Ref{}) {
		t.Fatal("Ref is set before any operation")
	}
	tg, err := w.FS().Resolve(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	s := h.branches.snap(t, root)
	if s.Focus.Machine != laptop || len(s.Mounts) != 1 || !s.Mounts[0].AttachedAt.Equal(t0) {
		t.Fatalf("branch = %+v, want m1 mounted at t0 and focused by the first operation", s)
	}
	if _, err := w.FS().Write(ctx, tg, []byte("hi"), execenv.Any()); err != nil {
		t.Fatal(err)
	}
	got, _, err := w.FS().Read(ctx, tg, 0, 10)
	if err != nil || string(got) != "hi" {
		t.Fatalf("Read = %q, %v", got, err)
	}
	if w.Ref() == (execenv.Ref{}) {
		t.Fatal("Ref is zero after an operation")
	}
	if h.worlds.ensures != 1 {
		t.Fatalf("ensures = %d, want 1 for one focus", h.worlds.ensures)
	}
	saves = h.branches.saves
	if _, err := h.resolve.Do(ctx, root); err != nil {
		t.Fatal(err)
	}
	if h.branches.saves != saves {
		t.Fatal("resolving a focused branch wrote the row")
	}
}

func TestResolveProcessRunsInMachineWorld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	w, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	cmd := execenv.Cmd{Argv: []string{"sh", "-c", "printf ok"}, Env: []string{"PATH=/bin:/usr/bin"}}
	if err := w.Process().Start(ctx, "k1", cmd); err != nil {
		t.Fatal(err)
	}
	if exit, err := w.Process().Wait(ctx, "k1"); err != nil || exit.Code != 0 {
		t.Fatalf("Wait = %+v, %v", exit, err)
	}
	c, err := w.Process().Read(ctx, "k1", 0, 100)
	if err != nil || string(c.Data) != "ok" {
		t.Fatalf("Read = %q, %v", c.Data, err)
	}
	if err := w.Process().Release(ctx, "k1"); err != nil {
		t.Fatal(err)
	}
}

func TestResolveNoFocus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		machines fakeMachines
	}{
		{"no paired machine", fakeMachines{}},
		{"two paired machines", fakeMachines{
			"m1": {Machine: "m1", Owner: owner},
			"m2": {Machine: "m2", Owner: owner},
		}},
		{"only machine revoked", fakeMachines{"m1": {Machine: "m1", Owner: owner, Revoked: true}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.resolve.machines = tc.machines
			if _, err := h.resolve.Do(context.Background(), root); !errors.Is(err, domain.ErrNoFocus) {
				t.Fatalf("Resolve = %v, want ErrNoFocus", err)
			}
		})
	}
}

func TestResolveMissingBranch(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, err := h.resolve.Do(context.Background(), "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Resolve = %v, want ErrNotFound", err)
	}
}

func TestResolveRevokedMachineDropsMount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	w, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	h.worlds.gone = true
	if _, err := w.FS().Resolve(ctx, "a.txt"); !errors.Is(err, domain.ErrNoFocus) {
		t.Fatalf("Resolve path = %v, want ErrNoFocus", err)
	}
	if s := h.branches.snap(t, root); len(s.Mounts) != 0 || !s.Focus.None() {
		t.Fatalf("branch = %+v, want the revoked mount dropped", s)
	}
}

// A call's environment is fixed when its first operation runs: a focus
// change mid-call cannot send its later writes to another world, and the
// next call sees the change. The round's world itself follows the focus.
func TestCallWorldKeepsItsEnvironment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	h.machines["m2"] = domain.MachineInfo{Machine: "m2", Owner: owner}
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	round, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	call := CallWorld(round)
	tg, err := call.FS().Resolve(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	// A focus change alone leaves the in-flight call on its still-mounted machine.
	if err := NewSetFocus(h.repos(), allowAllAccess()).Do(ctx, me, root, domain.Focus{}); err != nil {
		t.Fatal(err)
	}
	if _, err := call.FS().Write(ctx, tg, []byte("hi"), execenv.Any()); err != nil {
		t.Fatalf("write after focus cleared mid-call = %v, want the call's own world", err)
	}
	if call.Ref() == (execenv.Ref{}) {
		t.Fatal("the call's Ref is zero after an operation")
	}
	// Detaching the machine revokes even an already-opened in-flight CallWorld immediately.
	if err := NewDetachMount(h.repos(), allowAllAccess()).Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}
	var unmounted *domain.ErrMachineUnmounted
	if _, err := call.FS().Write(ctx, tg, []byte("bye"), execenv.Any()); !errors.As(err, &unmounted) || unmounted.Machine != laptop {
		t.Fatalf("write after detach mid-call = %v, want *ErrMachineUnmounted(m1)", err)
	}
	if _, err := CallWorld(round).FS().Resolve(ctx, "a.txt"); !errors.Is(err, domain.ErrNoFocus) {
		t.Fatalf("next call after clearing focus = %v, want ErrNoFocus", err)
	}
	if _, err := round.FS().Resolve(ctx, "a.txt"); !errors.Is(err, domain.ErrNoFocus) {
		t.Fatalf("round world after clearing focus = %v, want ErrNoFocus", err)
	}
	if w := CallWorld(nil); w != nil {
		t.Fatalf("CallWorld(nil) = %v", w)
	}
}

// After the user unmounts the focused machine, resolving still gives a
// world, and its every operation — including subsequent ops on an already-
// opened CallWorld — immediately fails with *ErrMachineUnmounted.
func TestUnmountedFocusFailsEachOperation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	round, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	running := CallWorld(round)
	if _, err := running.FS().Resolve(ctx, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if err := NewDetachMount(h.repos(), allowAllAccess()).Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}
	var unmounted *domain.ErrMachineUnmounted
	if _, err := running.FS().Resolve(ctx, "b.txt"); !errors.As(err, &unmounted) || unmounted.Machine != laptop {
		t.Fatalf("running call after unmount = %v, want ErrMachineUnmounted(m1)", err)
	}
	w, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatalf("Resolve after unmount = %v, want a world", err)
	}
	unmounted = nil
	if _, err := CallWorld(w).FS().Resolve(ctx, "a.txt"); !errors.As(err, &unmounted) || unmounted.Machine != laptop {
		t.Fatalf("operation after unmount = %v, want ErrMachineUnmounted(m1)", err)
	}
	if err := CallWorld(w).Process().Start(ctx, "k", execenv.Cmd{Argv: []string{"true"}}); !errors.As(err, &unmounted) {
		t.Fatalf("Start after unmount = %v, want ErrMachineUnmounted", err)
	}
	if s := h.branches.snap(t, root); s.Focus.Machine != laptop || len(s.Mounts) != 0 {
		t.Fatalf("branch = %+v, want the focus kept and nothing mounted", s)
	}
}

type hookStatus struct {
	MachineStatus
	onGet func()
}

func (s *hookStatus) GetStatus(ctx context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	if s.onGet != nil {
		fn := s.onGet
		s.onGet = nil
		fn()
	}
	return s.MachineStatus.GetStatus(ctx, o, id)
}

// A concurrent explicit focus wins over default auto-mounting: ResolveWorld
// uses the version it read while unfocused, retries on ErrVersionConflict,
// and preserves the user's chosen machine.
func TestResolveDefaultMountDoesNotOverwriteConcurrentFocus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	other := kernel.MachineID("m2")
	h.machines[other] = domain.MachineInfo{Machine: other, Owner: owner}
	h.defaults[owner] = laptop

	h.resolve.status = &hookStatus{
		MachineStatus: h.status,
		onGet: func() {
			if err := h.apply.Do(ctx, h.settle(root, other)); err != nil {
				t.Errorf("concurrent focus: %v", err)
			}
		},
	}

	_, got, err := h.resolve.target(ctx, root)
	if err != nil {
		t.Fatalf("target: %v", err)
	}
	if got != other {
		t.Fatalf("target machine = %q, want concurrently focused %q", got, other)
	}
	if s := h.branches.snap(t, root); s.Focus.Machine != other {
		t.Fatalf("branch focus = %q, want %q preserved", s.Focus.Machine, other)
	}
}

type testHints struct {
	ch chan store.Hint
}

func (h *testHints) Publish(store.Tx, string, []byte) error { return nil }
func (h *testHints) Subscribe(ctx context.Context, _ ...string) <-chan store.Hint {
	out := make(chan store.Hint, 8)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-h.ch:
				out <- ev
			}
		}
	}()
	return out
}

func TestResolveWorldHintInvalidationRejectsDetachedMachine(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newHarness(t)
	bus := &testHints{ch: make(chan store.Hint, 8)}
	h.resolve.WithHints(bus)

	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		h.resolve.WatchHints(ctx)
	}()

	// Open a handle on laptop via ResolveWorld.
	w, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	tg, err := w.FS().Resolve(ctx, "hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.FS().Write(ctx, tg, []byte("ok"), execenv.Any()); err != nil {
		t.Fatal(err)
	}

	// Simulate another pod detaching the machine in DB and emitting the branch hint.
	e, ver, err := h.branches.Get(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Detach(laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := h.branches.Save(ctx, e, ver); err != nil {
		t.Fatal(err)
	}
	prevGen, _ := h.resolve.branchInvalidationGen(root)
	bus.ch <- store.Hint{Topic: BranchHintTopic, Payload: []byte(root)}

	deadline := time.Now().Add(2 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if cur, ok := h.resolve.branchInvalidationGen(root); ok && cur != prevGen {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("WatchHints did not observe BranchHintTopic")
		}
		<-tick.C
	}

	// Subsequent call on the cached world handle must revalidate and reject the detached focus.
	_, _, err = w.FS().Read(ctx, tg, 0, 10)
	if err == nil {
		t.Fatal("Read after remote detach returned nil error; want rejection")
	}

	// ResyncTopic bumps global invalidation for every branch.
	beforeResync, _ := h.resolve.branchInvalidationGen("other-branch")
	bus.ch <- store.Hint{Topic: store.ResyncTopic}
	deadline = time.Now().Add(2 * time.Second)
	for {
		if cur, ok := h.resolve.branchInvalidationGen("other-branch"); ok && cur != beforeResync {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("WatchHints did not observe store.ResyncTopic")
		}
		<-tick.C
	}

	cancel()
	<-watchDone
}
