package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestPrivateCallerKeyAndGuards(t *testing.T) {
	t.Parallel()
	if got := relayapp.PrivateCallerKey("req-123"); got != "egress:req:req-123" {
		t.Fatalf("PrivateCallerKey = %q, want egress:req:req-123", got)
	}
	clk := logicalclock.New(time.Unix(1000, 0))
	ref, release, err := relayapp.HoldPrivateCaller(t.Context(), nil, clk, "req-1")
	if err != nil || ref != (kernel.LeaseRef{}) {
		t.Fatalf("nil db: ref=%+v err=%v", ref, err)
	}
	release()

	ref, release, err = relayapp.HoldPrivateCaller(t.Context(), nil, clk, "")
	if err != nil || ref != (kernel.LeaseRef{}) {
		t.Fatalf("empty reqID: ref=%+v err=%v", ref, err)
	}
	release()
}

func TestCallerLeaseMatrix(t *testing.T) {
	matrix.Run(t, nil, func(t *testing.T, db store.DB) {
		clk := logicalclock.New(time.Unix(2000, 0))

		// Zero ref is always alive in CheckCallerTx.
		if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			alive, err := relayapp.CheckCallerTx(tx, db, kernel.LeaseRef{})
			if err != nil {
				return err
			}
			if !alive {
				t.Error("zero ref should be alive")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// HoldPrivateCaller acquires a live lease that CheckCallerTx and DeadCallers see as alive.
		reqCtx, cancelReq := context.WithCancel(t.Context())
		ref, release, err := relayapp.HoldPrivateCaller(reqCtx, db, clk, "req-live")
		if err != nil {
			t.Fatalf("HoldPrivateCaller: %v", err)
		}
		if ref.Key != "egress:req:req-live" || ref.Gen <= 0 {
			t.Fatalf("unexpected ref: %+v", ref)
		}

		if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			alive, err := relayapp.CheckCallerTx(tx, db, ref)
			if err != nil {
				return err
			}
			if !alive {
				t.Error("held private caller should be alive")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Acquire a second lease, then steal it so its old Gen is stale.
		_, doneStolen := db.Process().Hold(t.Context(), "caller:stolen")
		defer doneStolen()
		var oldGen, newGen kernel.LeaseRef
		if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			r, err := db.Leases().Acquire(tx, "caller:stolen")
			if err != nil {
				return err
			}
			tx.OnCommit(func() { oldGen = r })
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			r, err := db.Leases().Acquire(tx, "caller:stolen", store.Steal())
			if err != nil {
				return err
			}
			tx.OnCommit(func() { newGen = r })
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Stale Gen fails CheckCallerTx with (false, nil).
		if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			alive, err := relayapp.CheckCallerTx(tx, db, oldGen)
			if err != nil {
				return err
			}
			if alive {
				t.Error("stale Gen should not be alive")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		missingRef := kernel.LeaseRef{Key: "caller:missing", Gen: 1}
		dead, err := relayapp.DeadCallers(t.Context(), db, []kernel.LeaseRef{
			{},
			ref,
			newGen,
			oldGen,
			missingRef,
			oldGen, // duplicate ref
		})
		if err != nil {
			t.Fatalf("DeadCallers: %v", err)
		}
		if dead[kernel.LeaseRef{}] || dead[ref] || dead[newGen] {
			t.Fatalf("live or zero refs marked dead: %+v", dead)
		}
		if !dead[oldGen] || !dead[missingRef] {
			t.Fatalf("expected oldGen and missingRef dead: %+v", dead)
		}

		// Cancel reqCtx BEFORE calling release: DetachedContext must still release and forget the row.
		cancelReq()
		release()
		release() // idempotent

		if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			alive, err := relayapp.CheckCallerTx(tx, db, ref)
			if err != nil {
				return err
			}
			if alive {
				t.Error("released private caller should not be alive")
			}
			infos, err := db.Leases().Get(tx, ref.Key)
			if err != nil {
				return err
			}
			if len(infos) != 0 {
				t.Errorf("expected forgotten lease row, got %+v", infos)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		deadAfter, err := relayapp.DeadCallers(t.Context(), db, []kernel.LeaseRef{ref})
		if err != nil {
			t.Fatalf("DeadCallers after release: %v", err)
		}
		if !deadAfter[ref] {
			t.Fatalf("released ref should be marked dead: %+v", deadAfter)
		}

		// Empty and zero-only slices return nil without error.
		if d, err := relayapp.DeadCallers(t.Context(), db, nil); err != nil || len(d) != 0 {
			t.Fatalf("DeadCallers(nil) = (%v, %v)", d, err)
		}
		if d, err := relayapp.DeadCallers(t.Context(), db, []kernel.LeaseRef{{}}); err != nil || len(d) != 0 {
			t.Fatalf("DeadCallers(zero) = (%v, %v)", d, err)
		}
	})
}

func TestCallerLeaseRetiredHolderIsDead(t *testing.T) {
	matrix.Run(t, nil, func(t *testing.T, db store.DB) {
		clk := logicalclock.New(time.Unix(3000, 0))
		ref, release, err := relayapp.HoldPrivateCaller(t.Context(), db, clk, "req-retire")
		if err != nil {
			t.Fatalf("HoldPrivateCaller: %v", err)
		}
		defer release()

		if err := db.Process().Retire(t.Context()); err != nil {
			t.Fatalf("Retire: %v", err)
		}

		// HoldPrivateCaller returns zero ref + noop once process is not alive.
		zeroRef, noop, err := relayapp.HoldPrivateCaller(t.Context(), db, clk, "req-after-retire")
		if err != nil || zeroRef != (kernel.LeaseRef{}) {
			t.Fatalf("HoldPrivateCaller after retire = (%+v, %v)", zeroRef, err)
		}
		noop()

		// CheckCallerTx sees holder is no longer live (even though row Gen did not move).
		if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			alive, err := relayapp.CheckCallerTx(tx, db, ref)
			if err != nil {
				return err
			}
			if alive {
				t.Error("retired holder lease should not be alive")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		dead, err := relayapp.DeadCallers(t.Context(), db, []kernel.LeaseRef{ref})
		if err != nil {
			t.Fatalf("DeadCallers after retire: %v", err)
		}
		if !dead[ref] {
			t.Fatalf("expected retired holder ref marked dead: %+v", dead)
		}
	})
}
