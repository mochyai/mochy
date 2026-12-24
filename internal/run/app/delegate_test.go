package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
)

// delegationPark is the loop parked on one deferred delegation per call,
// each call the i-th of assistant node c, the run's i-th execution.
func delegationPark(t *testing.T, run kernel.RunID, calls ...kernel.NodeID) loop.DriveResult {
	t.Helper()
	intent, err := runapp.EncodeIntent(runapp.DelegationIntent{Task: "summarize", Title: "Summarize"})
	if err != nil {
		t.Fatal(err)
	}
	var o ldomain.AttemptOutcome
	for i, c := range calls {
		o.Delegations = append(o.Delegations, tool.Deferred{Kind: tool.DeferDelegation, Pos: tool.Pos{Path: string(c), Index: i},
			Exec: kernel.DeriveExecID(string(run), kernel.Pos{Round: 1, Index: i}), Intent: intent})
	}
	return loop.DriveResult{Kind: loop.Parked, Outcome: o}
}

// TestDelegateParkAndSettle: the park admits the call's child run under
// the call's own exec id, a foreground run execution under the parent's;
// a takeover that re-derives the same park replays it. The child's end
// fills its result slot and wakes the parent.
func TestDelegateParkAndSettle(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		w := answered(t, r.fx, "1")
		parent, lease := w.Ref.Run, w.Ref.Lease
		park := delegationPark(t, parent, "c1")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
		if res := r.attempt(t, runapp.Attempt{Run: parent, Lease: lease}); res.Kind != runapp.ResultWait {
			t.Fatalf("park result = %+v", res)
		}
		// A takeover that re-derives the same park admits nothing new.
		runs := r.runCount(t)
		if res := r.attempt(t, runapp.Attempt{Run: parent, Lease: lease}); res.Kind != runapp.ResultWait || r.runCount(t) != runs {
			t.Fatalf("redo: %+v, %d new runs", res, r.runCount(t)-runs)
		}
		childExec := park.Outcome.Delegations[0].Exec
		child := r.run(t, kernel.RunOf(childExec))
		if child.Kind != domain.KindDelegated || *child.Lineage.Parent != parent || child.Lineage.Root != parent ||
			child.Lineage.RootBranch != w.Branch || child.Exec() != childExec {
			t.Fatalf("child = %+v", child)
		}
		if e := execution(t, r.fx, childExec); e.Parent() != kernel.ExecOf(parent) || e.Delivery() != execdomain.Foreground ||
			e.Kind() != execdomain.KindRun {
			t.Fatalf("child exec = %+v", e.Snapshot())
		}
		if got := userTexts(t, r.fx, child.Branch); len(got) == 0 || r.pendingTurns(t, child.Branch) != 0 {
			t.Fatalf("child history users %q, inbox %d; want the task in history (D-r4-5)", got, r.pendingTurns(t, child.Branch))
		}
		gen := attemptItem(t, r.fx, parent).WaitGen
		r.drive = drivesDone
		if res := r.attempt(t, runapp.Attempt{Run: child.ID, Lease: r.lease(t, child.ID)}); res.Kind != runapp.ResultDone {
			t.Fatalf("child result = %+v", res)
		}
		e := execution(t, r.fx, childExec)
		woken := attemptItem(t, r.fx, parent).WaitGen > gen
		if !e.IsEnded() || !woken {
			t.Fatalf("child exec %+v; parent woken %t", e.Snapshot(), woken)
		}
		if res := r.attempt(t, runapp.Attempt{Run: parent, Lease: lease}); res.Kind != runapp.ResultDone {
			t.Fatalf("resumed parent = %+v", res)
		}
	})
}

func TestDelegateZombieParent(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		w := answered(t, r.fx, "1")
		park := delegationPark(t, w.Ref.Run, "c1")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) {
			steal(t, r.fx, w.Ref.Lease.Key, "") // taken over mid-drive
			return park, nil
		}
		res := r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Lease: w.Ref.Lease})
		_, err := r.Runs.Get(ctx, kernel.RunOf(park.Outcome.Delegations[0].Exec))
		if res.Kind != runapp.ResultLost || !errors.Is(err, domain.ErrRunNotFound) {
			t.Fatalf("zombie parent: %+v, child %v", res, err)
		}
	})
}

type staticConfigErr struct{ err error }

func (s staticConfigErr) Resolve(context.Context, kernel.OwnerID, kernel.BranchID, *runapp.AgentSelection) (domain.ConfigSnapshot, error) {
	return domain.ConfigSnapshot{}, s.err
}

func (s staticConfigErr) ResolveWithLast(context.Context, kernel.OwnerID, kernel.BranchID, *domain.Record) (domain.ConfigSnapshot, error) {
	return domain.ConfigSnapshot{}, s.err
}

// A refused sub-agent configuration or target records a failed foreground
// tool execution under the call's exec id and wakes the parent without
// failing the parent attempt; storage errors, lost leases and parent stops
// are never turned into tool results.
func TestRefusedSubagentSettlesAsToolError(t *testing.T) {
	t.Parallel()
	t.Run("missing preset settles as tool error and wakes parent", func(t *testing.T) {
		t.Parallel()
		oneRig(t, func(t *testing.T, r *rig) {
			w := answered(t, r.fx, "1")
			in := runapp.DelegationIntent{Task: "work", Title: "Work", Agent: &runapp.AgentSelection{PresetID: "missing"}}
			if err := runapp.NewDelegations(r.Runs, r.Stores.Conversation).Check(ctx, owner, w.Ref.Run, in); err != nil {
				t.Fatal(err)
			}
			intent, err := runapp.EncodeIntent(in)
			if err != nil {
				t.Fatal(err)
			}
			park := delegationPark(t, w.Ref.Run, "c1")
			park.Outcome.Delegations[0].Intent = intent
			childExec := park.Outcome.Delegations[0].Exec
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
			deps := r.attemptDeps()
			deps.Config = staticConfigErr{agentdomain.ErrPresetNotFound}
			uc := runapp.NewAttempts(deps)

			before := attemptItem(t, r.fx, w.Ref.Run).WaitGen
			res, err := uc.RunAttempt(ctx, runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: w.Ref.Lease, WaitGen: int64(before)})
			if err != nil || res.Kind != runapp.ResultWait {
				t.Fatalf("park = %+v, %v", res, err)
			}
			if after := attemptItem(t, r.fx, w.Ref.Run).WaitGen; after <= before {
				t.Fatalf("parent WaitGen = %d, want woken past %d", after, before)
			}
			e := execution(t, r.fx, childExec)
			if e == nil || e.Kind() != execdomain.KindTool || !e.IsEnded() || e.Outcome().Status != execdomain.Failed {
				t.Fatalf("rejected child exec = %+v", e)
			}
			s, exists, err := loop.Settlements{Exec: r.Exec}.ReadResult(ctx, childExec, tool.DeferDelegation)
			if err != nil || !exists || s.Kind != ldomain.SettleDelegation || !s.IsError || !strings.Contains(s.Payload, `"error":"start sub-agent:`) {
				t.Fatalf("settlement = %+v, exists=%v, %v", s, exists, err)
			}
			// Redoing the same park is idempotent via ReadResult.
			if res, err := uc.RunAttempt(ctx, runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: w.Ref.Lease}); err != nil || res.Kind != runapp.ResultWait {
				t.Fatalf("redo = %+v, %v", res, err)
			}
			// Parent continues and finishes cleanly.
			r.drive = drivesDone
			if res := r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Lease: w.Ref.Lease}); res.Kind != runapp.ResultDone {
				t.Fatalf("resumed parent = %+v", res)
			}
		})
	})

	t.Run("busy follow-up queues alongside a new child", func(t *testing.T) {
		t.Parallel()
		oneRig(t, func(t *testing.T, r *rig) {
			w, _, sub := delegated(t, r.fx)
			parent, lease := w.Ref.Run, w.Ref.Lease
			goodIntent, err := runapp.EncodeIntent(runapp.DelegationIntent{Task: "ok", Title: "Good"})
			if err != nil {
				t.Fatal(err)
			}
			// The active child receives input while the sibling starts normally.
			busyIntent, err := runapp.EncodeIntent(runapp.DelegationIntent{Task: "follow", Session: sub.Branch})
			if err != nil {
				t.Fatal(err)
			}
			park := delegationPark(t, parent, "c1", "c2")
			park.Outcome.Delegations[0].Intent = goodIntent
			park.Outcome.Delegations[1].Intent = busyIntent
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
			if res := r.attempt(t, runapp.Attempt{Run: parent, Lease: lease}); res.Kind != runapp.ResultWait {
				t.Fatalf("park = %+v", res)
			}
			goodExec, busyExec := park.Outcome.Delegations[0].Exec, park.Outcome.Delegations[1].Exec
			if ge := execution(t, r.fx, goodExec); ge == nil || ge.Kind() != execdomain.KindRun || ge.IsEnded() {
				t.Fatalf("good sibling = %+v, want live run", ge)
			}
			be := execution(t, r.fx, busyExec)
			if be == nil || be.Kind() != execdomain.KindTool || !be.IsEnded() || be.Outcome().Status != execdomain.Completed ||
				!strings.Contains(string(be.Result().Inline), "status: queued") {
				t.Fatalf("busy sibling = %+v", be)
			}
		})
	})

	t.Run("storage error, lost lease and parent stop are never settled as tool results", func(t *testing.T) {
		t.Parallel()
		oneRig(t, func(t *testing.T, r *rig) {
			w := answered(t, r.fx, "1")
			in := runapp.DelegationIntent{Task: "work", Title: "Work", Agent: &runapp.AgentSelection{PresetID: "any"}}
			intent, err := runapp.EncodeIntent(in)
			if err != nil {
				t.Fatal(err)
			}
			park := delegationPark(t, w.Ref.Run, "c1")
			park.Outcome.Delegations[0].Intent = intent
			childExec := park.Outcome.Delegations[0].Exec
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }

			// 1. Storage error propagates to work for retry without creating a tool error.
			errDB := errors.New("storage unavailable")
			deps := r.attemptDeps()
			deps.Config = staticConfigErr{errDB}
			if _, err := runapp.NewAttempts(deps).RunAttempt(ctx, runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: w.Ref.Lease}); !errors.Is(err, errDB) {
				t.Fatalf("storage error = %v, want %v", err, errDB)
			}
			if execution(t, r.fx, childExec) != nil {
				t.Fatal("storage error created a child execution")
			}

			// 2. Stale lease turns into ResultLost and writes nothing.
			stale := w.Ref.Lease
			fresh := steal(t, r.fx, stale.Key, "")
			deps.Config = staticConfigErr{agentdomain.ErrPresetNotFound}
			res, err := runapp.NewAttempts(deps).RunAttempt(ctx, runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: stale})
			if err != nil || res.Kind != runapp.ResultLost || execution(t, r.fx, childExec) != nil {
				t.Fatalf("stale lease = %+v, %v, exec=%v", res, err, execution(t, r.fx, childExec))
			}

			// 3. Parent cancelled mid-drive right before park does not settle the
			// child's refusal as a tool error: the stop ends the run stopped, as
			// a stop at any other moment does, and no child execution exists.
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) {
				if _, err := r.Exec.Cancel(ctx, execapp.CancelCmd{Owner: owner, ID: w.Exec, Reason: execdomain.UserStop}); err != nil {
					t.Fatal(err)
				}
				return park, nil
			}
			deps = r.attemptDeps()
			deps.Config = staticConfigErr{agentdomain.ErrPresetNotFound}
			res, err = runapp.NewAttempts(deps).RunAttempt(ctx, runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: fresh})
			if err != nil || res.Kind != runapp.ResultDone {
				t.Fatalf("stopping parent park = %+v, %v; want the run ended", res, err)
			}
			if status, o := runStatus(t, r.fx, w.Ref.Run); status != runapp.StatusEnded || o.Status != execdomain.Cancelled {
				t.Fatalf("stopping parent run %s %+v, want ended cancelled", status, o)
			}
			if execution(t, r.fx, childExec) != nil {
				t.Fatal("stopping parent created a refused child execution")
			}
		})
	})
}
