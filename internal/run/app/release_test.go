package app_test

import (
	"fmt"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// turns lists b's queued Turns.
func turns(t *testing.T, d fx, b kernel.BranchID) []inboxdomain.Item {
	t.Helper()
	items, err := d.Inbox.Queue(ctx, owner, b)
	if err != nil {
		t.Fatal(err)
	}
	var out []inboxdomain.Item
	for _, it := range items {
		if it.Kind() == inboxdomain.Turn {
			out = append(out, it)
		}
	}
	return out
}

// sendNowPlan is send-now of text under key against the stored run, as
// run's SendNow plans it.
func sendNowPlan(t *testing.T, d fx, run kernel.RunID, b kernel.BranchID, key, text string) runapp.ReleasePlan {
	t.Helper()
	r, err := d.Runs.Get(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	return runapp.ReleasePlan{Run: r, Branch: b, Message: &msg.Message{Role: "user", Content: text},
		Key: rundomain.AdmitKey(key)}
}

// parked claims run "1" and records an approval ask for its first call:
// the run waits on that question, which only the loop's fold says.
func parked(t *testing.T, d fx) (loopapp.Write, workapp.AttemptInput, loopapp.ResultWrite) {
	t.Helper()
	w, in := claimed(t, d, "1", time.Minute)
	rs := adopted(t, d, &w, 1)
	rs[0].Effect, rs[0].Approval = loopapp.EffectAsk, "m1"
	if _, err := writes(d).RecordResults(ctx, w, rs); err != nil {
		t.Fatal(err)
	}
	return w, in, rs[0]
}

// Send-now on a run waiting on a question supersedes the question, queues
// the Turn as SendNow and wakes the item in one commit; the run stays
// running. A plan without a message (a take-over) settles the question
// all the same.
func TestReleaseResumesParkedRun(t *testing.T) {
	t.Parallel()
	for _, withMessage := range []bool{true, false} {
		t.Run(fmt.Sprintf("message=%t", withMessage), func(t *testing.T) {
			t.Parallel()
			one(t, func(t *testing.T, d fx) {
				w, in, call := parked(t, d)
				before := itemOf(t, d, in).WaitGen
				p := sendNowPlan(t, d, w.Ref.Run, w.Branch, "k-now", "stop and do this")
				if !withMessage {
					p.Message = nil
				}
				if err := runapp.Release(d.Stores, ctx, p); err != nil {
					t.Fatal(err)
				}
				if st, _ := runStatus(t, d, w.Ref.Run); st != runapp.StatusRunning {
					t.Fatalf("run %s, want running", st)
				}
				if q, _ := question(t, d, w, call); concluded(t, d, q).Kind != inboxdomain.OutcomeSuperseded {
					t.Fatalf("question %+v, want superseded", concluded(t, d, q))
				}
				var now []inboxdomain.Item
				for _, it := range turns(t, d, w.Branch) {
					if it.Key() == "k-now" {
						now = append(now, it)
					}
				}
				want := 0
				if withMessage {
					want = 1
				}
				if len(now) != want || want == 1 && (now[0].Mode() != inboxdomain.SendNow || now[0].Content().Text != "stop and do this") {
					t.Fatalf("send-now turns %+v, want %d", now, want)
				}
				if after := itemOf(t, d, in).WaitGen; after != before+1 {
					t.Fatalf("WaitGen %d -> %d, want one wake", before, after)
				}
			})
		})
	}
}

// Send-now on a parent moves its foreground delegation to the background:
// the child's execution turns Background and the parent's item wakes. A
// second send-now finds nothing left in the foreground: it only queues its
// message and wakes nothing.
func TestReleaseBackgroundsDelegation(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, in, child := delegated(t, d)
		before := itemOf(t, d, in).WaitGen
		if err := runapp.Release(d.Stores, ctx, sendNowPlan(t, d, w.Ref.Run, w.Branch, "k-1", "first")); err != nil {
			t.Fatal(err)
		}
		if e := execution(t, d, child.Exec()); e.Delivery() != execdomain.Background {
			t.Fatalf("child delivery %s, want background", e.Delivery())
		}
		if after := itemOf(t, d, in).WaitGen; after != before+1 {
			t.Fatalf("WaitGen %d -> %d, want one wake", before, after)
		}
		if err := runapp.Release(d.Stores, ctx, sendNowPlan(t, d, w.Ref.Run, w.Branch, "k-2", "second")); err != nil {
			t.Fatal(err)
		}
		var queued int
		for _, it := range turns(t, d, w.Branch) {
			if it.Key() == "k-2" {
				queued++
			}
		}
		if queued != 1 {
			t.Fatalf("second send-now queued %d turns, want 1", queued)
		}
		if after := itemOf(t, d, in).WaitGen; after != before+1 {
			t.Fatalf("second send-now woke the item: WaitGen %d", after)
		}
	})
}

// Send-now on a run that ended after it was read only queues the message:
// the ended run's end has woken its branch, whose wake delivers it.
func TestReleaseOnEndedRunQueuesOnly(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, in := claimed(t, d, "1", time.Minute)
		p := sendNowPlan(t, d, w.Ref.Run, w.Branch, "k-late", "late")
		if err := d.Stores.EndRun(ctx, endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		if err := runapp.Release(d.Stores, ctx, p); err != nil {
			t.Fatal(err)
		}
		var queued int
		for _, it := range turns(t, d, w.Branch) {
			if it.Key() == "k-late" && it.Mode() == inboxdomain.SendNow {
				queued++
			}
		}
		if queued != 1 {
			t.Fatalf("queued %d send-now turns, want 1", queued)
		}
	})
}
