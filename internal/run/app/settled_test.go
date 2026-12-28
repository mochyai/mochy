package app_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// wakeQueued reports whether the run.wake item of j exists, and checks its
// payload when it does.
func wakeQueued(t *testing.T, d fx, j runapp.WakeJob) bool {
	t.Helper()
	it, _, err := d.Work.Get(ctx, workapp.RefKey(runapp.KindWake, workdomain.DedupeKey(j.DedupeKey())))
	if errors.Is(err, workapp.ErrNotFound) {
		return false
	}
	if it.State().Terminal() {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	if got, err := runapp.DecodeWake(it.Payload()); err != nil || got != j {
		t.Fatalf("payload %+v, %v, want %+v", got, err, j)
	}
	return true
}

// clearWake voids j's run.wake item when one is queued, so a test sees
// only what its own Tx enqueues.
func clearWake(t *testing.T, d fx, j runapp.WakeJob) {
	t.Helper()
	err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return d.Stores.Work.VoidTx(ctx, tx, workapp.RefKey(runapp.KindWake, workdomain.DedupeKey(j.DedupeKey())))
	})
	if err != nil && !errors.Is(err, workapp.ErrNotFound) {
		t.Fatal(err)
	}
}

// claimWake acquires the live run.wake work item for j using work's real claim
// machinery.
func claimWake(t *testing.T, d fx, j runapp.WakeJob) workapp.AttemptInput {
	t.Helper()
	it, _, err := d.Work.Get(ctx, workapp.RefKey(runapp.KindWake, workdomain.DedupeKey(j.DedupeKey())))
	if err != nil {
		t.Fatalf("get wake item: %v", err)
	}
	s, _ := kinds(runapp.KindWake)
	in, err := acquireItem(t, d.DB, d.Work, it, time.Now(), s)
	if err != nil {
		t.Fatalf("claim wake item: %v", err)
	}
	return in
}

// The run end Tx enqueues its branch's run.wake only when pending inbox items
// exist: an idle branch leaves no useless run.wake; a branch with a pending
// item enqueues run.wake on commit and leaves nothing on rollback.
func TestRunEndWakesTheBranch(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		// Idle branch (0 pending items): EndRun skips run.wake.
		wIdle, inIdle := claimed(t, d, "idle-1", time.Minute)
		idleJob := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: wIdle.Branch}
		clearWake(t, d, idleJob)
		if err := d.Stores.EndRun(ctx, endPlan(t, d, wIdle.Ref.Run, inIdle.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		if wakeQueued(t, d, idleJob) {
			t.Fatal("idle run end enqueued an unnecessary run.wake")
		}

		// Branch with a pending inbox item: rollback leaves nothing, commit enqueues run.wake.
		w, in := claimed(t, d, "pending-1", time.Minute)
		job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: w.Branch}
		if err := d.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
			_, _, err := inboxapp.EnqueueIn(ctx, runapp.InboxIn(d.Stores, l), time.Now(), inboxapp.NewItem{
				Owner: owner, Branch: w.Branch, Kind: inboxdomain.Turn, Mode: inboxdomain.Queued,
				Key: "pending-k1", Content: inboxdomain.Content{Text: "follow up"},
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		clearWake(t, d, job)
		p := endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Completed())
		boom := errors.New("boom")
		err := d.Loop().InTx(ctx, func(ctx context.Context, tx store.Tx, _ *actapp.Listing) error {
			if err := d.Stores.EndRunIn(ctx, tx, p); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatal(err)
		}
		if wakeQueued(t, d, job) {
			t.Fatal("a rolled-back run end left a run.wake")
		}
		if err := d.Stores.EndRun(ctx, endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		if !wakeQueued(t, d, job) {
			t.Fatal("no run.wake after the run end with a pending item")
		}
	})
}

// Deterministic + concurrent verification that pending Turn and TaskNotice
// items queued while a run is active are never stranded without a live
// run.wake:
//  1. Deterministic barrier: queueInput inserts an item and enqueues run.wake;
//     that run.wake is claimed and succeeds as a no-op while the old run is
//     still active; EndRun then commits and its hasPendingInbox check MUST
//     re-enqueue run.wake for both Turn and TaskNotice.
//  2. Concurrent race: EndRun and queueInput serialize on conv_branches FOR
//     UPDATE so a pending item always leaves a live run.wake item.
func TestEndRunConcurrentQueueInputNeverDropsWake(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		r := newRig(t, d)
		wakeSpec, _ := kinds(runapp.KindWake)

		// 1. Deterministic synchronous proof for BOTH pending Turn and pending TaskNotice:
		// queueInput inserts an item and enqueues run.wake; that run.wake is
		// claimed and finishes as a no-op while the old run still holds the
		// branch; EndRun then commits and hasPendingInbox MUST re-enqueue run.wake.
		for _, tc := range []struct {
			name string
			kind inboxdomain.ItemKind
		}{
			{"turn", inboxdomain.Turn},
			{"task_notice", inboxdomain.TaskNotice},
		} {
			w, in := claimed(t, d, "det-"+tc.name, time.Minute)
			job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: w.Branch}
			clearWake(t, d, job)

			if err := d.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
				content := inboxdomain.Content{Text: "pending " + tc.name}
				if tc.kind == inboxdomain.TaskNotice {
					content.Notice = inboxdomain.Notice{Source: "bg", Status: "completed"}
				}
				_, _, err := runapp.QueueInput(d.Stores, ctx, l, inboxapp.NewItem{
					Owner: owner, Branch: w.Branch, Kind: tc.kind, Mode: inboxdomain.Queued,
					Key:     inboxdomain.IdempotencyKey("det-k-" + tc.name),
					Content: content,
				})
				return err
			}); err != nil {
				t.Fatalf("%s queueInput: %v", tc.name, err)
			}
			wIn := claimWake(t, d, job)
			if err := r.wakes().WakeOnFacts(ctx, job, string(wIn.ItemID)); err != nil {
				t.Fatalf("%s WakeOnFacts: %v", tc.name, err)
			}
			if _, err := d.Work.End(ctx, wIn.No, wIn.Lease, workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}, time.Now(), wakeSpec); err != nil {
				t.Fatalf("%s work.End: %v", tc.name, err)
			}
			if wakeQueued(t, d, job) {
				t.Fatalf("%s: expected initial wake to be terminal before EndRun", tc.name)
			}
			if err := d.Stores.EndRun(ctx, endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Completed())); err != nil {
				t.Fatalf("%s EndRun: %v", tc.name, err)
			}
			if !wakeQueued(t, d, job) {
				t.Fatalf("%s: EndRun did not re-enqueue run.wake for pending item", tc.name)
			}
		}

		// 2. Concurrent race between EndRun and queueInput.
		for round := range 8 {
			w, in := claimed(t, d, fmt.Sprintf("race-%d", round), time.Minute)
			job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: w.Branch}
			clearWake(t, d, job)

			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make(chan error, 2)

			wg.Go(func() {
				<-start
				errs <- d.Stores.EndRun(ctx, endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Completed()))
			})
			wg.Go(func() {
				<-start
				errs <- d.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
					_, _, err := runapp.QueueInput(d.Stores, ctx, l, inboxapp.NewItem{
						Owner: owner, Branch: w.Branch, Kind: inboxdomain.Turn, Mode: inboxdomain.Queued,
						Key:     inboxdomain.IdempotencyKey(fmt.Sprintf("race-q-%d", round)),
						Content: inboxdomain.Content{Text: "concurrent follow up"},
					})
					return err
				})
			})
			close(start)
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
			}
			if !wakeQueued(t, d, job) {
				t.Fatalf("round %d: concurrent EndRun + queueInput stranded a pending item without run.wake", round)
			}
		}
	})
}

// Exercises the real work claim -> enqueue-while-Running -> WaitGen/RerunAt ->
// End (re-scheduled) -> re-claim -> re-dispatch lifecycle for run.wake on the
// SAME work item ID, verifying WakeOnFacts admits the next pending batch
// without colliding on AdmitKey.
func TestWakeRequeuedSameItemAdmitsNextBatch(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		r := newRig(t, d)
		wakeSpec, _ := kinds(runapp.KindWake)

		w, in := claimed(t, d, "rewake-seed", time.Minute)
		if err := d.Stores.EndRun(ctx, endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: w.Branch}
		clearWake(t, d, job)

		// Enqueue item #1 -> creates the run.wake work item.
		if err := d.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
			_, _, err := runapp.QueueInput(d.Stores, ctx, l, inboxapp.NewItem{
				Owner: owner, Branch: w.Branch, Kind: inboxdomain.Turn, Mode: inboxdomain.Queued,
				Key: "rewake-k-0", Content: inboxdomain.Content{Text: "msg-0"},
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// Claim the run.wake work item (state becomes Running).
		w1 := claimWake(t, d, job)
		itemID := w1.ItemID

		// Run WakeOnFacts for batch #1 -> admits active wake run #1.
		if err := r.wakes().WakeOnFacts(ctx, job, string(itemID)); err != nil {
			t.Fatalf("wake 0: %v", err)
		}
		active0, err := d.Runs.Active(ctx, w.Branch)
		if err != nil || active0 == nil {
			t.Fatalf("wake 0: expected active wake run, got %v, err=%v", active0, err)
		}
		inWake0 := claim(t, d, active0.ID, time.Minute)
		if err := d.Stores.EndRun(ctx, endPlan(t, d, active0.ID, inWake0.Lease, rundomain.Completed())); err != nil {
			t.Fatalf("wake 0 end: %v", err)
		}

		// WHILE w1 is STILL Running, enqueue item #2 on the same branch ->
		// EnqueueTx hits the live Running run.wake item and bumps WaitGen/RerunAt!
		if err := d.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
			_, _, err := runapp.QueueInput(d.Stores, ctx, l, inboxapp.NewItem{
				Owner: owner, Branch: w.Branch, Kind: inboxdomain.Turn, Mode: inboxdomain.Queued,
				Key: "rewake-k-1", Content: inboxdomain.Content{Text: "msg-1"},
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// Finish w1 -> work transitions the SAME itemID back to Scheduled (due to RerunAt), not Succeeded!
		state, err := d.Work.End(ctx, w1.No, w1.Lease, workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}, time.Now(), wakeSpec)
		if err != nil {
			t.Fatalf("end wake 0: %v", err)
		}
		if state != workdomain.Scheduled {
			t.Fatalf("after enqueue-while-Running, work.End state = %v, want Scheduled", state)
		}

		// Re-claim the SAME work item ID and dispatch WakeOnFacts for batch #2!
		w2 := claimWake(t, d, job)
		if w2.ItemID != itemID {
			t.Fatalf("re-claimed wake item ID = %s, want same item %s", w2.ItemID, itemID)
		}
		if err := r.wakes().WakeOnFacts(ctx, job, string(w2.ItemID)); err != nil {
			t.Fatalf("wake 1: %v", err)
		}
		active1, err := d.Runs.Active(ctx, w.Branch)
		if err != nil || active1 == nil || active1.ID == active0.ID {
			t.Fatalf("wake 1: expected fresh active wake run != %s, got %v (err=%v)", active0.ID, active1, err)
		}
		if _, err := d.Work.End(ctx, w2.No, w2.Lease, workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}, time.Now(), wakeSpec); err != nil {
			t.Fatalf("end wake 1: %v", err)
		}
	})
}
