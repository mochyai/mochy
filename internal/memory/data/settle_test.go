package data_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// settlePostRun runs a post-run item for t.
func settlePostRun(f *fx, t app.Task) workdomain.Outcome {
	f.t.Helper()
	payload, err := json.Marshal(t)
	must(f.t, "encode task", err)
	return f.svc.PostRun(f.ctx(), workapp.AttemptInput{Payload: payload})
}

// A rolling-upgrade KindPostRun item enqueues an idempotent KindRefresh only
// while memory is on and no reset came after the run (and sets durable
// FirstEnable backfill + KindMaintain when FirstEnable is true).
func TestSettlePostRunOnlyWithinItsEpoch(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceFx(t, db)
		b := fenceBranch("src")
		task := app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0, Branch: b, Run: fenceRun("fg"),
			Succeeded: true, FirstEnable: true}
		must(t, "reset", f.svc.Reset(f.ctx(), f.owner))
		if out := settlePostRun(f, task); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("stale post-run outcome = %+v", out)
		}
		if _, ok := f.claim(app.KindRefresh); ok {
			t.Fatal("a post-run item from before the reset enqueued KindRefresh")
		}

		task.Epoch = f.state().ResetEpoch
		f.enable(false)
		settlePostRun(f, task)
		if _, ok := f.claim(app.KindRefresh); ok {
			t.Fatal("a post-run item with memory off enqueued KindRefresh")
		}
		f.enable(true)
		if out := settlePostRun(f, task); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("post-run outcome = %+v", out)
		}
		if _, ok := f.claim(app.KindRefresh); !ok {
			t.Fatal("active post-run compat item did not enqueue KindRefresh")
		}
		if _, ok := f.claim(app.KindMaintain); !ok {
			t.Fatal("FirstEnable post-run compat item did not enqueue KindMaintain")
		}
	})
}

// With generate_memories off, a new session's cursor never becomes due.
func TestSettleGenerationOffLeavesNewSessionsUnextracted(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db, func(c *domain.Config) { c.GenerateMemories = false })
		f.enable(true)
		b := fenceBranch("src")
		fenceForeground(f, b)
		c, ok := fenceCursor(f, b)
		if !ok || !c.Closed || c.DueAt != nil {
			t.Fatalf("cursor = %+v (found %v), want closed and never due", c, ok)
		}
	})
}

// Completing a librarian run always clears the owner's maintenance slot: on
// success it advances the source cursor; on failure it leaves the cursor alone
// and records backoff.
func TestSettleClearsMaintenanceSlotOnSuccessAndFailure(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceConvFx(t, db)
		b := fenceBranch("src")
		fenceForeground(f, b)

		runOK := fenceRun("lib-ok")
		if !fenceAcquire(f, runOK, domain.ActiveTarget{Branch: b, ToSeq: 6}, 0) {
			t.Fatal("slot not acquired for succeeding run")
		}
		eOK := fenceLibrarian(f, runOK, true)
		f.seedHiddenBranch(eOK.Branch, readSessionLedgerNodes(b, 2, 6))
		must(t, "librarian end success", fenceEnd(f, eOK))
		if c, _ := fenceCursor(f, b); c.BranchUpToSeq != 6 {
			t.Fatalf("source cursor after success = %d, want 6", c.BranchUpToSeq)
		}
		if st := f.state(); st.ActiveRunID != "" {
			t.Fatalf("slot still held after success by %q", st.ActiveRunID)
		}
		if task := fenceCleanup(f, runOK); !task.Succeeded {
			t.Fatalf("cleanup task after success = %+v, want Succeeded=true", task)
		}

		runFail := fenceRun("lib-fail")
		if !fenceAcquire(f, runFail, domain.ActiveTarget{Branch: b, ToSeq: 9}, 0) {
			t.Fatal("slot not acquired for failing run")
		}
		must(t, "librarian end failure", fenceEnd(f, fenceLibrarian(f, runFail, false)))
		if c, _ := fenceCursor(f, b); c.BranchUpToSeq != 6 {
			t.Fatalf("source cursor after failure = %d, want unchanged 6", c.BranchUpToSeq)
		}
		if st := f.state(); st.ActiveRunID != "" || st.FailCount != 1 || st.BackoffUntil == nil {
			t.Fatalf("state after failure = %+v, want cleared slot and backoff", st)
		}
		if task := fenceCleanup(f, runFail); task.Succeeded {
			t.Fatalf("cleanup task after failure = %+v, want Succeeded=false", task)
		}
	})
}

// A pass that settles every due branch, with nothing left to read, schedules
// the next pass at the next branch's own due time, not a probe period later.
func TestSettleNextPassAtTheNextBranchDue(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceFx(t, db)
		fenceForeground(f, fenceBranch("a"))
		f.advance(domain.IdleDelay + time.Second)
		fenceForeground(f, fenceBranch("b"))
		if _, ok := f.run(app.KindMaintain); !ok {
			t.Fatal("no maintenance due for the first branch")
		}
		f.advance(domain.IdleDelay + time.Second)
		if _, ok := f.claim(app.KindMaintain); !ok {
			t.Fatal("the next pass is not due at the second branch's due time")
		}
	})
}
