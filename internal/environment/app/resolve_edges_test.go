//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
)

// A branch with no focus whose one paired machine is offline fails the
// first operation with ErrMachineOffline and is not mounted; once the
// machine is back the same branch mounts and focuses it.
func TestResolveOfflineOnlyMachineMountsWhenOnline(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	h.status.offline[laptop] = true

	w, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatalf("Resolve = %v; want a world whose operations fail", err)
	}
	var offline *ErrMachineOffline
	if _, err := CallWorld(w).FS().Resolve(ctx, "a.txt"); !errors.As(err, &offline) || offline.Machine != laptop {
		t.Fatalf("operation = %v; want ErrMachineOffline for %s", err, laptop)
	}
	if s := h.branches.snap(t, root); len(s.Mounts) != 0 || !s.Focus.None() {
		t.Fatalf("branch changed for an offline machine: %+v", s)
	}

	delete(h.status.offline, laptop)
	if err := operate(t, h, root); err != nil {
		t.Fatalf("operation once the machine is back = %v; want the machine mounted", err)
	}
	if !focusedOn(t, h, root, laptop) {
		t.Fatalf("branch %+v; want %s mounted and focused", h.branches.snap(t, root), laptop)
	}
}

// failingBranches is a branch store that is down.
type failingBranches struct {
	BranchEnvRepo
	err error
}

func (f failingBranches) Get(context.Context, kernel.BranchID) (*domain.BranchEnv, int64, error) {
	return nil, 0, f.err
}

// A store failure while reading the branch comes back as itself: it is
// neither "no focus" (which would tell the model to pick a machine) nor a
// world.
func TestResolveStoreErrorPassesThrough(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	down := errors.New("db down")
	h.resolve.branches = failingBranches{h.branches, down}
	w, err := h.resolve.Do(context.Background(), root)
	if !errors.Is(err, down) || errors.Is(err, domain.ErrNoFocus) || w != nil {
		t.Fatalf("Resolve = %v, %v; want the store's error and no world", w, err)
	}
}

type failingProvisioner struct {
	execenv.Provisioner
	ensureErr error
	openErr   error
}

func (p failingProvisioner) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	if p.ensureErr != nil {
		return execenv.Ref{}, p.ensureErr
	}
	return p.Provisioner.Ensure(ctx, key, spec)
}

func (p failingProvisioner) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	if p.openErr != nil {
		return nil, p.openErr
	}
	return p.Provisioner.Open(ctx, ref)
}

// localHarnessStatus wraps harnessStatus to stamp OriginLocal on host machines.
type localHarnessStatus struct{ harnessStatus }

func (s localHarnessStatus) GetStatus(ctx context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	v, err := s.harnessStatus.GetStatus(ctx, o, id)
	if err == nil && s.machines[id].Host {
		v.Origin = machinedomain.OriginLocal
	}
	return v, err
}

// When a branch is already focused on a machine and Ensure or Open reports
// execenv.ErrOffline, openMachine translates it via requireOnline into
// *ErrMachineOffline (preserving name, ID, and local origin); if the machine
// came back online concurrently or the error is only transient ErrUnavailable,
// the original error passes through.
func TestOpenMachineTranslatesOffline(t *testing.T) {
	t.Parallel()
	offlineErr := fmt.Errorf("%w: %w: machine offline", execenv.ErrOffline, execenv.ErrUnavailable)
	for _, tc := range []struct {
		name      string
		host      bool
		offline   bool
		ensureErr error
		openErr   error
		wantTyped bool
		wantLocal bool
		wantErr   error
	}{
		{"remote offline on ensure", false, true, offlineErr, nil, true, false, nil},
		{"local offline on ensure", true, true, offlineErr, nil, true, true, nil},
		{"remote offline on open", false, true, nil, offlineErr, true, false, nil},
		{"back online race keeps original err", false, false, offlineErr, nil, false, false, execenv.ErrOffline},
		{"transient unavailable passes through", false, true, execenv.ErrUnavailable, nil, false, false, execenv.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			h := newHarness(t)
			h.machines[laptop] = domain.MachineInfo{Machine: laptop, Owner: owner, Host: tc.host}
			if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
				t.Fatal(err)
			}
			h.status.offline[laptop] = tc.offline
			h.resolve.status = localHarnessStatus{h.status}
			h.resolve.machine = failingProvisioner{Provisioner: h.worlds, ensureErr: tc.ensureErr, openErr: tc.openErr}

			w, err := h.resolve.Do(ctx, root)
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			_, err = CallWorld(w).FS().Resolve(ctx, "a.txt")
			if err == nil {
				t.Fatal("operation succeeded, want error")
			}
			var got *ErrMachineOffline
			if errors.As(err, &got) != tc.wantTyped {
				t.Fatalf("err = %v, ErrMachineOffline = %v, want %v", err, got != nil, tc.wantTyped)
			}
			if tc.wantTyped && (got.Machine != laptop || got.Name != string(laptop) || got.Local != tc.wantLocal) {
				t.Fatalf("ErrMachineOffline = %+v, want machine=%s name=%s local=%v", got, laptop, laptop, tc.wantLocal)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
