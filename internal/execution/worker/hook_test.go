package worker_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/execution/worker"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type noWork struct{}

func (noWork) VoidTx(context.Context, store.Tx, workapp.ItemRef) error            { return nil }
func (noWork) WakeTx(context.Context, store.Tx, workapp.ItemRef, time.Time) error { return nil }
func (noWork) EnqueueTx(context.Context, store.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "", false, nil
}

// TestAttemptEnd: execution's hook closes the execution of an item that
// ended finally with nobody ending it, as work's event says it ended: a
// timeout seals timed_out, a cancel cancelled, any other final end
// interrupted; an end that reruns the item leaves it live.
func TestAttemptEnd(t *testing.T) {
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, testAttemptEnd)
}

func testAttemptEnd(t *testing.T, db store.DB) {
	ctx := context.Background()
	st, err := executiondata.New(db, executiondata.BatchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := app.New(app.Deps{Tx: db, Bind: st.Bind, Leases: db.Leases(), Batcher: st.Batcher(), Tail: st, Hints: db.Hints(),
		Work: noWork{}, Clock: logicalclock.New(time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)), Holds: db.Process()})
	if err != nil {
		t.Fatal(err)
	}
	hook := worker.AttemptEnd(func() *app.Service { return svc }, st)
	for i, c := range []struct {
		name   string
		out    workdomain.OutcomeKind
		next   workdomain.ItemState
		want   domain.State
		status domain.Status
	}{
		{"rerun stays live", workdomain.OutcomeAbandoned, workdomain.Scheduled, domain.StateLive, ""},
		{"dead is interrupted", workdomain.OutcomeAbandoned, workdomain.Dead, domain.StateDelivered, domain.Interrupted},
		{"timed out", workdomain.OutcomeTimedOut, workdomain.Dead, domain.StateDelivered, domain.TimedOut},
		{"cancelled", workdomain.OutcomeCancelled, workdomain.Cancelled, domain.StateDelivered, domain.Cancelled},
	} {
		id := kernel.ExecID("cmd" + string(rune('a'+i)))
		item := workdomain.ItemID("w-" + string(id))
		if _, _, err := svc.Start(ctx, app.StartCmd{ID: id, Kind: domain.KindCommand, Delivery: domain.Background,
			Work: workdomain.ItemID(item), Owner: "o1", Branch: "b1", RootRun: "r1"}); err != nil {
			t.Fatal(err)
		}
		// A background command's attempt took the lease and died before
		// opening its gen; a run's root is the run's to end.
		err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			_, done := db.Process().Hold(ctx, kernel.ExecFenceKey(id))
			defer done()
			l, err := db.Leases().Acquire(tx, kernel.ExecFenceKey(id))
			if err != nil {
				return err
			}
			ev := workdomain.AttemptEnded{ItemID: item, Kind: "run.attempt", Outcome: workdomain.Outcome{Kind: c.out},
				NextState: c.next}
			return hook(ctx, tx, ev, l)
		})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		v, err := svc.GetStatus(ctx, kernel.Principal{Owner: "o1"}, id)
		if err != nil {
			t.Fatal(err)
		}
		if v.State != c.want || v.Outcome.Status != c.status {
			t.Errorf("%s: state %s outcome %+v, want %s %s", c.name, v.State, v.Outcome, c.want, c.status)
		}
	}
}
