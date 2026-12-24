//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

func TestApplyMountApproval(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		setup     func(h *harness, s *MountSettle)
		wantErr   error
		wantFocus kernel.MachineID
	}{
		{"approved", func(h *harness, s *MountSettle) {}, nil, laptop},
		{"applied twice", func(h *harness, s *MountSettle) {
			if err := h.apply.Do(context.Background(), *s); err != nil {
				t.Fatal(err)
			}
		}, nil, laptop},
		{"conflict retried", func(h *harness, s *MountSettle) { h.branches.conflicts = 2 }, nil, laptop},
		{"conflicts exhausted", func(h *harness, s *MountSettle) { h.branches.conflicts = retries }, store.ErrVersionConflict, ""},
		{"revoked machine", func(h *harness, s *MountSettle) {
			h.machines[laptop] = domain.MachineInfo{Machine: laptop, Owner: owner, Revoked: true}
		}, domain.ErrMachineRevoked, ""},
		{"foreign machine", func(h *harness, s *MountSettle) {
			h.machines[laptop] = domain.MachineInfo{Machine: laptop, Owner: "o2"}
		}, domain.ErrForeignOwner, ""},
		{"foreign branch", func(h *harness, s *MountSettle) { s.Owner = "o2" }, domain.ErrForeignOwner, ""},
		{"unknown machine", func(h *harness, s *MountSettle) { s.Machine = "m9" }, store.ErrNotFound, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			s := h.settle(root, laptop)
			tc.setup(h, &s)
			if err := h.apply.Do(context.Background(), s); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Apply = %v, want %v", err, tc.wantErr)
			}
			got := h.branches.snap(t, root)
			if got.Focus.Machine != tc.wantFocus {
				t.Fatalf("focus = %v, want %q", got.Focus, tc.wantFocus)
			}
			if mounted := tc.wantFocus != ""; mounted != (len(got.Mounts) == 1) {
				t.Fatalf("mounts = %v, want mounted=%v", got.Mounts, mounted)
			}
		})
	}
}

// An approval for another machine appends it (0..N mounts) and moves the
// focus to it.
func TestApplyReplacesMountAndFocus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	h.machines["m2"] = domain.MachineInfo{Machine: "m2", Owner: owner}
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	if err := h.apply.Do(ctx, h.settle(root, "m2")); err != nil {
		t.Fatal(err)
	}
	if s := h.branches.snap(t, root); s.Focus.Machine != "m2" || len(s.Mounts) != 2 || s.Mounts[0].Machine != laptop || s.Mounts[1].Machine != "m2" {
		t.Fatalf("branch = %+v, want m1+m2 mounted and m2 focused", s)
	}
}

// Port of TestMachine_ApprovalRechecksAfterTheUserAnswers at the place the
// mount is applied: a machine that went offline while the user decided is
// not mounted.
func TestApplyMountApprovalOfflineMachine(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.status.offline[laptop] = true
	var offline *ErrMachineOffline
	if err := h.apply.Do(context.Background(), h.settle(root, laptop)); !errors.As(err, &offline) {
		t.Fatalf("apply offline = %v, want ErrMachineOffline", err)
	}
	if s := h.branches.snap(t, root); len(s.Mounts) != 0 || !s.Focus.None() {
		t.Fatalf("offline machine mounted: %+v", s)
	}
}
