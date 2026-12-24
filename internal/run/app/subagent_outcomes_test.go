package app_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/runevent"
)

func TestSubagentWakeReportsTerminalOutcomeOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, status string
		outcome      execdomain.Outcome
	}{
		{"failed", "error", rundomain.Failed(runevent.FailureUnavailable)},
		{"budget", "max_iterations", rundomain.Failed(runevent.FailureBudgetExhausted)},
		{"cancelled", "cancelled", execdomain.Outcome{Status: execdomain.Cancelled}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rigs(t, func(t *testing.T, r *rig) {
				parent := answered(t, r.fx, "parent")
				child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child"})
				finishSubagentRun(t, r, child, "first-answer")
				wake := wakeSubagent(t, r, child.Branch, "wake")
				in := claim(t, r.fx, wake.ID, time.Minute)
				w := runWrite(t, r.fx, wake.ID, in.Lease)
				open(t, r.fx, w)
				if tc.outcome.Status == execdomain.Cancelled {
					if _, err := r.Exec.Cancel(ctx, execapp.CancelCmd{Owner: owner, ID: wake.Exec(), Reason: execdomain.UserStop}); err != nil {
						t.Fatal(err)
					}
				}
				end := endPlan(t, r.fx, wake.ID, in.Lease, tc.outcome)
				// Concurrent retries share the same terminal write and report key.
				var wg sync.WaitGroup
				errs := make([]error, 2)
				for i := range errs {
					wg.Go(func() { errs[i] = r.Stores.EndRun(ctx, end) })
				}
				wg.Wait()
				for _, err := range errs {
					if err != nil {
						t.Fatal(err)
					}
				}
				ns := notices(t, r.fx, parent.Branch)
				if len(ns) != 1 || !strings.Contains(ns[0].Content().Text, "status: "+tc.status) {
					t.Fatalf("outcome notices: %+v", ns)
				}
			})
		})
	}
}
