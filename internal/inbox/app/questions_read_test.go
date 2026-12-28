package app_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type countedReadDB struct {
	store.DB
	inTx  atomic.Int64
	reads atomic.Int64
}

func (c *countedReadDB) InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error {
	c.inTx.Add(1)
	return c.DB.InTx(ctx, fn, opts...)
}

func (c *countedReadDB) Read(ctx context.Context, fn func(ctx context.Context, s store.Snapshot) error) error {
	c.reads.Add(1)
	return c.DB.Read(ctx, fn)
}

func TestQuestionsReadUsesDBReadNotWriteTx(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{
		workdata.Migrations(),
		executiondata.Migrations(),
		activitydata.Migrations(),
		inboxdata.Migrations(),
	}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		t0 := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
		clk := logicalclock.New(t0)
		alice := kernel.Principal{Owner: "o1"}

		ws := workdata.New(db, workdata.Options{Kinds: func(workdomain.KindName) (workdomain.KindSpec, error) {
			return workdomain.KindSpec{
				MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
				Backoff:  workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
				FenceKey: func(id workdomain.ItemID, _ []byte) string { return "item:" + string(id) },
			}, nil
		}})
		wq := workapp.NewQueue(ws, clk)
		es, err := executiondata.New(db, executiondata.BatchOptions{Period: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		exec, err := execapp.New(execapp.Deps{
			Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(),
			Batcher: es.Batcher(), Tail: es, Hints: db.Hints(), Work: wq, Clock: clk,
		})
		if err != nil {
			t.Fatal(err)
		}
		act := actapp.Binder(activitydata.New(db).Bind)
		ist := inboxdata.New(db)
		isvc := inboxapp.NewService(ist.Bind, ist)

		// Seed a run and one approval question.
		writeQs := inboxapp.NewQuestions(inboxapp.QuestionDeps{
			Tx: db, Process: db.Process(), Clock: clk, Bind: isvc.Bind,
			ReadBind: isvc.SnapshotBinder(), Activity: act, Exec: exec, Work: wq,
		})
		pos := tool.Pos{Path: "n1", Index: 0}
		d, err := inboxapp.ApprovalDeferred("x-c1", pos, "m1")
		if err != nil {
			t.Fatal(err)
		}
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			l := act.Begin(tx)
			wItem, _, err := wq.EnqueueTx(ctx, tx, workapp.EnqueueReq{Kind: "run.attempt", Key: "r1", Payload: []byte("r1")})
			if err != nil {
				return err
			}
			if _, _, err := exec.StartIn(ctx, exec.Unit(tx), execapp.StartCmd{
				ID: "r1", Kind: execdomain.KindRun, Delivery: execdomain.Foreground,
				Work: wItem, Owner: alice.Owner, Branch: "b1", RootRun: "r1",
			}); err != nil {
				return err
			}
			if _, _, err := writeQs.AskIn(ctx, l, t0, inboxapp.AskRef{
				Owner: alice.Owner, Branch: "b1", RootBranch: "b1", Run: "r1", RootRun: "r1",
				Exec: "r1", ToolCallID: pos.CallID(), WireCall: "wire-1",
				Policy: inboxdomain.AwayPolicy{AwayTimeout: time.Minute},
			}, d); err != nil {
				return err
			}
			return l.Flush(ctx)
		}); err != nil {
			t.Fatal(err)
		}

		cdb := &countedReadDB{DB: db}
		readQs := inboxapp.NewQuestions(inboxapp.QuestionDeps{
			Tx: cdb, Process: db.Process(), Clock: clk, Bind: isvc.Bind,
			ReadBind: isvc.SnapshotBinder(), Activity: act, Exec: exec, Work: wq,
		})

		if _, err := readQs.ByCall(ctx, alice, "b1", "wire-1"); err != nil {
			t.Fatalf("ByCall: %v", err)
		}
		if got, err := readQs.PendingOnBranch(ctx, alice, "b1"); err != nil || len(got) != 1 {
			t.Fatalf("PendingOnBranch = %d, %v; want 1", len(got), err)
		}
		if got, err := readQs.PendingUnder(ctx, alice, "r1"); err != nil || len(got) != 1 {
			t.Fatalf("PendingUnder = %d, %v; want 1", len(got), err)
		}
		if _, st, err := readQs.LatestApproval(ctx, alice.Owner, "b1", "m1"); err != nil || st.Status != inboxdomain.ApprovalPending {
			t.Fatalf("LatestApproval = %+v, %v; want pending", st, err)
		}
		if _, st, err := readQs.CallApproval(ctx, "r1", pos); err != nil || st.Status != inboxdomain.ApprovalPending {
			t.Fatalf("CallApproval = %+v, %v; want pending", st, err)
		}

		if got := cdb.inTx.Load(); got != 0 {
			t.Fatalf("question reads opened %d write InTx transactions, want 0", got)
		}
		if got := cdb.reads.Load(); got != 5 {
			t.Fatalf("question reads opened %d DB.Read snapshots, want 5", got)
		}
	})
}
