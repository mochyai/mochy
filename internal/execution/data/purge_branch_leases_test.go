package data_test

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestPurgeBranchesForgetsExecLeases verifies that PurgeBranchesIn forgets
// unheld exec:<id> rows in store_leases for dropped branches (so leases do not
// orphan when a branch is purged before StreamTTL expires), while leaving
// live-held leases and other branches' leases intact.
func TestPurgeBranchesForgetsExecLeases(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, func(t *testing.T, db store.DB) {
		e := newEnv(t, db)
		ctx := t.Context()

		// Branch A: one ended tool (released exec lease) and one live tool (held exec lease).
		branchA := kernel.BranchID("br-purge-a")
		branchB := kernel.BranchID("br-keep-b")

		startOn := func(branch kernel.BranchID) (kernel.ExecID, kernel.LeaseRef) {
			id := newID("tool")
			_, lease, err := e.svc.Start(ctx, app.StartCmd{
				ID: id, Kind: domain.KindTool, Delivery: domain.Foreground,
				Owner: "o1", Branch: branch, RootRun: kernel.RunID(id),
			})
			must(t, "start", err)
			return id, *lease
		}

		endedA, leaseEndedA := startOn(branchA)
		a1, err := e.svc.OpenAttempt(ctx, endedA, leaseEndedA, 0, false, nil)
		must(t, "open endedA", err)
		must(t, "end endedA", e.svc.End(ctx, a1, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}))

		heldA, _ := startOn(branchA)
		endedB, leaseEndedB := startOn(branchB)
		aB, err := e.svc.OpenAttempt(ctx, endedB, leaseEndedB, 0, false, nil)
		must(t, "open endedB", err)
		must(t, "end endedB", e.svc.End(ctx, aB, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}))

		leaseCount := func(id kernel.ExecID) int {
			var n int
			if err := db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				return query.Of(sn).QueryRow(`SELECT COUNT(*) FROM store_leases WHERE key = ?`, kernel.ExecFenceKey(id)).Scan(&n)
			}); err != nil {
				t.Fatal(err)
			}
			return n
		}
		if leaseCount(endedA) != 1 || leaseCount(heldA) != 1 || leaseCount(endedB) != 1 {
			t.Fatalf("pre-purge lease counts = (%d, %d, %d), want (1, 1, 1)",
				leaseCount(endedA), leaseCount(heldA), leaseCount(endedB))
		}

		// Purge branchA before StreamTTL elapses.
		must(t, "PurgeBranchesIn", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			n, err := e.svc.PurgeBranchesIn(ctx, e.svc.Unit(tx), []kernel.BranchID{branchA})
			if err != nil {
				return err
			}
			if n != 2 {
				t.Errorf("PurgeBranchesIn deleted %d executions, want 2", n)
			}
			return nil
		}))

		if got := leaseCount(endedA); got != 0 {
			t.Fatalf("endedA exec lease count after PurgeBranchesIn = %d, want 0", got)
		}
		if got := leaseCount(heldA); got != 1 {
			t.Fatalf("heldA live exec lease count after PurgeBranchesIn = %d, want 1 (must not forget live lease)", got)
		}
		if got := leaseCount(endedB); got != 1 {
			t.Fatalf("endedB exec lease count on kept branch = %d, want 1", got)
		}
	})
}
