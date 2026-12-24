package app_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var errUnknownCommit = fmt.Errorf("%w: connection lost at COMMIT", store.ErrCommitUnknown)

// woken reports a live run.wake of branch b.
func (f *fx) woken(b kernel.BranchID) bool {
	key := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}.DedupeKey()
	_, _, err := f.work.Get(f.ctx(), workapp.RefKey(runapp.KindWake, workdomain.DedupeKey(key)))
	return err == nil
}

// monitorNotice is the monitor content of an inbox item.
func monitorNotice(it inboxdomain.Item) inboxdomain.MonitorNotice {
	return *it.Content().Notice.Monitor
}

func TestFireWithoutACommandDeliversEachBeat(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		m := f.create(f.in("c1", every(everyTenMin, "")))
		before := f.version(tree)
		next := start.Add(20 * time.Minute)
		wantOutcome(t, f.fireAt(m.ID), workdomain.OutcomeSucceeded, &next)
		n := f.notices(branch)
		if len(n) != 1 {
			t.Fatalf("%d notices, want the beat's one", len(n))
		}
		got := monitorNotice(n[0])
		if n[0].Key() != inboxdomain.IdempotencyKey(domain.TickKey(m.ID, m.NextAt)) || got.Status != inboxdomain.MonitorFired ||
			got.Fire != 1 || got.Exit != nil || got.Prompt != "look at it" || got.ID != string(m.ID) {
			t.Fatalf("notice %q %+v", n[0].Key(), got)
		}
		if !f.woken(branch) {
			t.Fatal("the notice did not wake its branch")
		}
		r := f.row(m.ID)
		if r.Fires != 1 || !r.NextAt.Equal(next) || !r.LastFiredAt.Equal(m.NextAt) || !r.LastTickAt.IsZero() {
			t.Fatalf("row after the beat %+v", r)
		}
		if f.version(tree) == before {
			t.Fatal("a delivery did not move the list version")
		}
		if f.targets.opens != 0 || len(f.world.calls()) != 0 {
			t.Fatal("a monitor without a command touched its world")
		}
		f.to(start.Add(45 * time.Minute))
		late := start.Add(50 * time.Minute)
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, &late)
		if n := f.notices(branch); len(n) != 2 || monitorNotice(n[1]).Fire != 2 {
			t.Fatalf("missed beats did not collapse into one: %d notices", len(n))
		}
	})
}

func TestFireBeforeItsTickWaitsForIt(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		m := f.create(f.in("c1", every(everyMinute, "check")))
		f.to(start.Add(10 * time.Second))
		err := f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
			return f.queue.WakeTx(ctx, tx, workapp.RefKey(domain.KindFire, workdomain.DedupeKey(domain.WorkKey(m.ID))), f.clock.Now())
		})
		if err != nil {
			t.Fatal(err)
		}
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, &m.NextAt)
		if len(f.world.calls()) != 0 || f.row(m.ID).LastCheckedAt != (time.Time{}) {
			t.Fatal("an early claim ran the tick")
		}
	})
}

func TestFireCheckVerdicts(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		m := f.create(f.in("c1", every(everyMinute, "check")))
		at := func(k int) time.Time { return start.Add(time.Duration(k) * time.Minute) }
		before := f.version(tree)
		f.world.script("check", run{out: " \n\t"})
		wantOutcome(t, f.fireAt(m.ID), workdomain.OutcomeSucceeded, ptr(at(2)))
		if r := f.row(m.ID); len(f.notices(branch)) != 0 || !r.LastCheckedAt.Equal(at(1)) || !r.LastTickAt.Equal(at(1)) {
			t.Fatalf("a blank check: row %+v", r)
		}
		if f.version(tree) != before {
			t.Fatal("a quiet tick moved the list version")
		}
		f.world.script("check", run{out: "build failed\n"})
		f.fireAt(m.ID)
		want := []string{"start " + string(tick(m, at(1))), "release " + string(tick(m, at(1))),
			"release " + string(tick(m, at(1))), "start " + string(tick(m, at(2))), "release " + string(tick(m, at(2)))}
		if got := f.world.calls(); !slices.Equal(got, want) {
			t.Fatalf("calls %v, want each tick's record released after its commit and again before the next start", got)
		}
		n := f.notices(branch)
		if len(n) != 1 || monitorNotice(n[0]).Exit == nil || *monitorNotice(n[0]).Exit != 0 ||
			!strings.Contains(monitorNotice(n[0]).Output, "build failed") {
			t.Fatalf("an event: %d notices", len(n))
		}
		f.fireAt(m.ID)
		if n := f.notices(branch); len(n) != 1 {
			t.Fatalf("the same output again delivered: %d notices", len(n))
		}
		f.world.script("check", run{})
		f.fireAt(m.ID)
		f.world.script("check", run{out: "build failed\n", code: 3})
		f.fireAt(m.ID)
		n = f.notices(branch)
		if len(n) != 2 || *monitorNotice(n[1]).Exit != 3 || monitorNotice(n[1]).Fire != 2 {
			t.Fatalf("output after a quiet tick is new again: %d notices", len(n))
		}
		if f.world.records() != 0 {
			t.Fatalf("%d records kept after their ticks", f.world.records())
		}
	})
}

func TestFireEndsACheckThatKeepsFailing(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("missing", run{code: 127})
		m := f.create(f.in("c1", every(everyMinute, "missing")))
		before := f.version(tree)
		f.fireAt(m.ID)
		f.fireAt(m.ID)
		if r := f.row(m.ID); r.CheckErrors != 2 || !strings.Contains(r.LastError, "exit code 127") || f.version(tree) == before {
			t.Fatalf("errors %d %q", r.CheckErrors, r.LastError)
		}
		f.world.script("missing", run{})
		f.fireAt(m.ID)
		if r := f.row(m.ID); r.CheckErrors != 0 || r.LastError != "" {
			t.Fatalf("a good check kept errors %d %q", r.CheckErrors, r.LastError)
		}
		f.world.script("missing", run{code: 127})
		for i := 1; i < domain.MaxConsecutiveErrors; i++ {
			f.fireAt(m.ID)
			if r := f.row(m.ID); r.CheckErrors != i || !r.Active() {
				t.Fatalf("error %d: row %+v", i, r)
			}
		}
		now := f.row(m.ID).NextAt
		wantOutcome(t, f.fireAt(m.ID), workdomain.OutcomeSucceeded, &now)
		r := f.row(m.ID)
		if r.EndReason != domain.EndCheckFailing {
			t.Fatalf("ended %q", r.EndReason)
		}
		n := f.notices(branch)
		if len(n) != 1 || monitorNotice(n[0]).Status != inboxdomain.MonitorCheckFailing || !strings.Contains(monitorNotice(n[0]).Error, "127") {
			t.Fatalf("%d notices, want one status notice", len(n))
		}
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, nil)
		f.noLiveItem(m.ID)
	})
}

func TestScheduledCheckPausesWhileSandboxLocked(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		m := f.create(f.in("c1", once(start.Add(time.Minute), "check")))
		f.targets.fail(envapp.ErrSandboxLocked)
		for range 6 {
			f.fireAt(m.ID)
			if r := f.row(m.ID); !r.Active() || r.CheckErrors != 0 {
				t.Fatalf("locked: %+v", r)
			}
		}
		f.world.script("check", run{out: "news\n"})
		f.targets.fail(nil)
		f.fireAt(m.ID)
		if r := f.row(m.ID); r.Active() || r.Fires != 1 {
			t.Fatalf("unlocked: %+v", r)
		}
	})
}

func TestFireOnceWhileOfflineRetriesUntilItExpires(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.targets.fail(errOffline)
		req := once(start.Add(time.Minute), "check")
		req.ExpiresInMS = ptr(int64(4 * time.Minute / time.Millisecond))
		m := f.create(f.in("c1", req))
		for k := 1; k < 4; k++ {
			retry := start.Add(time.Duration(k+1) * time.Minute)
			wantOutcome(t, f.fireAt(m.ID), workdomain.OutcomeSucceeded, &retry)
			if r := f.row(m.ID); !r.Active() || r.CheckErrors != 0 {
				t.Fatalf("an offline machine is not an error: %+v", r)
			}
		}
		f.fireAt(m.ID)
		if r := f.row(m.ID); r.EndReason != domain.EndExpired || len(f.notices(branch)) != 0 {
			t.Fatalf("ended %q with %d notices, want expired and none", r.EndReason, len(f.notices(branch)))
		}
	})
}

func TestFireEndsWhenTheWorldIsGone(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		m := f.create(f.in("c1", every(everyMinute, "check")))
		f.targets.fail(envapp.ErrTargetGone)
		f.fireAt(m.ID)
		if r := f.row(m.ID); r.EndReason != domain.EndEnvironmentGone {
			t.Fatalf("ended %q", r.EndReason)
		}
		n := f.notices(branch)
		if len(n) != 1 || monitorNotice(n[0]).Status != inboxdomain.MonitorEnvironmentGone || monitorNotice(n[0]).Error != "" {
			t.Fatalf("%d notices", len(n))
		}
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, nil)
		f.noLiveItem(m.ID)
	})
}

func TestFireOnADeletedBranchEndsWithoutChecking(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.subAgent("t2", "b2")
		own := f.create(f.in("c1", every(everyMinute, "check")))
		in := f.in("s1", every(everyMinute, "check"))
		in.Branch, in.Tree = "b2", "t2"
		sub := f.create(in)
		f.deleteBranch(branch)
		f.to(own.NextAt)
		f.drain()
		for _, id := range []domain.ID{own.ID, sub.ID} {
			if r := f.row(id); r.EndReason != domain.EndBranchDeleted || r.Fires != 0 {
				t.Fatalf("%s ended %q", id, r.EndReason)
			}
		}
		for _, c := range f.world.calls() {
			if strings.HasPrefix(c, "start ") {
				t.Fatalf("a deleted branch's check ran: %v", f.world.calls())
			}
		}
	})
}

func TestFireRootDeletedDuringTheCheckEndsAtCommit(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.subAgent("t2", "b2")
		f.world.script("slow", run{hang: true})
		in := f.in("s1", every(everyMinute, "slow"))
		in.Branch, in.Tree = "b2", "t2"
		m := f.create(in)
		f.to(m.NextAt)
		key := tick(m, m.NextAt)
		out := make(chan workdomain.Outcome, 1)
		claimed, _ := f.claim()
		go func() { out <- f.attempt(f.ctx(), claimed) }()
		f.world.waitRead(t, key)
		f.deleteBranch(branch)
		f.world.finish(t, key, "news\n", 0)
		<-out
		r := f.row(m.ID)
		if r.EndReason != domain.EndBranchDeleted || r.Fires != 0 || !r.LastTickAt.Equal(m.NextAt) {
			t.Fatalf("row %+v", r)
		}
		if n := f.notices("b2"); len(n) != 0 {
			t.Fatalf("%d notices delivered into a deleted conversation", len(n))
		}
		if f.world.has(key) {
			t.Fatal("the started check was not released")
		}
	})
}

func TestFireRetryAfterAFailedCommitDeliversOnce(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("check", run{out: "news\n"})
		m := f.create(f.in("c1", every(everyMinute, "check")))
		key := tick(m, m.NextAt)
		failed := false
		f.notify.set(func(context.Context) error {
			if failed {
				return nil
			}
			failed = true
			return errTestFailed
		})
		out := f.fireAt(m.ID)
		if out.Kind != workdomain.OutcomeFailed || !out.Retryable {
			t.Fatalf("a failed commit: %+v", out)
		}
		if r := f.row(m.ID); r.Fires != 0 || !r.NextAt.Equal(m.NextAt) || len(f.notices(branch)) != 0 {
			t.Fatalf("a rolled-back tick left %+v", r)
		}
		if !f.world.has(key) {
			t.Fatal("the retry's record was released before the tick committed")
		}
		f.to(f.item(m.ID).Due())
		next := m.NextAt.Add(time.Minute)
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, &next)
		n := f.notices(branch)
		if len(n) != 1 || n[0].Key() != inboxdomain.IdempotencyKey(domain.TickKey(m.ID, m.NextAt)) || f.row(m.ID).Fires != 1 {
			t.Fatalf("%d notices after the retry", len(n))
		}
		if f.world.started(key) != 1 || f.world.has(key) {
			t.Fatalf("the retry ran the check %d times", f.world.started(key))
		}
	})
}

func TestFireCommitUnknownCommitsTheTickOnce(t *testing.T) {
	cf := &storetest.CommitFault{}
	both(t, func(t *testing.T, f *fx) {
		f.world.script("check", run{out: "news\n"})
		m := f.create(f.in("c1", every(everyMinute, "check")))
		f.to(m.NextAt)
		before := cf.Failed()
		// The tick's reads take read snapshots, which are not write
		// COMMITs; its commit is the first.
		f.fireOn(cf.Once(f.ctx(), errUnknownCommit, true, nil))
		if cf.Failed() == before {
			t.Fatal("the tick never reached its commit")
		}
		next := m.NextAt.Add(time.Minute)
		r := f.row(m.ID)
		if n := f.notices(branch); len(n) != 1 || r.Fires != 1 || !r.NextAt.Equal(next) {
			t.Fatalf("%d notices, fires %d, next %v", len(n), r.Fires, r.NextAt)
		}
		if it := f.item(m.ID); !it.Due().Equal(next) {
			t.Fatalf("item due %v, want %v", it.Due(), next)
		}
	}, matrix.Fault(cf))
}

func TestFireCommitUnknownOnAnErrorTickCountsItOnce(t *testing.T) {
	cf := &storetest.CommitFault{}
	both(t, func(t *testing.T, f *fx) {
		f.world.script("missing", run{code: 127})
		m := f.create(f.in("c1", every(everyMinute, "missing")))
		before := f.version(tree)
		f.to(m.NextAt)
		failed := cf.Failed()
		f.fireOn(cf.Once(f.ctx(), errUnknownCommit, true, nil))
		if cf.Failed() == failed {
			t.Fatal("the tick never reached its commit")
		}
		next := m.NextAt.Add(time.Minute)
		r := f.row(m.ID)
		if r.CheckErrors != 1 || !strings.Contains(r.LastError, "127") || !r.NextAt.Equal(next) || r.Fires != 0 || !r.Active() {
			t.Fatalf("row after an error tick whose commit answer was lost: %+v", r)
		}
		if n := f.notices(branch); len(n) != 0 {
			t.Fatalf("an error tick left %d notices", len(n))
		}
		if it := f.item(m.ID); !it.Due().Equal(next) {
			t.Fatalf("item due %v, want %v", it.Due(), next)
		}
		if f.version(tree) == before {
			t.Fatal("the recorded error did not move the list version")
		}
	}, matrix.Fault(cf))
}

func TestFireLeaseLostAtCommitLeavesTheRecordToTheTakeover(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("check", run{out: "news\n"})
		m := f.create(f.in("c1", every(everyMinute, "check")))
		key := tick(m, m.NextAt)
		f.to(m.NextAt)
		in, _ := f.claim()
		// The item was taken from this attempt before its commit.
		err := f.db.InTx(f.ctx(), func(_ context.Context, tx store.Tx) error { return f.db.Leases().Release(tx, in.Lease) })
		if err != nil {
			t.Fatal(err)
		}
		wantOutcome(t, f.attempt(f.ctx(), in), workdomain.OutcomeYielded, nil)
		if slices.Contains(f.world.calls(), "release "+string(key)) || !f.world.has(key) {
			t.Fatalf("an attempt that lost its lease released the tick: %v", f.world.calls())
		}
		if r := f.row(m.ID); r.Fires != 0 || !r.NextAt.Equal(m.NextAt) {
			t.Fatalf("a commit under a lost lease wrote %+v", r)
		}
		next := m.NextAt.Add(time.Minute)
		wantOutcome(t, f.attempt(f.ctx(), f.takeOver()), workdomain.OutcomeSucceeded, &next)
		if f.world.started(key) != 1 || f.world.has(key) || !slices.Contains(f.world.calls(), "release "+string(key)) {
			t.Fatalf("the takeover ran the check %d times, calls %v", f.world.started(key), f.world.calls())
		}
		if n := f.notices(branch); len(n) != 1 {
			t.Fatalf("%d notices after the takeover", len(n))
		}
	})
}

func TestFireTheTickAtTheExpiryIsTheLast(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		req := every(everyTenMin, "")
		req.ExpiresInMS = ptr(int64(25 * time.Minute / time.Millisecond))
		m := f.create(f.in("c1", req))
		wantOutcome(t, f.fireAt(m.ID), workdomain.OutcomeSucceeded, ptr(start.Add(20*time.Minute)))
		wantOutcome(t, f.fireAt(m.ID), workdomain.OutcomeSucceeded, ptr(start.Add(25*time.Minute)))
		f.fireAt(m.ID)
		if r := f.row(m.ID); r.EndReason != domain.EndExpired || r.Fires != 3 || len(f.notices(branch)) != 3 {
			t.Fatalf("ended %q after %d fires", r.EndReason, r.Fires)
		}
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, nil)
		f.noLiveItem(m.ID)
	})
}

func TestFireOnceIsDone(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		m := f.create(f.in("c1", once(start.Add(time.Minute), "")))
		f.fireAt(m.ID)
		r := f.row(m.ID)
		if r.EndReason != domain.EndDone || r.Fires != 1 || len(f.notices(branch)) != 1 {
			t.Fatalf("ended %q after %d fires", r.EndReason, r.Fires)
		}
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, nil)
		f.noLiveItem(m.ID)
	})
}

// A status notice is delivered by the same rule as a fired one: a user's
// conversation deleted after the tick's check, before its commit, ends the
// sub-agent's monitor branch_deleted, with no notice and no wake.
func TestFireRootDeletedBeforeAStatusNoticeEndsAtCommit(t *testing.T) {
	for name, end := range map[string]func(f *fx, m domain.Monitor){
		"the last check error": func(f *fx, m domain.Monitor) {
			for range domain.MaxConsecutiveErrors - 1 {
				f.fireAt(m.ID)
			}
			if r := f.row(m.ID); r.CheckErrors != domain.MaxConsecutiveErrors-1 || !r.Active() {
				f.t.Fatalf("before the last error: %+v", r)
			}
		},
		"a world that is gone": func(f *fx, _ domain.Monitor) { f.targets.fail(envapp.ErrTargetGone) },
	} {
		t.Run(name, func(t *testing.T) {
			both(t, func(t *testing.T, f *fx) {
				f.subAgent("t2", "b2")
				f.world.script("missing", run{code: 127})
				in := f.in("s1", every(everyMinute, "missing"))
				in.Branch, in.Tree = "b2", "t2"
				m := f.create(in)
				end(f, m)
				var once sync.Once
				f.targets.onOpen(func() { once.Do(func() { f.deleteBranch(branch) }) })
				f.fireAt(m.ID)
				if r := f.row(m.ID); r.EndReason != domain.EndBranchDeleted {
					t.Fatalf("ended %q, want branch_deleted", r.EndReason)
				}
				if n := f.notices("b2"); len(n) != 0 || f.woken("b2") {
					t.Fatalf("%d notices on the sub-agent, woken %v", len(n), f.woken("b2"))
				}
			})
		})
	}
}

// Fire sets Recorded on outcomes whose work item it already ended with EndTx
// (commit on both the normal and stale-CAS paths, and markClosed), and leaves
// Recorded false when it returns early without EndTx.
func TestFireRecordedFlag(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		m := f.create(f.in("c1", once(start.Add(time.Minute), "")))
		// Early claim before NextAt returns without EndTx.
		f.to(start.Add(10 * time.Second))
		err := f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
			return f.queue.WakeTx(ctx, tx, workapp.RefKey(domain.KindFire, workdomain.DedupeKey(domain.WorkKey(m.ID))), f.clock.Now())
		})
		if err != nil {
			t.Fatal(err)
		}
		early := f.fire()
		if early.Kind != workdomain.OutcomeSucceeded || early.Recorded {
			t.Fatalf("early claim outcome = %+v, want Succeeded with Recorded=false", early)
		}

		// Normal commit ends the item with EndTx -> Recorded=true.
		committed := f.fireAt(m.ID)
		if committed.Kind != workdomain.OutcomeSucceeded || !committed.Recorded {
			t.Fatalf("commit outcome = %+v, want Succeeded with Recorded=true", committed)
		}

		// Close claim calls markClosed -> EndTx -> Recorded=true.
		closed := f.fire()
		if closed.Kind != workdomain.OutcomeSucceeded || closed.Next != nil || !closed.Recorded {
			t.Fatalf("markClosed outcome = %+v, want Succeeded with Next=nil Recorded=true", closed)
		}

		// Concurrent stop before commit hits the !moved branch -> EndTx -> Recorded=true.
		f.world.script("slow", run{hang: true})
		m2 := f.create(f.in("c2", every(everyMinute, "slow")))
		f.to(m2.NextAt)
		key := tick(m2, m2.NextAt)
		in, ok := f.claim()
		if !ok {
			t.Fatal("expected due item for m2")
		}
		ch := make(chan workdomain.Outcome, 1)
		go func() { ch <- f.attempt(f.ctx(), in) }()
		f.world.waitRead(t, key)
		if _, err := f.svc.Stop(f.ctx(), toolReach, m2.ID); err != nil {
			t.Fatal(err)
		}
		f.world.finish(t, key, "", 0)
		stale := <-ch
		if stale.Kind != workdomain.OutcomeSucceeded || !stale.Recorded {
			t.Fatalf("stale-CAS commit outcome = %+v, want Succeeded with Recorded=true", stale)
		}
	})
}
