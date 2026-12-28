package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
)

type failingBoundaryRepo struct {
	envapp.BranchEnvRepo
	err error
}

func (r failingBoundaryRepo) Get(context.Context, kernel.BranchID) (*envdomain.BranchEnv, int64, error) {
	return nil, 0, r.err
}

// TestEndRunBoundaryReadFailureDoesNotLeakReason verifies that when checking
// the isolation boundary fails with a permanent non-transient error during
// EndRun on a delegated child, EndTree still commits and releases the branch
// writer slot, Result.Inline does not leak sensitive child failure text, and
// cross-boundary background notices are suppressed while delivery is claimed.
func TestEndRunBoundaryReadFailureDoesNotLeakReason(t *testing.T) {
	t.Parallel()
	const secretReason = "sensitive-isolated-failure-detail-xyz"
	permErr := errors.New("corrupt branch environment row")
	for _, background := range []bool{false, true} {
		name := "foreground"
		if background {
			name = "background"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				parent := answered(t, r.fx, "parent")
				child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child", Background: background})
				in := claim(t, r.fx, child.ID, time.Minute)
				cw := runWrite(t, r.fx, child.ID, in.Lease)
				open(t, r.fx, cw)

				stores := r.Stores
				origEnv := stores.Env
				stores.Env = func(tx store.Tx) envapp.Repos {
					repos := origEnv(tx)
					repos.Branches = failingBoundaryRepo{BranchEnvRepo: repos.Branches, err: permErr}
					return repos
				}

				out := execdomain.Outcome{Status: execdomain.Failed, Reason: secretReason}
				if err := stores.EndRun(t.Context(), endPlan(t, r.fx, child.ID, in.Lease, out)); err != nil {
					t.Fatalf("EndRun with permanent boundary read error: %v", err)
				}

				e := execution(t, r.fx, child.Exec())
				if !e.IsEnded() {
					t.Fatalf("child exec state = %s, want ended", e.State())
				}
				if strings.Contains(string(e.Result().Inline), secretReason) {
					t.Fatalf("Result.Inline leaked sensitive reason: %q", string(e.Result().Inline))
				}
				if !strings.Contains(string(e.Result().Inline), "isolation boundary check failed") {
					t.Fatalf("Result.Inline = %q, want generic boundary check failure message", string(e.Result().Inline))
				}
				if background {
					if e.State() != execdomain.StateDelivered || e.Route() != execdomain.ToInbox {
						t.Fatalf("background child state=%s route=%s, want delivered/to_inbox", e.State(), e.Route())
					}
					if ns := notices(t, r.fx, parent.Branch); len(ns) != 0 {
						t.Fatalf("background child leaked %d notices to parent branch on unverified boundary", len(ns))
					}
				}
				// Verify branch writer slot was released so a new run can be admitted on the child branch.
				sendOut := r.send(t, child.Branch, "after-boundary-fail")
				if sendOut.Queued {
					t.Fatal("child branch writer slot remained wedged after EndRun")
				}
			})
		})
	}
}
