package app_test

import (
	"slices"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// However a run ends over calls it left open, its end closes each with one
// result, so the history folds for the next run: no call stays open under
// the next turn, which the fold refuses (ErrMalformedHistory) and an
// attempt could not start from. A branch is never stuck on a fold error.
func TestEndedRunLeavesAHistoryTheNextRunFolds(t *testing.T) {
	t.Parallel()
	outcomes := map[string]execdomain.Outcome{
		"completed": rundomain.Completed(),
		"failed":    rundomain.Failed(runevent.FailureInternal),
		"stopped":   rundomain.Stopped(),
		"timed out": rundomain.TimedOut(),
	}
	for name, outcome := range outcomes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				w, in := claimed(t, r.fx, "1", time.Minute)
				rs := adopted(t, r.fx, &w, 2)
				open := []string{loopdomain.CallID(rs[0].Key), loopdomain.CallID(rs[1].Key)}
				if err := r.Stores.EndRun(ctx, endPlan(t, r.fx, w.Ref.Run, in.Lease, outcome)); err != nil {
					t.Fatal(err)
				}
				var results []string
				for _, e := range entries(t, r.fx, w.Branch, w.Expected) {
					if n, ok := e.(wire.Node); ok && n.Role == wire.RoleTool {
						for _, p := range n.Parts {
							if res, ok := p.(wire.ToolResult); ok {
								results = append(results, res.CallID)
							}
						}
					}
				}
				slices.Sort(results)
				if !slices.Equal(results, open) {
					t.Fatalf("the end closed %v, want one result for each of %v", results, open)
				}
				next := r.send(t, w.Branch, "next")
				v, err := loopdomain.Fold(next.Run, entries(t, r.fx, w.Branch, 0))
				if err != nil || len(v.Open) != 0 || v.LastRole != wire.RoleUser || v.LastRun != next.Run {
					t.Fatalf("fold for the next run: %+v, %v", v, err)
				}
			})
		})
	}
}
