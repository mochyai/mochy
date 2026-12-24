package app_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/tool"
)

func followPark(t *testing.T, r *rig, parent loopapp.Write, child rundomain.Record, background bool) loopapp.DriveResult {
	t.Helper()
	p := parkOn(t, parent.Ref.Run, "follow", runapp.DelegationIntent{Task: "additional requirement", Session: child.Branch, Background: background})
	p.Outcome.Delegations[0].Exec = kernel.DeriveExecID(string(parent.Ref.Run), kernel.Pos{Round: 2})
	r.drive = func(loopapp.DriveInput) (loopapp.DriveResult, error) { return p, nil }
	return p
}

func wantQueuedFollow(t *testing.T, r *rig, p loopapp.DriveResult) {
	t.Helper()
	id := p.Outcome.Delegations[0].Exec
	e := execution(t, r.fx, id)
	if e == nil || e.Kind() != execdomain.KindTool || !e.IsEnded() || e.Outcome().Status != execdomain.Completed {
		t.Fatalf("receipt execution: %+v", e)
	}
	s, exists, err := (loopapp.Settlements{Exec: r.Exec}).ReadResult(t.Context(), id, tool.DeferDelegation)
	if err != nil || !exists || s.IsError || s.Kind != ldomain.SettleDelegation || len(s.Display) != 0 || !strings.Contains(s.Payload, "status: queued\n") {
		t.Fatalf("receipt: %+v exists=%v %v", s, exists, err)
	}
}

// Reproduce a child that stopped, woke for background work, and then
// received another Agent prompt while that independent wake was running.
func TestSubagentFollowUpDuringWake(t *testing.T) {
	t.Parallel()
	for _, background := range []bool{false, true} {
		for _, consume := range []bool{false, true} {
			t.Run(fmt.Sprintf("background=%t/nextBoundary=%t", background, consume), func(t *testing.T) {
				t.Parallel()
				rigs(t, func(t *testing.T, r *rig) {
					parent := answered(t, r.fx, "parent")
					child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child"})
					finishSubagentRun(t, r, child, "first")
					wake := wakeSubagent(t, r, child.Branch, "tool-done")
					in := claim(t, r.fx, wake.ID, time.Minute)
					w := runWrite(t, r.fx, wake.ID, in.Lease)
					open(t, r.fx, w)
					p := followPark(t, r, parent, child, background)
					before := r.runCount(t)
					for range 2 {
						r.attempt(t, runapp.Attempt{Run: parent.Ref.Run, Lease: parent.Ref.Lease})
					}
					wantQueuedFollow(t, r, p)
					if r.runCount(t) != before || r.pendingTurns(t, child.Branch) != 1 || len(notices(t, r.fx, parent.Branch)) != 0 {
						t.Fatal("follow-up duplicated input, started a concurrent run, or sent a result notice")
					}
					if consume {
						items := pending(t, r.fx, child.Branch, inboxdomain.RoundBoundary)
						if _, err := writes(r.fx).ClaimInputs(t.Context(), w, ldomain.ClaimPlan{Items: items}, nil, nil); err != nil {
							t.Fatal(err)
						}
					}
					if err := r.Stores.EndRun(t.Context(), endPlan(t, r.fx, wake.ID, in.Lease, rundomain.Completed())); err != nil {
						t.Fatal(err)
					}
					if err := r.wakes().WakeOnFacts(t.Context(), runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: child.Branch}, "follow-wake"); err != nil {
						t.Fatal(err)
					}
					if !consume {
						next, err := r.Runs.Active(t.Context(), child.Branch)
						if err != nil || next == nil || next.ID == wake.ID {
							t.Fatalf("queued input did not resume: %+v %v", next, err)
						}
						finishSubagentRun(t, r, *next, "follow-answer")
					}
					count := 0
					for _, text := range userTexts(t, r.fx, child.Branch) {
						if text == "additional requirement" {
							count++
						}
					}
					wantReports := 1
					if !consume {
						wantReports++
					}
					if count != 1 || r.pendingTurns(t, child.Branch) != 0 || len(notices(t, r.fx, parent.Branch)) != wantReports {
						t.Fatalf("input copies=%d, pending=%d, reports=%d", count, r.pendingTurns(t, child.Branch), len(notices(t, r.fx, parent.Branch)))
					}
				})
			})
		}
	}
}

func TestSubagentFollowUpRacesWake(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	procs := pgProcesses(t, 2, &redos)
	r, peer := procs[0], procs[1]
	for i := range 20 {
		parent := answered(t, r.fx, fmt.Sprintf("parent-%d", i))
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child"})
		finishSubagentRun(t, r, child, fmt.Sprintf("first-%d", i))
		r.notice(t, child.Branch, fmt.Sprintf("tool-%d", i))
		p := followPark(t, r, parent, child, true)
		start := make(chan struct{})
		var wg sync.WaitGroup
		var followErr, wakeErr error
		wg.Go(func() {
			<-start
			_, followErr = runapp.NewAttempts(r.attemptDeps()).RunAttempt(t.Context(), runapp.Attempt{Run: parent.Ref.Run, Owner: owner, Lease: parent.Ref.Lease})
		})
		wg.Go(func() {
			<-start
			wakeErr = peer.wakes().WakeOnFacts(t.Context(), runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: child.Branch}, fmt.Sprintf("wake-%d", i))
		})
		close(start)
		wg.Wait()
		if followErr != nil || wakeErr != nil {
			t.Fatalf("follow=%v wake=%v", followErr, wakeErr)
		}
		active, err := r.Runs.Active(t.Context(), child.Branch)
		if err != nil || active == nil {
			t.Fatalf("active: %+v %v", active, err)
		}
		copies := r.pendingTurns(t, child.Branch)
		for _, text := range userTexts(t, r.fx, child.Branch) {
			if text == "additional requirement" {
				copies++
			}
		}
		if copies != 1 {
			t.Fatalf("follow-up copies=%d", copies)
		}
		if active.Kind == rundomain.KindWake {
			wantQueuedFollow(t, r, p)
		} else if active.Exec() != p.Outcome.Delegations[0].Exec {
			t.Fatalf("unexpected run: %+v", active)
		}
	}
	if redos.Counts().Deadlock != 0 {
		t.Fatalf("deadlocks: %+v", redos.Counts())
	}
}

func TestSubagentFollowUpRacesEnd(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	procs := pgProcesses(t, 2, &redos)
	r, peer := procs[0], procs[1]
	for i := range 20 {
		parent := answered(t, r.fx, fmt.Sprintf("end-parent-%d", i))
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child", Background: true})
		in := claim(t, peer.fx, child.ID, time.Minute)
		w := runWrite(t, peer.fx, child.ID, in.Lease)
		open(t, peer.fx, w)
		end := endPlan(t, peer.fx, child.ID, in.Lease, rundomain.Completed())
		p := followPark(t, r, parent, child, true)
		start := make(chan struct{})
		var wg sync.WaitGroup
		var followErr, endErr error
		wg.Go(func() {
			<-start
			_, followErr = runapp.NewAttempts(r.attemptDeps()).RunAttempt(t.Context(), runapp.Attempt{Run: parent.Ref.Run, Owner: owner, Lease: parent.Ref.Lease})
		})
		wg.Go(func() { <-start; endErr = peer.Stores.EndRun(t.Context(), end) })
		close(start)
		wg.Wait()
		if followErr != nil || endErr != nil {
			t.Fatalf("follow=%v end=%v", followErr, endErr)
		}
		if err := r.wakes().WakeOnFacts(t.Context(), runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: child.Branch}, fmt.Sprintf("end-wake-%d", i)); err != nil {
			t.Fatal(err)
		}
		active, err := r.Runs.Active(t.Context(), child.Branch)
		if err != nil || active == nil || active.ID == child.ID {
			t.Fatalf("follow-up run: %+v %v", active, err)
		}
		if active.Kind == rundomain.KindWake {
			wantQueuedFollow(t, r, p)
		}
		copies := 0
		for _, text := range userTexts(t, r.fx, child.Branch) {
			if text == "additional requirement" {
				copies++
			}
		}
		finishSubagentRun(t, r, *active, fmt.Sprintf("end-follow-%d", i))
		if copies != 1 || r.pendingTurns(t, child.Branch) != 0 || len(notices(t, r.fx, parent.Branch)) != 2 {
			t.Fatalf("input copies=%d, pending=%d, reports=%d", copies, r.pendingTurns(t, child.Branch), len(notices(t, r.fx, parent.Branch)))
		}
	}
	if redos.Counts().Deadlock != 0 {
		t.Fatalf("deadlocks: %+v", redos.Counts())
	}
}
