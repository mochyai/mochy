//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

const host kernel.MachineID = "m-host"

// withHost adds the server's own host to o1's machines, as the desktop
// registers it.
func withHost(h *harness) *harness {
	h.machines[host] = domain.MachineInfo{Machine: host, Owner: owner, Host: true}
	return h
}

// operate resolves branch b for a round and runs one operation on it.
func operate(t *testing.T, h *harness, b kernel.BranchID) error {
	t.Helper()
	ctx := context.Background()
	w, err := h.resolve.Do(ctx, b)
	if err != nil {
		return err
	}
	_, err = CallWorld(w).FS().Resolve(ctx, "x")
	return err
}

// focusedOn reports whether b has machine m mounted alone and focused.
func focusedOn(t *testing.T, h *harness, b kernel.BranchID, m kernel.MachineID) bool {
	s := h.branches.snap(t, b)
	return s.Focus.Machine == m && domain.RestoreBranchEnv(s).Mounted(m)
}

// On the desktop, a branch with no focus works on this host, mounted and
// focused without asking, while the owner never chose a default.
func TestNoFocusWorksOnTheHost(t *testing.T) {
	t.Parallel()
	h := withHost(newHarness(t))
	if err := operate(t, h, root); err != nil {
		t.Fatal(err)
	}
	if !focusedOn(t, h, root, host) {
		t.Fatalf("branch %+v; want the host mounted and focused", h.branches.snap(t, root))
	}
}

// Without a sandbox, an owner works on their only machine, mounted and
// focused without a card: with nowhere else to run, even an earlier choice
// of none or a revoked machine leaves the one machine in use.
func TestNoFocusWorksOnTheOnlyMachine(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*harness){
		"never chosen": func(*harness) {},
		"chosen none":  func(h *harness) { h.defaults[owner] = "" },
		"chosen gone":  func(h *harness) { h.defaults[owner] = "m-gone" },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			set(h)
			if err := operate(t, h, root); err != nil {
				t.Fatalf("operate = %v; want the only machine used", err)
			}
			if !focusedOn(t, h, root, laptop) {
				t.Fatalf("branch %+v; want m1 mounted and focused", h.branches.snap(t, root))
			}
		})
	}
}

// A default the owner chose wins over the host.
func TestNoFocusWorksOnTheChosenDefault(t *testing.T) {
	t.Parallel()
	h := withHost(newHarness(t))
	h.defaults[owner] = laptop
	if err := operate(t, h, root); err != nil {
		t.Fatal(err)
	}
	if !focusedOn(t, h, root, laptop) {
		t.Fatalf("branch %+v; want the chosen laptop", h.branches.snap(t, root))
	}
}

// With two or more machines and no usable default (none chosen, or one no
// longer the owner's), a branch with no focus has no focus.
func TestNoUsableDefaultAmongSeveralMachinesHasNoFocus(t *testing.T) {
	t.Parallel()
	for name, def := range map[string]kernel.MachineID{"none chosen": "", "gone": "m-gone"} {
		t.Run(name, func(t *testing.T) {
			h := withHost(newHarness(t))
			h.defaults[owner] = def
			if err := operate(t, h, root); !errors.Is(err, domain.ErrNoFocus) {
				t.Fatalf("operate = %v; want ErrNoFocus", err)
			}
			if s := h.branches.snap(t, root); len(s.Mounts) != 0 {
				t.Fatalf("branch %+v; want nothing mounted", s)
			}
		})
	}
}

// An offline default is reported, not mounted, so it is picked up once it
// is back.
func TestOfflineDefaultIsNotMounted(t *testing.T) {
	t.Parallel()
	h := withHost(newHarness(t))
	h.status.offline[host] = true
	var offline *ErrMachineOffline
	if err := operate(t, h, root); !errors.As(err, &offline) || offline.Machine != host {
		t.Fatalf("operate = %v; want ErrMachineOffline", err)
	}
	if s := h.branches.snap(t, root); len(s.Mounts) != 0 {
		t.Fatalf("branch %+v; want nothing mounted", s)
	}
	h.status.offline[host] = false
	if err := operate(t, h, root); err != nil || !focusedOn(t, h, root, host) {
		t.Fatalf("back online: %v, %+v; want the host", err, h.branches.snap(t, root))
	}
}

// A branch focused on a machine stays there: the default only fills in
// for no focus.
func TestFocusedBranchIgnoresTheDefault(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := withHost(newHarness(t))
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	if err := operate(t, h, root); err != nil || !focusedOn(t, h, root, laptop) {
		t.Fatalf("operate = %v, %+v; want the focused laptop kept", err, h.branches.snap(t, root))
	}
}

// A branch focused on a sandbox where no sandbox is configured, as when a
// conversation moved from a deployment with one, has no usable focus and
// works on the default.
func TestForeignSandboxFocusWorksOnTheDefault(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := withHost(newHarness(t))
	e, v, err := h.branches.Get(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	e.FocusSandbox(domain.SandboxFocus{Key: "k", Handle: "h"})
	if _, err := h.branches.Save(ctx, e, v); err != nil {
		t.Fatal(err)
	}
	if err := operate(t, h, root); err != nil || !focusedOn(t, h, root, host) {
		t.Fatalf("operate = %v, %+v; want the host", err, h.branches.snap(t, root))
	}
}

const other kernel.MachineID = "m2"

// mountPaths mount a machine on a branch by hand, leaving its focus alone:
// the session panel, and the mount a message carries.
var mountPaths = map[string]func(t *testing.T, h *harness, b kernel.BranchID, m kernel.MachineID){
	"session panel": func(t *testing.T, h *harness, b kernel.BranchID, m kernel.MachineID) {
		if err := NewSessionMachine(h.repos(), allowAllAccess(), h.machines, h.clock).Set(context.Background(), me, b, m); err != nil {
			t.Fatal(err)
		}
	},
	"message": func(t *testing.T, h *harness, b kernel.BranchID, m kernel.MachineID) {
		ctx := context.Background()
		s, err := NewSessionMachine(h.repos(), allowAllAccess(), h.machines, h.clock).Prepare(ctx, me, m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ApplySendMount(ctx, h.branches, b, s, t0); err != nil {
			t.Fatal(err)
		}
	},
}

// withOther adds o1's second machine m2, mounted on root by path, with or
// without m1 chosen as the default.
func withOther(t *testing.T, path func(*testing.T, *harness, kernel.BranchID, kernel.MachineID), def bool) *harness {
	h := newHarness(t)
	h.machines[other] = domain.MachineInfo{Machine: other, Owner: owner}
	if def {
		h.defaults[owner] = laptop
	}
	path(t, h, root, other)
	return h
}

// A branch with no focus works on the machine mounted on it by hand, the
// session's own choice, whether or not the owner has another default:
// the next operation is reported there and runs there, focusing it.
func TestNoFocusWorksOnTheMountedMachine(t *testing.T) {
	t.Parallel()
	for name, path := range mountPaths {
		for _, def := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, default %v", name, def), func(t *testing.T) {
				h := withOther(t, path, def)
				if c := current(t, h, me); c.Kind != CurrentMachine || c.ID != string(other) {
					t.Fatalf("Current = %+v; want the mounted m2", c)
				}
				if err := operate(t, h, root); err != nil {
					t.Fatalf("operate = %v; want the mounted machine used", err)
				}
				if !focusedOn(t, h, root, other) {
					t.Fatalf("branch %+v; want m2 kept mounted and focused", h.branches.snap(t, root))
				}
			})
		}
	}
}

// Resolving a round's world only checks where it would run: a round whose
// tools never touch the world, as one that only searches the web, mounts
// and focuses nothing; the first operation that does touch it picks the
// machine.
func TestResolvingAloneChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, setup := range map[string]func(t *testing.T) (*harness, kernel.MachineID){
		"default": func(t *testing.T) (*harness, kernel.MachineID) { return withHost(newHarness(t)), host },
		"mounted": func(t *testing.T) (*harness, kernel.MachineID) {
			return withOther(t, mountPaths["session panel"], true), other
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, want := setup(t)
			before, saves := h.branches.snap(t, root), h.branches.saves
			w, err := h.resolve.Do(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			if s := h.branches.snap(t, root); !reflect.DeepEqual(s, before) || h.branches.saves != saves {
				t.Fatalf("branch %+v after resolving alone; want it unchanged, %+v", s, before)
			}
			if _, err := CallWorld(w).FS().Resolve(ctx, "x"); err != nil || !focusedOn(t, h, root, want) {
				t.Fatalf("first operation = %v, %+v; want %s focused", err, h.branches.snap(t, root), want)
			}
		})
	}
}

// An offline mounted machine is reported offline; the branch does not
// move to the default in its place.
func TestOfflineMountIsNotReplacedByTheDefault(t *testing.T) {
	t.Parallel()
	for name, path := range mountPaths {
		t.Run(name, func(t *testing.T) {
			h := withOther(t, path, true)
			h.status.offline[other] = true
			var offline *ErrMachineOffline
			if err := operate(t, h, root); !errors.As(err, &offline) || offline.Machine != other {
				t.Fatalf("operate = %v; want ErrMachineOffline for m2", err)
			}
			if s := h.branches.snap(t, root); !s.Focus.None() || len(s.Mounts) != 1 || s.Mounts[0].Machine != other {
				t.Fatalf("branch %+v; want m2 still mounted and nothing focused", s)
			}
		})
	}
}

// A mounted machine the owner no longer holds is not used: the branch
// works on the default instead.
func TestRevokedMountFallsBackToTheDefault(t *testing.T) {
	t.Parallel()
	for name, path := range mountPaths {
		t.Run(name, func(t *testing.T) {
			h := withOther(t, path, true)
			h.machines[other] = domain.MachineInfo{Machine: other, Owner: owner, Revoked: true}
			if c := current(t, h, me); c.Kind != CurrentMachine || c.ID != string(laptop) {
				t.Fatalf("Current = %+v; want the default m1", c)
			}
			if err := operate(t, h, root); err != nil || !focusedOn(t, h, root, laptop) {
				t.Fatalf("operate = %v, %+v; want the default m1", err, h.branches.snap(t, root))
			}
		})
	}
}

// On a sandbox deployment a branch with no focus works in the sandbox,
// even with a default machine chosen: the default does not take its place.
func TestSandboxDeploymentKeepsTheSandbox(t *testing.T) {
	t.Parallel()
	h := newSandboxHarness(t, true)
	h.defaults[owner] = laptop
	if err := operate(t, h.harness, root); err != nil {
		t.Fatal(err)
	}
	if s := h.branches.snap(t, root); s.Focus.Sandbox == (domain.SandboxFocus{}) || len(s.Mounts) != 0 {
		t.Fatalf("branch %+v; want the sandbox focused and no machine mounted", s)
	}
}

// use_environment switches to the owner's default without asking, and
// still asks for any other machine.
func TestUseDefaultNeedsNoApproval(t *testing.T) {
	t.Parallel()
	r := newUseRig(t)
	r.defaults[owner] = "m2"
	out, err := r.do(laptop)
	if err != nil || out.Ask == nil {
		t.Fatalf("other machine = %+v, %v; want an approval asked", out, err)
	}
	out, err = r.do("m2")
	if err != nil || out.Ask != nil || !out.Mounted || out.Focused.Status.ID != "m2" {
		t.Fatalf("default = %+v, %v; want m2 mounted and focused, unasked", out, err)
	}
	if !focusedOn(t, r.harness, root, "m2") {
		t.Fatalf("branch %+v; want m2", r.branches.snap(t, root))
	}
}

// OwnerDefault.Get and Set read and update the owner's default machine:
// never chosen is the host when present, else the only machine without a
// sandbox; "" records a choice of none, and foreign, revoked or unknown
// machines are refused. Get names the host whatever the default, so a
// picker can offer it, and says whether a sandbox runs instead.
func TestOwnerDefault(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	h.machines["mx"] = domain.MachineInfo{Machine: "mx", Owner: "o2"}
	h.machines["mr"] = domain.MachineInfo{Machine: "mr", Owner: owner, Revoked: true}
	u := NewOwnerDefault(h.repos(), h.machines, SandboxPlan{}, h.clock)
	get := func(want DefaultView) {
		t.Helper()
		if got, err := u.Get(ctx, me); err != nil || got != want {
			t.Fatalf("Get = %+v, %v; want %+v", got, err, want)
		}
	}

	get(DefaultView{Machine: laptop})
	sandboxed := NewOwnerDefault(h.repos(), h.machines, SandboxPlan{Provider: "docker"}, h.clock)
	if got, err := sandboxed.Get(ctx, me); err != nil || got != (DefaultView{Sandbox: true}) {
		t.Fatalf("Get with a sandbox = %+v, %v; want no default", got, err)
	}
	withHost(h)
	get(DefaultView{Machine: host, Host: host})
	if err := u.Set(ctx, me, laptop); err != nil {
		t.Fatal(err)
	}
	get(DefaultView{Machine: laptop, Host: host})
	for _, bad := range []kernel.MachineID{"mx", "mr", "m-unknown"} {
		if err := u.Set(ctx, me, bad); !errors.Is(err, domain.ErrForeignOwner) {
			t.Fatalf("Set(%q) = %v; want ErrForeignOwner", bad, err)
		}
	}
	get(DefaultView{Machine: laptop, Host: host})
	if err := u.Set(ctx, me, ""); err != nil {
		t.Fatal(err)
	}
	get(DefaultView{Host: host})
	if err := u.Set(ctx, me, host); err != nil {
		t.Fatal(err)
	}
	get(DefaultView{Machine: host, Host: host})
	if err := u.Set(ctx, me, laptop); err != nil {
		t.Fatal(err)
	}
	h.machines["m2"] = domain.MachineInfo{Machine: "m2", Owner: owner}
	h.machines[laptop] = domain.MachineInfo{Machine: laptop, Owner: owner, Revoked: true}
	get(DefaultView{Host: host})
	delete(h.machines, "m2")
	get(DefaultView{Machine: host, Host: host})
}
