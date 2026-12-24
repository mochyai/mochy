//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func current(t *testing.T, h *harness, p kernel.Principal) Current {
	t.Helper()
	c, err := h.resolve.Current(context.Background(), p, root)
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	return c
}

// Without a focus, the next operation runs where Do would put it, and
// reading that changes nothing: the owner's default machine, or nowhere
// when there are several machines and none is chosen.
func TestCurrentWithoutFocus(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if c := current(t, h, me); c.Kind != CurrentMachine || c.ID != string(laptop) {
		t.Fatalf("Current = %+v; want the only machine", c)
	}
	if s := h.branches.snap(t, root); len(s.Mounts) != 0 || !s.Focus.None() {
		t.Fatalf("branch changed by reading: %+v", s)
	}
	withHost(h)
	if c := current(t, h, me); c.Kind != CurrentMachine || c.ID != string(host) {
		t.Fatalf("Current = %+v; want the host", c)
	}
	h.defaults[owner] = ""
	if c := current(t, h, me); c.Kind != "" || c.ID != "" {
		t.Fatalf("Current = %+v; want nowhere when no default is chosen among two machines", c)
	}
}

// A focused machine is where the next operation runs until it is
// unmounted; a sandbox focus counts only where a sandbox runs, else the
// default takes its place, as Do does.
func TestCurrentFollowsTheFocus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	if c := current(t, h, me); c.Kind != CurrentMachine || c.ID != string(laptop) {
		t.Fatalf("Current = %+v; want the focused machine", c)
	}
	e, v, err := h.branches.Get(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	e.RevokeMachine(laptop)
	e.FocusSandbox(domain.SandboxFocus{Key: "k", Handle: "h"})
	if _, err := h.branches.Save(ctx, e, v); err != nil {
		t.Fatal(err)
	}
	withHost(h)
	h.defaults[owner] = host
	if c := current(t, h, me); c.Kind != CurrentMachine || c.ID != string(host) {
		t.Fatalf("Current = %+v; want the default in place of a sandbox focus with no sandbox", c)
	}
}

// On a sandbox deployment the next operation runs in the sandbox: the
// branch's default world, made on first use, then the world it made.
func TestCurrentInTheSandbox(t *testing.T) {
	t.Parallel()
	h := newSandboxHarness(t, false)
	if c := current(t, h.harness, me); c.Kind != CurrentSandbox || c.ID != "" {
		t.Fatalf("Current = %+v; want a sandbox world not made yet", c)
	}
	_, made := h.call(t, root)
	if made == nil {
		t.Fatal("the first operation made no sandbox world")
	}
	if c := current(t, h.harness, me); c.Kind != CurrentSandbox || c.ID != made.ID {
		t.Fatalf("Current = %+v; want the world made, %s", c, made.ID)
	}
}

// Another owner's branch is not theirs to read.
func TestCurrentIsTheOwners(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, err := h.resolve.Current(context.Background(), kernel.Principal{Owner: "o2"}, root); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("Current for another owner = %v; want ErrForeignOwner", err)
	}
}
