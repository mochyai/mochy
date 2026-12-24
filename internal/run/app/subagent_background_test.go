package app_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/testkit"
)

func TestSubagentPriorToolCompletionRacesWakeEnd(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "parent")
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child", Background: true})
		in := claim(t, r.fx, child.ID, time.Minute)
		toolWrite, toolID, toolAttempt := awaitingRun(t, r.fx, runWrite(t, r.fx, child.ID, in.Lease))
		if err := r.Stores.EndRun(ctx, endPlan(t, r.fx, child.ID, in.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		wake := wakeSubagent(t, r, child.Branch, "another-input")
		next := claim(t, r.fx, wake.ID, time.Minute)
		end := endPlan(t, r.fx, wake.ID, next.Lease, rundomain.Completed())
		var completeErr, endErr error
		var wg sync.WaitGroup
		wg.Go(func() { completeErr = complete(r.fx, toolWrite, toolID, toolAttempt, "done", false) })
		wg.Go(func() { endErr = r.Stores.EndRun(ctx, end) })
		wg.Wait()
		if completeErr != nil || endErr != nil {
			t.Fatalf("complete=%v end=%v", completeErr, endErr)
		}
		ns := notices(t, r.fx, parent.Branch)
		if len(ns) != 2 || !strings.Contains(ns[1].Content().Text, "background_work_pending: true") {
			t.Fatalf("lost pending work at completion boundary: %+v", ns)
		}
		if len(notices(t, r.fx, child.Branch)) != 1 {
			t.Fatal("tool completion notice missing or duplicated")
		}
	})
}

func TestSubagentTaskStopLeavesEarlierBackgroundTool(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "parent")
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child"})
		in := claim(t, r.fx, child.ID, time.Minute)
		_, toolID, _ := awaitingRun(t, r.fx, runWrite(t, r.fx, child.ID, in.Lease))
		if err := r.Stores.EndRun(ctx, endPlan(t, r.fx, child.ID, in.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		wake := wakeSubagent(t, r, child.Branch, "another-input")
		next := claim(t, r.fx, wake.ID, time.Minute)
		stopped := make(chan error, 1)
		go func() { _, err := r.Exec.StopTask(ctx, p1, parent.Tree, wake.Exec()); stopped <- err }()
		testkit.Eventually(t, "current task stopping", time.Second, func() bool { return execution(t, r.fx, wake.Exec()).State() == execdomain.StateStopping })
		if err := r.Stores.EndRun(ctx, endPlan(t, r.fx, wake.ID, next.Lease, execdomain.Outcome{Status: execdomain.Cancelled})); err != nil {
			t.Fatal(err)
		}
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
		if execution(t, r.fx, toolID).IsEnded() {
			t.Fatal("stopping the current run killed earlier background work")
		}
		if ns := notices(t, r.fx, parent.Branch); len(ns) != 1 || !strings.Contains(ns[0].Content().Text, "status: cancelled") {
			t.Fatalf("cancel report: %+v", ns)
		}
	})
}
