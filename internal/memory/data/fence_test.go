package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const fenceScope = domain.DefaultScopeID

// fenceCloud is the fixture's memory root with hooks that let a test act in
// the gap between a caller's read and its fenced write.
type fenceCloud struct {
	app.FileTree
	onRead      func(p string)
	afterRead   func(p string)
	onList      func()
	onReconcile func()
}

func (c *fenceCloud) ReconcileResetVictim(ctx context.Context, lease *kernel.LeaseRef, o kernel.OwnerID, scopeID string, expectedEpoch int64, v domain.ResetVictim, settleInTx func(store.Tx) (bool, error)) error {
	if c.onReconcile != nil {
		c.onReconcile()
	}
	return c.FileTree.ReconcileResetVictim(ctx, lease, o, scopeID, expectedEpoch, v, settleInTx)
}

func (c *fenceCloud) Read(ctx context.Context, o kernel.OwnerID, p string) ([]byte, string, error) {
	if c.onRead != nil {
		c.onRead(p)
	}
	b, tok, err := c.FileTree.Read(ctx, o, p)
	if c.afterRead != nil {
		c.afterRead(p)
	}
	return b, tok, err
}

func (c *fenceCloud) ReadMeta(ctx context.Context, o kernel.OwnerID, p string) (app.ReadResult, error) {
	if c.onRead != nil {
		c.onRead(p)
	}
	res, err := c.FileTree.ReadMeta(ctx, o, p)
	if c.afterRead != nil {
		c.afterRead(p)
	}
	return res, err
}

func (c *fenceCloud) List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error) {
	if c.onList != nil {
		c.onList()
	}
	return c.FileTree.List(ctx, o)
}

func fenceFx(t *testing.T, db store.DB) (*fx, *fenceCloud) {
	fc := &fenceCloud{}
	f := newFxWith(t, db, func(d app.Deps) app.Deps {
		fc.FileTree, d.Tree = d.Tree, fc
		return d
	})
	f.enable(true)
	return f, fc
}

func fenceConvFx(t *testing.T, db store.DB) (*fx, *fenceCloud) {
	fc := &fenceCloud{}
	f := newFxWithConv(t, db, func(d app.Deps) app.Deps {
		fc.FileTree, d.Tree = d.Tree, fc
		return d
	})
	f.enable(true)
	return f, fc
}

func fenceBranch(name string) kernel.BranchID { return kernel.BranchID("b-" + name + "-" + uniq()) }
func fenceRun(name string) kernel.RunID       { return kernel.RunID("r-" + name + "-" + uniq()) }

// fenceEnd delivers e to memory inside one RunEnded Tx.
func fenceEnd(f *fx, e rundomain.RunEnded) error {
	return f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
		return f.svc.OnRunEnded(ctx, tx, e)
	})
}

// fenceForeground ends a successful foreground run on b: b gets a due cursor
// and the owner a scheduled maintain item.
func fenceForeground(f *fx, b kernel.BranchID) {
	f.t.Helper()
	must(f.t, "foreground end", fenceEnd(f, rundomain.RunEnded{
		Run: fenceRun("fg"), Owner: f.owner, Branch: b, Kind: rundomain.KindUser, Succeeded: true,
	}))
}

func maintPolicyReq(owner kernel.OwnerID, b kernel.BranchID, run kernel.RunID) loopapp.RunScopeReq {
	return loopapp.RunScopeReq{
		Owner:      owner,
		Branch:     b,
		Run:        run,
		SourceKind: string(agentdomain.RefBuiltin),
		SourceID:   rundomain.MaintenancePresetID,
		Hidden:     true,
	}
}

func resolvePolicy(ctx context.Context, svc *app.Service, req loopapp.RunScopeReq) (*toolrt.PathPolicy, error) {
	sc, _, err := svc.ContributeRunScope(ctx, req)
	return sc.PathPolicy, err
}

func maintEnded(owner kernel.OwnerID, b kernel.BranchID, run kernel.RunID, model string, ok bool) rundomain.RunEnded {
	return rundomain.RunEnded{
		Run: run, Owner: owner, Branch: b,
		Kind: rundomain.KindMemoryMaintenance, Succeeded: ok,
		Hidden: true,
		Source: agentdomain.PresetRef{Kind: agentdomain.RefBuiltin, ID: rundomain.MaintenancePresetID},
	}
}

func fenceLibrarian(f *fx, run kernel.RunID, ok bool) rundomain.RunEnded {
	return maintEnded(f.owner, kernel.BranchID("b-lib-"+string(run)), run, "m", ok)
}

// fenceAcquire is the dispatch step: run claims the slot for target under epoch.
func fenceAcquire(f *fx, run kernel.RunID, target domain.ActiveTarget, epoch int64) bool {
	f.t.Helper()
	var won bool
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) (err error) {
		won, err = r.V2.TryAcquireActiveRun(f.owner, fenceScope, run, target, nil, epoch)
		return err
	})
	return won
}

func fenceCursor(f *fx, b kernel.BranchID) (domain.Cursor, bool) {
	f.t.Helper()
	var (
		c  domain.Cursor
		ok bool
	)
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) (err error) {
		c, ok, err = r.V2.GetCursor(f.owner, fenceScope, b)
		return err
	})
	return c, ok
}

// fenceMaintainDue is the due time of the owner's one live maintain item.
func fenceMaintainDue(f *fx) time.Time {
	f.t.Helper()
	live := f.live(app.KindMaintain)
	if len(live) != 1 {
		f.t.Fatalf("live maintain items = %d, want 1", len(live))
	}
	it, _, err := f.work.Get(f.ctx(), workapp.RefID(live[0].ID))
	must(f.t, "get maintain item", err)
	return it.Due()
}

// fenceCleanup is the cleanup task enqueued for run.
func fenceCleanup(f *fx, run kernel.RunID) app.Task {
	f.t.Helper()
	it, _, err := f.work.Get(f.ctx(), workapp.RefKey(app.KindCleanup, workdomain.DedupeKey(run)))
	must(f.t, "cleanup item of "+string(run), err)
	task, err := app.ParseTask(it.Payload())
	must(f.t, "parse cleanup", err)
	return task
}

// The run holding the slot that succeeds commits the slot's target as the
// source cursor's progress, frees the slot, clears failure backoff and queues
// the cleanup of its temporary branch.
func TestFenceHolderSuccessCommitsSlotTarget(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceConvFx(t, db)
		src := fenceBranch("src")
		fenceForeground(f, src)
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.RecordRunFailure(f.owner, fenceScope, f.clock.Now().Add(time.Minute), f.clock.Now())
			return err
		})
		run := fenceRun("lib")
		if !fenceAcquire(f, run, domain.ActiveTarget{Branch: src, ToSeq: 7}, 0) {
			t.Fatal("free slot not acquired")
		}
		if fenceAcquire(f, fenceRun("other"), domain.ActiveTarget{Branch: src, ToSeq: 9}, 0) {
			t.Fatal("a second run took a held slot")
		}
		e := fenceLibrarian(f, run, true)
		f.seedHiddenBranch(e.Branch, readSessionLedgerNodes(src, 2, 7))
		must(t, "librarian end", fenceEnd(f, e))

		if c, ok := fenceCursor(f, src); !ok || c.BranchUpToSeq != 7 || c.DueAt != nil {
			t.Fatalf("source cursor = %+v (found %v), want up to 7 and not due", c, ok)
		}
		st := f.state()
		if st.ActiveRunID != "" || st.Active != (domain.ActiveTarget{}) {
			t.Fatalf("slot not cleared: %q %+v", st.ActiveRunID, st.Active)
		}
		if st.FailCount != 0 || st.BackoffUntil != nil || st.LastRunAt == nil {
			t.Fatalf("backoff not cleared: fail %d backoff %v last run %v", st.FailCount, st.BackoffUntil, st.LastRunAt)
		}
		if task := fenceCleanup(f, run); !task.Succeeded || task.Branch != e.Branch || task.Epoch != 0 {
			t.Fatalf("cleanup task = %+v", task)
		}
	})
}

// A run a reset overtook no longer holds the slot: it moves no cursor and
// leaves the slot, target and failure count of the new epoch as they are.
func TestFenceOvertakenRunMovesNothing(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceFx(t, db)
		src := fenceBranch("src")
		fenceForeground(f, src)
		old := fenceRun("old")
		if !fenceAcquire(f, old, domain.ActiveTarget{Branch: src, ToSeq: 7}, 0) {
			t.Fatal("free slot not acquired")
		}
		must(t, "reset", f.svc.Reset(f.ctx(), f.owner))
		st := f.state()
		if st.ResetEpoch != 1 || st.ActiveRunID != "" || st.Active != (domain.ActiveTarget{}) {
			t.Fatalf("after reset: epoch %d slot %q %+v", st.ResetEpoch, st.ActiveRunID, st.Active)
		}
		epoch := st.ResetEpoch
		if fenceAcquire(f, fenceRun("stale"), domain.ActiveTarget{Branch: src, ToSeq: 7}, 0) {
			t.Fatal("a dispatch prepared before the reset took the slot")
		}

		fenceForeground(f, src)
		cur := fenceRun("cur")
		target := domain.ActiveTarget{Branch: src, ToSeq: 3}
		if !fenceAcquire(f, cur, target, epoch) {
			t.Fatal("slot not acquired under the new epoch")
		}
		must(t, "overtaken success", fenceEnd(f, fenceLibrarian(f, old, true)))
		must(t, "overtaken failure", fenceEnd(f, fenceLibrarian(f, fenceRun("gone"), false)))

		if c, ok := fenceCursor(f, src); !ok || c.BranchUpToSeq != 0 || c.ResetEpoch != epoch {
			t.Fatalf("source cursor = %+v (found %v), want untouched under epoch %d", c, ok, epoch)
		}
		st = f.state()
		if st.ResetEpoch != epoch || st.ActiveRunID != cur || st.Active != target {
			t.Fatalf("new slot disturbed: epoch %d slot %q %+v", st.ResetEpoch, st.ActiveRunID, st.Active)
		}
		if st.FailCount != 0 || st.BackoffUntil != nil {
			t.Fatalf("overtaken failure backed off: fail %d backoff %v", st.FailCount, st.BackoffUntil)
		}
		if task := fenceCleanup(f, old); task.Succeeded || task.Epoch != epoch {
			t.Fatalf("overtaken cleanup task = %+v", task)
		}
	})
}

// A failed holder frees the slot, counts the failure and backs off
// exponentially; the next maintain pass is not due before the backoff ends.
func TestFenceHolderFailureBacksOff(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceFx(t, db)
		src := fenceBranch("src")
		fenceForeground(f, src)
		f.advance(domain.IdleDelay + time.Minute) // the cursor is overdue: only backoff delays the pass
		for i := int64(1); i <= 3; i++ {
			run := fenceRun("lib")
			if !fenceAcquire(f, run, domain.ActiveTarget{Branch: src, ToSeq: 5}, 0) {
				t.Fatalf("failure %d: slot not acquired", i)
			}
			now := f.clock.Now()
			must(t, "librarian failure", fenceEnd(f, fenceLibrarian(f, run, false)))

			st := f.state()
			want := now.Add(domain.BackoffBase << (i - 1))
			if st.ActiveRunID != "" || st.FailCount != i || st.BackoffUntil == nil || !st.BackoffUntil.Equal(want) {
				t.Fatalf("failure %d: slot %q fail %d backoff %v, want backoff %v", i, st.ActiveRunID, st.FailCount, st.BackoffUntil, want)
			}
			if due := fenceMaintainDue(f); due.Before(want) {
				t.Fatalf("failure %d: maintain due %v before backoff %v", i, due, want)
			}
			if _, ok := f.claim(app.KindMaintain); ok {
				t.Fatalf("failure %d: maintain claimable inside backoff", i)
			}
			if c, ok := fenceCursor(f, src); !ok || c.BranchUpToSeq != 0 {
				t.Fatalf("failure %d: cursor moved: %+v", i, c)
			}
			if task := fenceCleanup(f, run); task.Succeeded {
				t.Fatalf("failure %d: cleanup marked succeeded", i)
			}
		}
	})
}

// A fenced write prepared under an epoch a reset has since advanced fails
// with ErrEpochMismatch, publishes nothing and saves no baseline.
func TestFenceWriteRejectsStaleEpoch(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, fc := fenceFx(t, db)
		sumPath := domain.SummaryRelPathOfSection(domain.GlobalSectionID)
		card := domain.Card{ID: "c-a", Title: "A", Summary: "a", Origin: domain.OriginBackground, UpdatedAt: start, Body: "a"}
		f.putCard(domain.GlobalCardsPrefix+"a.md", card)
		must(t, "refresh at the current epoch", f.svc.RefreshSummary(f.ctx(), f.owner, fenceScope, domain.GlobalSectionID, 0))
		if _, ok := f.file(sumPath); !ok {
			t.Fatal("summary not written at the current epoch")
		}

		must(t, "reset", f.svc.Reset(f.ctx(), f.owner))
		epoch := f.state().ResetEpoch
		if epoch <= 0 {
			t.Fatalf("reset left epoch %d", epoch)
		}
		if err := f.svc.RefreshSummary(f.ctx(), f.owner, fenceScope, domain.GlobalSectionID, 0); !errors.Is(err, domain.ErrEpochMismatch) {
			t.Fatalf("stale refresh = %v, want ErrEpochMismatch", err)
		}

		// The reset lands after the caller checked its epoch and before it writes.
		f.putCard(domain.GlobalCardsPrefix+"a.md", card)
		var (
			fired    bool
			resetErr error
		)
		fc.onRead = func(p string) {
			if p == sumPath && !fired {
				fired = true
				resetErr = f.svc.Reset(f.ctx(), f.owner)
			}
		}
		err := f.svc.RefreshSummary(f.ctx(), f.owner, fenceScope, domain.GlobalSectionID, epoch)
		fc.onRead = nil
		must(t, "reset in the gap", resetErr)
		if !fired {
			t.Fatalf("summary read hook never fired (refresh = %v)", err)
		}
		if !errors.Is(err, domain.ErrEpochMismatch) {
			t.Fatalf("overtaken refresh = %v, want ErrEpochMismatch", err)
		}
		if body, ok := f.file(sumPath); ok {
			t.Fatalf("overtaken write landed: %q", body)
		}
		if st := f.state(); st.ResetEpoch <= epoch || len(st.LastTokens) != 0 || len(st.LastGeneratedSummaries) != 0 {
			t.Fatalf("after overtaken write: epoch %d tokens %v summaries %v", st.ResetEpoch, st.LastTokens, st.LastGeneratedSummaries)
		}
	})
}

// A librarian run's writes commit only while that run holds its owner's slot:
// in a cloud entry's Tx and before a host rename alike. Another run, a run
// that ended, and a run a reset overtook are refused with ErrPathDenied.
func TestFenceCommitCheckFollowsTheRunsSlot(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, _ := fenceFx(t, db)
		gate := app.NewNamespaceGate(memorydata.Binder(db), memorydata.ReadBinder(db), f.queue, f.clock)
		check := func(run kernel.RunID, want error) {
			t.Helper()
			pol, err := resolvePolicy(f.ctx(), f.svc, maintPolicyReq(f.owner, "", run))
			must(t, "resolve policy", err)
			ev := toolrt.WriteValidation{Space: toolrt.PathSpaceCloud, Target: domain.CloudRoot + "/" + domain.GlobalCardsPrefix + "a.md"}
			_, tok, err := pol.BeginWriteFence(f.ctx(), ev)
			if err != nil || !tok.Valid || tok.SlotHolder != string(run) {
				t.Fatalf("BeginWriteFence(%s) = (%+v, %v), want valid slot token", run, tok, err)
			}
			err = f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
				return gate.VerifyEpochInTx(ctx, tx, f.owner, tok.Epoch, filesapp.GateVerifyOptions{SlotHolder: tok.SlotHolder})
			})
			if want == nil {
				if err != nil {
					t.Fatalf("VerifyEpochInTx(%s) = %v, want nil", run, err)
				}
			} else if err == nil {
				t.Fatalf("VerifyEpochInTx(%s) = nil, want rejection", run)
			}
		}
		src := fenceBranch("src")
		run, other := fenceRun("lib"), fenceRun("other")
		check(run, toolrt.ErrPathDenied)

		if !fenceAcquire(f, run, domain.ActiveTarget{Branch: src, ToSeq: 2}, 0) {
			t.Fatal("slot not acquired")
		}
		check(run, nil)
		check(other, toolrt.ErrPathDenied)
		must(t, "librarian end", fenceEnd(f, fenceLibrarian(f, run, true)))
		check(run, toolrt.ErrPathDenied)

		next := fenceRun("lib2")
		if !fenceAcquire(f, next, domain.ActiveTarget{Branch: src, ToSeq: 4}, 0) {
			t.Fatal("slot not acquired again")
		}
		check(next, nil)
		must(t, "reset", f.svc.Reset(f.ctx(), f.owner))
		check(next, toolrt.ErrPathDenied)
	})
}
