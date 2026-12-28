package app

import (
	"context"
	"errors"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// timeoutItems is work's in-Tx commands, recording the reschedules and
// answering err.
type timeoutItems struct {
	got []workapp.ItemRef
	at  []time.Time
	err error
}

func (w *timeoutItems) EnqueueTx(context.Context, store.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "", false, w.err
}

func (w *timeoutItems) WakeTx(context.Context, store.Tx, workapp.ItemRef, time.Time) error {
	return w.err
}

func (w *timeoutItems) RescheduleTx(_ context.Context, _ store.Tx, ref workapp.ItemRef, at time.Time) error {
	w.got, w.at = append(w.got, ref), append(w.at, at)
	return w.err
}

// A question's timeout moves by its item's dedupe key, the QuestionID; an
// item that already ended has nothing to move, and any other failure fails
// the Tx that moves it.
func TestRescheduleMovesTheTimeoutItem(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	boom := errors.New("boom")
	for _, c := range []struct {
		name string
		err  error
		want error
	}{{"moved", nil, nil}, {"ended item", workdomain.ErrTerminal, nil}, {"failure", boom, boom}} {
		t.Run(c.name, func(t *testing.T) {
			w := &timeoutItems{err: c.err}
			q := NewQuestions(QuestionDeps{Work: w})
			if err := q.reschedule(context.Background(), nil, "q_1", at); !errors.Is(err, c.want) {
				t.Fatalf("reschedule = %v, want %v", err, c.want)
			}
			if want := workapp.RefKey(KindQuestionTimeout, "q_1"); len(w.got) != 1 || w.got[0] != want || !w.at[0].Equal(at) {
				t.Fatalf("rescheduled %v at %v, want %v at %v", w.got, w.at, want, at)
			}
		})
	}
}

// A tool call that shares an open mount approval card writes no separate
// QuestionAsked fact, so answering the shared card clears PendingQuestions and
// restores the branch's activity status from awaiting_input to running.
func TestSharedApprovalAnswerClearsActivityAwaitingInput(t *testing.T) {
	t.Parallel()
	migs := []store.Migrations{workdata.Migrations(), executiondata.Migrations(), activitydata.Migrations()}
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		clk := logicalclock.New(t0)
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
		mem := newFakeDB()
		var opened []domain.QuestionID
		qs := NewQuestions(QuestionDeps{
			Tx: db, Process: db.Process(), Clock: clk, Activity: act, Exec: exec, Work: wq,
			Bind: func(_ store.Tx, s FactSink) Repos {
				return Repos{Items: fakeItems{mem}, Questions: fakeQuestions{mem}, Presence: fakePresence{mem}, Facts: s}
			},
			OnOpened: []OnQuestionOpened{func(_ context.Context, tx store.Tx, q domain.Question) error {
				id := q.ID()
				tx.OnCommit(func() { opened = append(opened, id) })
				return nil
			}},
		})

		// Open the branch entry and mark run r1 active in activity, and start r1's root execution.
		err = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			l := act.Begin(tx)
			l.Add(
				actdomain.BranchForked{Owner: alice.Owner, Tree: "t1", Branch: "b1", Origin: actdomain.OriginUser, At: t0},
				actdomain.RunStarted{Branch: "b1", Run: "r1", At: t0},
			)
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
			return l.Flush(ctx)
		})
		if err != nil {
			t.Fatal(err)
		}

		// Two tool calls in the same round ask mount approval for machine m1; the second shares the first's card.
		var firstID domain.QuestionID
		for i, callID := range []string{"c1", "c2"} {
			d, err := ApprovalDeferred(kernel.ExecID("x-"+callID), tool.Pos{Path: "n1", Index: i}, "m1")
			if err != nil {
				t.Fatal(err)
			}
			err = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				l := act.Begin(tx)
				w, shown, err := qs.AskIn(ctx, l, t0, AskRef{
					Owner: alice.Owner, Branch: "b1", RootBranch: "b1", Run: "r1", RootRun: "r1",
					Exec: "r1", ToolCallID: callID, WireCall: callID,
					Policy: domain.AwayPolicy{AwayTimeout: time.Minute},
				}, d)
				if err != nil {
					return err
				}
				if (i == 0) != shown {
					t.Fatalf("call %d shown = %v, want %v", i, shown, i == 0)
				}
				if i == 0 {
					firstID = w.Question.ID()
				}
				return l.Flush(ctx)
			})
			if err != nil {
				t.Fatal(err)
			}
		}

		if len(opened) != 1 || opened[0] != firstID {
			t.Fatalf("OnOpened fired for %v, want only [%s]", opened, firstID)
		}

		v := domain.Approve(domain.ScopeSession)
		if _, err := qs.Answer(ctx, alice, firstID, domain.Answer{Verdict: &v}); err != nil {
			t.Fatal(err)
		}

		err = db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			e, ok, err := act(tx).Entries.Get(ctx, "b1")
			if err != nil {
				return err
			}
			if !ok {
				t.Fatal("activity entry absent")
			}
			if len(e.PendingQuestions) != 0 || actdomain.Status(e) != actdomain.StatusRunning {
				t.Fatalf("after answering shared approval: status=%s pending=%v, want running with none pending",
					actdomain.Status(e), e.PendingQuestions)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
