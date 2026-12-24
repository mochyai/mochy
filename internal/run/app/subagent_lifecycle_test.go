package app_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
)

func finishSubagentRun(t *testing.T, r *rig, run rundomain.Record, node string) runapp.RunEndPlan {
	t.Helper()
	in := claim(t, r.fx, run.ID, time.Minute)
	w := runWrite(t, r.fx, run.ID, in.Lease)
	open(t, r.fx, w)
	if _, err := writes(r.fx).CommitRound(ctx, w, assistant(w, node)); err != nil {
		t.Fatal(err)
	}
	p := endPlan(t, r.fx, run.ID, in.Lease, rundomain.Completed())
	if err := r.Stores.EndRun(ctx, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func wakeSubagent(t *testing.T, r *rig, branch kernel.BranchID, key string) rundomain.Record {
	t.Helper()
	r.notice(t, branch, key)
	if err := r.wakes().WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: branch}, key); err != nil {
		t.Fatal(err)
	}
	last, err := r.Runs.Last(ctx, branch)
	if err != nil || last == nil {
		t.Fatalf("last: %+v %v", last, err)
	}
	if last.Kind != rundomain.KindWake || last.Lineage.Parent != nil || last.Lineage.Root != last.ID {
		t.Fatalf("wake attached to an ended execution: %+v", last)
	}
	return *last
}

func TestSubagentReportsEveryRunToOriginalParent(t *testing.T) {
	t.Parallel()
	for _, background := range []bool{false, true} {
		t.Run(fmt.Sprintf("background=%t", background), func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				parent := answered(t, r.fx, "parent")
				child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child", Background: background})
				// A queued completion is pending work even after the tool itself ended.
				r.notice(t, child.Branch, "queued-tool")
				finishSubagentRun(t, r, child, "first-answer")
				report := string(execution(t, r.fx, child.Exec()).Result().Inline)
				if !strings.Contains(report, "background_work_pending: true") {
					t.Fatalf("missing queued work: %s", report)
				}
				expected := 0
				if background {
					expected = 1
				} else {
					st, exists, err := (loopapp.Settlements{Exec: r.Exec}).ReadResult(ctx, child.Exec(), tool.DeferDelegation)
					if err != nil || !exists || st.Kind != ldomain.SettleDelegation || st.Payload != report {
						t.Fatalf("foreground result: %+v exists=%v %v", st, exists, err)
					}
				}
				if got := len(notices(t, r.fx, parent.Branch)); got != expected {
					t.Fatalf("initial notices %d want %d", got, expected)
				}
				for n := 1; n <= 2; n++ {
					wake := wakeSubagent(t, r, child.Branch, fmt.Sprintf("wake-%d", n))
					if got := len(notices(t, r.fx, parent.Branch)); got != expected {
						t.Fatalf("start notified parent: %d", got)
					}
					task, err := r.Exec.Task(ctx, p1, parent.Tree, wake.Exec())
					if err != nil || task.Session != child.Branch || task.Call != "" || task.Status != "running" || task.Tool != "Agent" {
						t.Fatalf("wake task: %+v %v", task, err)
					}
					if _, err := r.Exec.Task(ctx, p1, "another-tree", wake.Exec()); err == nil {
						t.Fatal("task leaked to another tree")
					}
					end := finishSubagentRun(t, r, wake, fmt.Sprintf("answer-%d", n))
					expected++
					ns := notices(t, r.fx, parent.Branch)
					if len(ns) != expected {
						t.Fatalf("reports %d want %d", len(ns), expected)
					}
					last := ns[len(ns)-1].Content().Text
					if !strings.Contains(last, "run_id: "+string(wake.ID)) || !strings.Contains(last, "session_id: "+string(child.Branch)) || !strings.Contains(last, "background_work_pending: false") {
						t.Fatalf("report: %s", last)
					}
					if err := r.Stores.EndRun(ctx, end); err != nil {
						t.Fatal(err)
					}
					if len(notices(t, r.fx, parent.Branch)) != expected {
						t.Fatal("replayed end duplicated notice")
					}
					if e := execution(t, r.fx, wake.Exec()); e.Route() != execdomain.ToNone {
						t.Fatalf("root delivery: %s", e.Route())
					}
				}
				check := runapp.NewDelegations(r.Runs, r.Stores.Conversation)
				if err := check.Check(ctx, owner, parent.Ref.Run, runapp.DelegationIntent{Task: "continue", Session: child.Branch}); err != nil {
					t.Fatalf("lost session after wake: %v", err)
				}
			})
		})
	}
}

func TestSubagentWakeKeepsForkAndDepth(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "parent")
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Fork", Fork: true, Background: true})
		finishSubagentRun(t, r, child, "first-answer")
		wake := wakeSubagent(t, r, child.Branch, "wake")
		check := runapp.NewDelegations(r.Runs, r.Stores.Conversation)
		if err := check.Check(ctx, owner, wake.ID, runapp.DelegationIntent{Task: "work", Title: "Fork", Fork: true}); err != runapp.ErrDelegateForkAgain {
			t.Fatalf("fork after wake: %v", err)
		}
		sp, err := runapp.Spawn(ctx, r.Runs, wake.ID, "new-call")
		if err != nil || sp.Depth != 2 || sp.RootTree != parent.Tree || sp.ParentBranch != child.Branch {
			t.Fatalf("spawn after wake: %+v %v", sp, err)
		}
	})
}

func TestSubagentDirectMessageKeepsOriginalParent(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "parent")
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child"})
		finishSubagentRun(t, r, child, "first-answer")
		out, err := r.admission().Send(ctx, p1, runapp.SendInput{Branch: child.Branch, Key: "direct", Message: text("more")})
		if err != nil {
			t.Fatal(err)
		}
		next := r.run(t, out.Run)
		if next.Lineage.Parent != nil {
			t.Fatal("direct message attached to old execution")
		}
		finishSubagentRun(t, r, next, "direct-answer")
		ns := notices(t, r.fx, parent.Branch)
		if len(ns) != 1 || !strings.Contains(ns[0].Content().Text, "ok direct-answer") {
			t.Fatalf("direct message reports: %+v", ns)
		}
		check := runapp.NewDelegations(r.Runs, r.Stores.Conversation)
		if err := check.Check(ctx, owner, parent.Ref.Run, runapp.DelegationIntent{Task: "follow", Session: child.Branch}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSubagentDeletedParentReceivesNoFurtherReport(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "parent")
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child", Background: true})
		finishSubagentRun(t, r, child, "first-answer")
		r.deleteBranch(t, parent.Branch)
		wake := wakeSubagent(t, r, child.Branch, "wake")
		finishSubagentRun(t, r, wake, "later-answer")
		if ns := notices(t, r.fx, parent.Branch); len(ns) != 0 {
			t.Fatalf("deleted parent got reports: %+v", ns)
		}
	})
}

func TestSubagentOtherParentBranchStillReportsToOriginal(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "parent")
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child"})
		finishSubagentRun(t, r, child, "first-answer")
		sibling, err := r.admission().Regenerate(ctx, p1, runapp.RegenerateInput{Branch: parent.Branch, Key: "sibling"})
		if err != nil {
			t.Fatal(err)
		}
		in := claim(t, r.fx, sibling.Run, time.Minute)
		w := runWrite(t, r.fx, sibling.Run, in.Lease)
		open(t, r.fx, w)
		res, err := writes(r.fx).CommitRound(ctx, w, assistant(w, "sibling-answer"))
		if err != nil {
			t.Fatal(err)
		}
		w.Expected = res.Head
		follow := runapp.DelegationIntent{Task: "more", Session: child.Branch}
		if err := runapp.NewDelegations(r.Runs, r.Stores.Conversation).Check(ctx, owner, sibling.Run, follow); err != nil {
			t.Fatal(err)
		}
		next := spawn(t, r, w, follow)
		finishSubagentRun(t, r, next, "follow-answer")
		if ns := notices(t, r.fx, parent.Branch); len(ns) != 1 || !strings.Contains(ns[0].Content().Text, "ok follow-answer") {
			t.Fatalf("original parent reports: %+v", ns)
		}
		if ns := notices(t, r.fx, sibling.Branch); len(ns) != 0 {
			t.Fatalf("foreground caller got duplicate report: %+v", ns)
		}
		st, exists, err := (loopapp.Settlements{Exec: r.Exec}).ReadResult(ctx, next.Exec(), tool.DeferDelegation)
		if err != nil || !exists || st.Kind != ldomain.SettleDelegation {
			t.Fatalf("caller result: %+v exists=%v %v", st, exists, err)
		}
	})
}

func TestSubagentContinueReportsToOriginalParent(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "parent")
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child"})
		failChild(t, r.fx, child)
		out, err := r.admission().ContinueWith(ctx, p1, runapp.ContinueInput{Branch: child.Branch, Key: "continue-child"})
		if err != nil {
			t.Fatal(err)
		}
		next := r.run(t, out.Run)
		finishSubagentRun(t, r, next, "continued-answer")
		ns := notices(t, r.fx, parent.Branch)
		if len(ns) != 1 || !strings.Contains(ns[0].Content().Text, "ok continued-answer") {
			t.Fatalf("continue report: %+v", ns)
		}
	})
}

func TestSubagentNestedWakeReportsThroughDirectParent(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "parent")
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "work", Title: "Child"})
		finishSubagentRun(t, r, child, "first-answer")
		wake := wakeSubagent(t, r, child.Branch, "child-wake")
		in := claim(t, r.fx, wake.ID, time.Minute)
		w := runWrite(t, r.fx, wake.ID, in.Lease)
		open(t, r.fx, w)
		res, err := writes(r.fx).CommitRound(ctx, w, assistant(w, "child-progress"))
		if err != nil {
			t.Fatal(err)
		}
		w.Expected = res.Head
		grandchild := spawn(t, r, w, runapp.DelegationIntent{Task: "nested work", Title: "Grandchild", Background: true})
		if err := r.Stores.EndRun(ctx, endPlan(t, r.fx, wake.ID, in.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		ns := notices(t, r.fx, parent.Branch)
		if len(ns) != 1 || !strings.Contains(ns[0].Content().Text, "background_work_pending: true") {
			t.Fatalf("ancestor progress: %+v", ns)
		}
		finishSubagentRun(t, r, grandchild, "grandchild-answer")
		if ns := notices(t, r.fx, child.Branch); len(ns) != 1 || !strings.Contains(ns[0].Content().Text, "ok grandchild-answer") {
			t.Fatalf("direct parent report: %+v", ns)
		}
		if len(notices(t, r.fx, parent.Branch)) != 1 {
			t.Fatal("grandchild bypassed its direct parent")
		}
		if err := r.wakes().WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: child.Branch}, "grandchild-completed"); err != nil {
			t.Fatal(err)
		}
		resumed, err := r.Runs.Last(ctx, child.Branch)
		if err != nil || resumed == nil {
			t.Fatalf("resumed child: %+v %v", resumed, err)
		}
		finishSubagentRun(t, r, *resumed, "child-summary")
		ns = notices(t, r.fx, parent.Branch)
		if len(ns) != 2 || !strings.Contains(ns[1].Content().Text, "ok child-summary") || !strings.Contains(ns[1].Content().Text, "background_work_pending: false") {
			t.Fatalf("ancestor final report: %+v", ns)
		}
	})
}
