package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/blob/localfs"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdata "github.com/mochyai/mochy/internal/conversation/data"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdata "github.com/mochyai/mochy/internal/execution/data"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	filesworker "github.com/mochyai/mochy/internal/files/worker"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/toolrt"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type v2AcquireHook struct {
	app.V2Repo
	failAcquire *atomic.Bool
	hits        *atomic.Int64
}

func (v v2AcquireHook) TryAcquireActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, target domain.ActiveTarget, handed map[string]domain.HandedEdit, expectedEpoch int64) (bool, error) {
	if v.hits != nil {
		v.hits.Add(1)
	}
	if v.failAcquire != nil && v.failAcquire.Load() {
		return false, nil
	}
	return v.V2Repo.TryAcquireActiveRun(o, scopeID, runID, target, handed, expectedEpoch)
}

func countTableRows(t *testing.T, db store.DB, table string) int64 {
	t.Helper()
	var n int64
	if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		return query.Of(tx).QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n)
	}); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// TestDispatchLibrarianAdmitInNoDispatchDeadlineAndRollback verifies:
//   - Single-Tx AdmitIn commits the hidden run and acquires active_run_id with
//     dispatch_deadline == nil.
//   - When TryAcquireActiveRun returns acquired=false AFTER AdmitIn has already
//     written conv_trees, execution_runs, and work_items inside the same Tx,
//     the entire transaction rolls back leaving zero orphan rows.
//   - When the work item lease has already been lost, Leases().Check(tx, lease)
//     fences dispatch inside the Tx and leaves zero orphan rows.
func TestDispatchLibrarianAdmitInNoDispatchDeadlineAndRollback(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		var (
			failAcquire atomic.Bool
			acquireHits atomic.Int64
		)
		conv := convdata.New(db, wire.NewRegistry())
		cs := convapp.NewService(conv.Bind, conv)
		es, err := execdata.New(db, execdata.BatchOptions{})
		must(t, "execdata.New", err)
		inb := inboxdata.New(db)
		inbSvc := inboxapp.NewService(inb.Bind, inb)
		act := activitydata.New(db)

		var (
			runs     *runapp.Runs
			sessions *runapp.SessionReads
		)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			execSvc, eerr := execapp.New(execapp.Deps{
				Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(),
				Batcher: es.Batcher(), Tail: es, Hints: db.Hints(), Work: d.Work,
				Clock: d.Clock, Runs: es.Runs(),
			})
			must(t, "execapp.New", eerr)
			bctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			go es.Batcher().Run(bctx)
			runs = runapp.NewRuns(execSvc)
			sessions = &runapp.SessionReads{
				DB: db, Activity: actapp.NewGetSessions(act.SessionEntries),
				Exec: execSvc, Inbox: inbSvc, Conversation: cs,
			}
			stores := runapp.Stores{
				Tx: db, Leases: db.Leases(), Process: db.Process(), Hints: db.Hints(),
				Clock: d.Clock, Conversation: cs, Runs: runs, BindRuns: runs.Bind,
				Exec: execSvc, Inbox: inbSvc, Work: d.Work, Env: environmentdata.Binder(db),
				Activity: act.Bind,
			}
			origBind := d.Bind
			d.Bind = func(tx store.Tx) app.Repos {
				r := origBind(tx)
				r.V2 = v2AcquireHook{V2Repo: r.V2, failAcquire: &failAcquire, hits: &acquireHits}
				return r
			}
			d.Conv = cs
			d.Sessions = sessions
			d.Admission = runapp.NewAdmission(runs, cs, nil, stores, nil, nil)
			d.Runs = runs
			return d
		}, func(c *domain.Config) { c.ConsolidationModel = "test-model" })
		must(t, "register run.attempt", f.reg.Register(workapp.KindReg{
			Name: runapp.KindAttempt,
			Handler: workapp.HandlerFunc(func(context.Context, workapp.AttemptInput) workdomain.Outcome {
				return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
			}),
			MaxConcurrent: 1,
			Spec: workdomain.KindSpec{
				MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
				Backoff:  workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
				FenceKey: func(_ workdomain.ItemID, p []byte) string { return runapp.AttemptFenceKey(p) },
			},
		}))
		must(t, "register run.wake", f.reg.Register(workapp.KindReg{
			Name: runapp.KindWake,
			Handler: workapp.HandlerFunc(func(context.Context, workapp.AttemptInput) workdomain.Outcome {
				return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
			}),
			MaxConcurrent: 1,
			Spec: workdomain.KindSpec{
				MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
				Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
			},
		}))
		f.enable(true)
		l := &libFx{fx: f, conv: conv, cs: cs, runs: runs, inbox: inbSvc, act: act, sessions: sessions}

		br, _ := l.seedBranch("admitin", []wire.Entry{uNode("Prefer short commits."), aNode("Noted.")})
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, serr := r.V2.ScheduleBranchDue(l.owner, domain.DefaultScopeID, br, l.clock.Now())
			return serr
		})

		// 1. Force TryAcquireActiveRun to return acquired=false AFTER AdmitIn has
		// written conv_trees, execution_runs, and work_items inside the same Tx:
		// the entire Tx MUST roll back with zero orphan rows!
		treesBefore := countTableRows(t, db, "conv_trees")
		runsBefore := countTableRows(t, db, "execution_runs")
		workBefore := countTableRows(t, db, "work_items")

		failAcquire.Store(true)
		payload, err := json.Marshal(app.Task{Owner: l.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "encode maintain", err)
		out := l.svc.Maintain(l.ctx(), workapp.AttemptInput{Payload: payload})
		failAcquire.Store(false)
		if out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("contended Maintain = %+v, want succeeded", out)
		}
		if acquireHits.Load() == 0 {
			t.Fatal("v2AcquireHook.TryAcquireActiveRun was never invoked; !acquired rollback path not exercised")
		}
		if got := countTableRows(t, db, "conv_trees"); got != treesBefore {
			t.Fatalf("conv_trees grew from %d to %d after !acquired rollback", treesBefore, got)
		}
		if got := countTableRows(t, db, "execution_runs"); got != runsBefore {
			t.Fatalf("execution_runs grew from %d to %d after !acquired rollback", runsBefore, got)
		}
		if got := countTableRows(t, db, "work_items"); got != workBefore {
			t.Fatalf("work_items grew from %d to %d after !acquired rollback", workBefore, got)
		}

		// 2. Released (lost) work lease MUST fail Leases().Check(tx, lease) inside
		// dispatchLibrarian's Tx with zero orphan rows!
		lKey := "memory.maintain:" + string(l.owner)
		held, release := db.Process().Hold(l.ctx(), lKey)
		var lease kernel.LeaseRef
		must(t, "acquire lease", db.InTx(held, func(_ context.Context, tx store.Tx) error {
			var lerr error
			lease, lerr = db.Leases().Acquire(tx, lKey)
			return lerr
		}))
		must(t, "release lease", db.InTx(held, func(_ context.Context, tx store.Tx) error {
			return db.Leases().Release(tx, lease)
		}))
		release()

		outLost := l.svc.Maintain(l.ctx(), workapp.AttemptInput{Lease: lease, Payload: payload})
		if outLost.Kind != workdomain.OutcomeYielded {
			t.Fatalf("lost-lease Maintain = %+v, want OutcomeYielded", outLost)
		}
		if got := countTableRows(t, db, "conv_trees"); got != treesBefore {
			t.Fatalf("conv_trees grew from %d to %d on lost lease", treesBefore, got)
		}
		if got := countTableRows(t, db, "execution_runs"); got != runsBefore {
			t.Fatalf("execution_runs grew from %d to %d on lost lease", runsBefore, got)
		}

		// 3. Normal dispatch succeeds and claims the active run slot atomically.
		req, ok := l.scheduleAndMaintain(br)
		if !ok {
			t.Fatal("expected librarian run to be dispatched")
		}
		st := l.state()
		if st.ActiveRunID != req.run.ID {
			t.Fatalf("ActiveRunID = %q, want %q", st.ActiveRunID, req.run.ID)
		}
	})
}

// TestOnRunEndedUnreadableConfigSlotRelease routes a real maintenance run
// (KindMemoryMaintenance) with corrupted config bytes through Stores.EndRun:
//   - OnRunEnded MUST handle ConfigUnreadable BEFORE isMaintenanceSource,
//     releasing the slot, recording failure backoff, and enqueueing KindCleanup
//     without advancing the source branch cursor or adopting handed edits.
//   - A non-holder run with ConfigUnreadable MUST NOT create a foreground cursor.
func TestOnRunEndedUnreadableConfigSlotRelease(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		conv := convdata.New(db, wire.NewRegistry())
		cs := convapp.NewService(conv.Bind, conv)
		es, err := execdata.New(db, execdata.BatchOptions{})
		must(t, "execdata.New", err)
		inb := inboxdata.New(db)
		inbSvc := inboxapp.NewService(inb.Bind, inb)
		act := activitydata.New(db)

		var (
			stores runapp.Stores
			runs   *runapp.Runs
			svcRef *app.Service
		)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			execSvc, eerr := execapp.New(execapp.Deps{
				Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(),
				Batcher: es.Batcher(), Tail: es, Hints: db.Hints(), Work: d.Work,
				Clock: d.Clock, Runs: es.Runs(),
			})
			must(t, "execapp.New", eerr)
			bctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			go es.Batcher().Run(bctx)
			runs = runapp.NewRuns(execSvc)
			sessions := &runapp.SessionReads{
				DB: db, Activity: actapp.NewGetSessions(act.SessionEntries),
				Exec: execSvc, Inbox: inbSvc, Conversation: cs,
			}
			stores = runapp.Stores{
				Tx: db, Leases: db.Leases(), Process: db.Process(), Hints: db.Hints(),
				Clock: d.Clock, Conversation: cs, Runs: runs, BindRuns: runs.Bind,
				Exec: execSvc, Inbox: inbSvc, Work: d.Work, Env: environmentdata.Binder(db),
				Activity: act.Bind,
				RunEnded: []runapp.OnRunEnded{func(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
					return svcRef.OnRunEnded(ctx, tx, e)
				}},
			}
			d.Conv = cs
			d.Sessions = sessions
			d.Admission = runapp.NewAdmission(runs, cs, nil, stores, nil, nil)
			d.Runs = runs
			return d
		}, func(c *domain.Config) { c.ConsolidationModel = "test-model" })
		svcRef = f.svc
		must(t, "register run.attempt", f.reg.Register(workapp.KindReg{
			Name: runapp.KindAttempt,
			Handler: workapp.HandlerFunc(func(context.Context, workapp.AttemptInput) workdomain.Outcome {
				return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
			}),
			MaxConcurrent: 1,
			Spec: workdomain.KindSpec{
				MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
				Backoff:  workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
				FenceKey: func(_ workdomain.ItemID, p []byte) string { return runapp.AttemptFenceKey(p) },
			},
		}))
		must(t, "register run.wake", f.reg.Register(workapp.KindReg{
			Name: runapp.KindWake,
			Handler: workapp.HandlerFunc(func(context.Context, workapp.AttemptInput) workdomain.Outcome {
				return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
			}),
			MaxConcurrent: 1,
			Spec: workdomain.KindSpec{
				MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
				Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
			},
		}))
		f.enable(true)
		l := &libFx{fx: f, conv: conv, cs: cs, runs: runs, inbox: inbSvc, act: act}

		// Seed a source branch and a manual summary edit so we can assert
		// neither cursor nor handed edits advance on unreadable config.
		editPutCards(f, domain.GlobalCardsPrefix, "alpha")
		editRefresh(f, domain.GlobalSectionID)
		baseTok := f.state().LastTokens[domain.GlobalSummaryRelPath]
		f.putFile(domain.GlobalSummaryRelPath, []byte("- manual note\n\n"+editSummary(f, domain.GlobalSummaryRelPath)))

		br, _ := l.seedBranch("unreadable-src", []wire.Entry{uNode("Prefer short commits."), aNode("Noted.")})
		req, ok := l.scheduleAndMaintain(br)
		if !ok {
			t.Fatal("expected librarian run to be dispatched")
		}
		if req.run.Kind != rundomain.KindMemoryMaintenance {
			t.Fatalf("dispatched run kind = %q, want KindMemoryMaintenance", req.run.Kind)
		}

		// Claim the attempt work item and end through REAL Stores.EndRun with
		// corrupted Config.Body on the KindMemoryMaintenance run!
		in, ok := f.claim(runapp.KindAttempt)
		if !ok {
			t.Fatal("expected run.attempt work item for librarian run")
		}
		corruptRec := req.run
		corruptRec.Config.Body = []byte("{corrupt-json")
		must(t, "Stores.EndRun unreadable maintenance", stores.EndRun(l.ctx(), runapp.RunEndPlan{
			Run:     corruptRec,
			Lease:   in.Lease,
			Outcome: rundomain.Completed(),
		}))

		st := f.state()
		if st.ActiveRunID != "" {
			t.Fatalf("ActiveRunID = %q after unreadable holder ended, want empty", st.ActiveRunID)
		}
		if st.FailCount != 1 || st.BackoffUntil == nil {
			t.Fatalf("expected failure backoff recorded, got FailCount=%d BackoffUntil=%v", st.FailCount, st.BackoffUntil)
		}
		if cur, _ := fenceCursor(f, br); cur.BranchUpToSeq != 0 {
			t.Fatalf("unreadable holder advanced cursor to %d, want 0", cur.BranchUpToSeq)
		}
		if st.LastTokens[domain.GlobalSummaryRelPath] != baseTok {
			t.Fatalf("unreadable holder adopted handed edit token %q (want %q)", st.LastTokens[domain.GlobalSummaryRelPath], baseTok)
		}
		if _, ok := f.claim(app.KindCleanup); !ok {
			t.Fatal("expected KindCleanup enqueued for unreadable holder")
		}

		// Non-holder with unreadable config -> must NOT trigger foreground learning.
		otherBranch := fenceBranch("unreadable-fg")
		must(t, "end unreadable non-holder", fenceEnd(f, rundomain.RunEnded{
			Run:              fenceRun("corrupt-fg"),
			Owner:            f.owner,
			Branch:           otherBranch,
			Kind:             rundomain.KindUser,
			Succeeded:        true,
			ConfigUnreadable: true,
		}))
		if _, found := fenceCursor(f, otherBranch); found {
			t.Fatal("unreadable non-holder created foreground cursor; must skip foreground learning")
		}
	})
}

func isAllowedLockRaceErr(err error) bool {
	if err == nil {
		return true
	}
	for _, target := range []error{
		domain.ErrEpochMismatch,
		app.ErrConflict,
		app.ErrBusy,
		toolrt.ErrPathDenied,
		fs.ErrNotExist,
		filesdomain.ErrVersionConflict,
		filesdomain.ErrNotFound,
		store.ErrVersionConflict,
		store.ErrLeaseLost,
		workapp.ErrNotFound,
		convdomain.ErrBranchDeleted,
		execapp.ErrNotFound,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// Maintain reports only the generic failure class to the queue. Capture
// the original error from its synchronous log on this attempt's context
// so an unrelated failure cannot be mistaken for a concurrent reset.
type maintainCauseKey struct{}
type maintainLog struct{ slog.Handler }

func (h maintainLog) Handle(ctx context.Context, r slog.Record) error {
	if cause, ok := ctx.Value(maintainCauseKey{}).(*error); ok && r.Message == "memory: work attempt failed" {
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "err" {
				*cause, _ = a.Value.Any().(error)
				return false
			}
			return true
		})
	}
	return h.Handler.Handle(ctx, r)
}

// TestLockOrderChainsConcurrent exercises all three lock-order chains
// concurrently across SQLite and PostgreSQL with a real files.Space backend
// and real Stores.EndRun to catch ABBA deadlocks:
//   - Chain 1: Maintain (LockScope -> AdmitIn and lock-free ReadView settle)
//   - Chain 2: Foreground Stores.EndRun on the SAME source branch
//     (conv_branches / execution_runs -> memory_state)
//   - Chain 3: Real files.WriteEntry with PathPolicy.Commit slotCheck
//     (memory_state -> files) racing with Reset (memory_state -> files DeleteIn).
func TestLockOrderChainsConcurrent(t *testing.T) {
	t.Parallel()
	migs := append(append([]store.Migrations(nil), libAllMigs...), filesdata.Migrations())
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		blobs, err := localfs.New(localfs.Config{Root: t.TempDir()})
		must(t, "localfs.New", err)
		t.Cleanup(func() { _ = blobs.Close() })
		fcfg, err := filesapp.DeploymentConfig(1<<20, time.Minute)
		must(t, "filesapp.DeploymentConfig", err)

		conv := convdata.New(db, wire.NewRegistry())
		cs := convapp.NewService(conv.Bind, conv)
		es, err := execdata.New(db, execdata.BatchOptions{})
		must(t, "execdata.New", err)
		inb := inboxdata.New(db)
		inbSvc := inboxapp.NewService(inb.Bind, inb)
		act := activitydata.New(db)

		var (
			stores    runapp.Stores
			runs      *runapp.Runs
			sessions  *runapp.SessionReads
			writer    *filesapp.WriteEntry
			realCloud app.FileTree
			memBind   app.Binder
			svcRef    *app.Service
		)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			execSvc, eerr := execapp.New(execapp.Deps{
				Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(),
				Batcher: es.Batcher(), Tail: es, Hints: db.Hints(), Work: d.Work,
				Clock: d.Clock, Runs: es.Runs(),
			})
			must(t, "execapp.New", eerr)
			bctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			go es.Batcher().Run(bctx)
			runs = runapp.NewRuns(execSvc)
			sessions = &runapp.SessionReads{
				DB: db, Activity: actapp.NewGetSessions(act.SessionEntries),
				Exec: execSvc, Inbox: inbSvc, Conversation: cs,
			}
			stores = runapp.Stores{
				Tx: db, Leases: db.Leases(), Process: db.Process(), Hints: db.Hints(),
				Clock: d.Clock, Conversation: cs, Runs: runs, BindRuns: runs.Bind,
				Exec: execSvc, Inbox: inbSvc, Work: d.Work, Env: environmentdata.Binder(db),
				Activity: act.Bind,
				RunEnded: []runapp.OnRunEnded{func(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
					return svcRef.OnRunEnded(ctx, tx, e)
				}},
			}
			fbind := filesapp.Binder{Rows: filesdata.Bind, Work: d.Work}
			writer = filesapp.NewWriteEntry(db, fbind, blobs, d.Clock, fcfg)
			realCloud = &memorydata.SpaceTree{
				DB:      db,
				Bind:    memorydata.Binder(db),
				ReadB:   memorydata.ReadBinder(db),
				Space:   filesapp.NewSpace(db, fbind, blobs, d.Clock, fcfg, nil, time.Minute),
				Lister:  filesapp.NewListSpace(db, fbind, fcfg),
				Reader:  filesapp.NewReadEntry(db, fbind, blobs, fcfg),
				Writer:  writer,
				Deleter: filesapp.NewDeleteEntry(db, fbind, d.Clock, fcfg),
			}
			d.Tree = realCloud
			d.Log = slog.New(maintainLog{slog.Default().Handler()})
			memBind = d.Bind
			d.Conv = cs
			d.Sessions = sessions
			d.Admission = runapp.NewAdmission(runs, cs, nil, stores, nil, nil)
			d.Runs = runs
			return d
		}, func(c *domain.Config) { c.ConsolidationModel = "test-model" })
		svcRef = f.svc
		for _, k := range filesworker.Kinds(nil) {
			must(t, "register files kind", f.reg.Register(k))
		}
		must(t, "register run.attempt", f.reg.Register(workapp.KindReg{
			Name: runapp.KindAttempt,
			Handler: workapp.HandlerFunc(func(context.Context, workapp.AttemptInput) workdomain.Outcome {
				return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
			}),
			MaxConcurrent: 1,
			Spec: workdomain.KindSpec{
				MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
				Backoff:  workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
				FenceKey: func(_ workdomain.ItemID, p []byte) string { return runapp.AttemptFenceKey(p) },
			},
		}))
		must(t, "register run.wake", f.reg.Register(workapp.KindReg{
			Name: runapp.KindWake,
			Handler: workapp.HandlerFunc(func(context.Context, workapp.AttemptInput) workdomain.Outcome {
				return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
			}),
			MaxConcurrent: 1,
			Spec: workdomain.KindSpec{
				MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
				Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
			},
		}))
		f.enable(true)
		l := &libFx{fx: f, conv: conv, cs: cs, runs: runs, inbox: inbSvc, act: act, sessions: sessions}

		// Seed a real foreground conversation branch via Admission so Stores.EndRun
		// operates on the exact same source branch as Maintain.
		fgBody, err := agentapp.EncodeRunConfig(agentdomain.RunConfig{
			Model: "test-model", Mode: agentdomain.ModeAgent, Instructions: "chat",
		}, nil)
		must(t, "encode fg cfg", err)
		fgSnap := rundomain.ConfigSnapshot{Body: fgBody, Mode: agentdomain.ModeAgent}
		var br kernel.BranchID
		seedPlan := runapp.AdmissionPlan{
			Owner: f.owner, Tree: kernel.TreeID("t-race-" + uniq()), Branch: kernel.BranchID("b-race-" + uniq()),
			Key: "seed-fg", Target: rundomain.NewTree(), Config: fgSnap,
			Message: &msg.Message{Role: "user", Content: "Initial turn."},
		}
		seedPlan.RootBranch = seedPlan.Branch
		seedPlan.Run = &rundomain.Record{
			ID: kernel.RunID("r-seed-" + uniq()), Owner: f.owner, Tree: seedPlan.Tree, Branch: seedPlan.Branch,
			Kind: rundomain.KindUser, Config: fgSnap, AdmitKey: seedPlan.Key, AdmittedAt: f.clock.Now(),
		}
		seedPlan.Run.Lineage = rundomain.Lineage{Root: seedPlan.Run.ID, RootBranch: seedPlan.Branch}
		_, err = stores.Admit(l.ctx(), seedPlan)
		must(t, "admit seed fg", err)
		br = seedPlan.Branch
		if in, ok := f.claim(runapp.KindAttempt); ok {
			rec, gerr := runs.Get(l.ctx(), seedPlan.Run.ID)
			must(t, "get seed run", gerr)
			must(t, "end seed run", stores.EndRun(l.ctx(), runapp.RunEndPlan{
				Run: rec, Lease: in.Lease, Outcome: rundomain.Completed(),
			}))
		}

		// Seed a card so Reset exercises real files DeleteIn.
		alphaRaw, err := domain.FormatCard(editCard("c-alpha"))
		must(t, "format alpha", err)
		must(t, "write alpha", treeWrite(l.ctx(), realCloud, f.owner, domain.GlobalCardsPrefix+"alpha.md", alphaRaw, ""))

		ctx, cancel := context.WithTimeout(l.ctx(), 20*time.Second)
		defer cancel()

		appendWithLease := func(br kernel.BranchID, lease kernel.LeaseRef, entries []wire.Entry) error {
			return l.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
				lst := actapp.Binder(l.act.Bind).Begin(tx)
				r := l.conv.Bind(tx, convapp.Listed{List: lst, Clock: l.clock})
				v, gerr := r.Branches().WriteView(txCtx, br)
				if gerr != nil {
					return gerr
				}
				if _, _, aerr := convapp.NewAppendEntries().Do(txCtx, r, br, v.Head, &lease, entries); aerr != nil {
					return aerr
				}
				return lst.Flush(txCtx)
			})
		}

		// Phase 1: Deterministically overlap a foreground Stores.EndRun on br with
		// a maintenance Stores.EndRun, proving concurrent completion stays deadlock-free.
		f.advance(domain.IdleDelay + time.Second)
		overlapPayload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal overlap", err)
		if out := f.svc.Maintain(ctx, workapp.AttemptInput{Payload: overlapPayload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("overlap Maintain = %+v, want Succeeded", out)
		}
		maintIn, ok := f.claim(runapp.KindAttempt)
		if !ok {
			t.Fatal("missing maintenance attempt for overlap test")
		}
		var maintP runapp.AttemptPayload
		must(t, "unmarshal maint payload", json.Unmarshal(maintIn.Payload, &maintP))
		maintRec, err := runs.Get(ctx, maintP.Run)
		must(t, "get maint run", err)
		must(t, "append maint reply", appendWithLease(maintRec.Branch, maintIn.Lease, []wire.Entry{aNode("Concurrent episode summary persisted.")}))

		fgOverlapID := kernel.RunID("r-fg-overlap-" + uniq())
		fgOverlapPlan := runapp.AdmissionPlan{
			Owner: f.owner, Tree: seedPlan.Tree, Branch: br, RootBranch: br,
			Key: rundomain.AdmitKey("fg-overlap-" + uniq()), Target: rundomain.ExistingBranch(br),
			Config: fgSnap, Message: &msg.Message{Role: "user", Content: "Concurrent turn."},
			Run: &rundomain.Record{
				ID: fgOverlapID, Owner: f.owner, Tree: seedPlan.Tree, Branch: br,
				Kind: rundomain.KindUser, Lineage: rundomain.Lineage{Root: fgOverlapID, RootBranch: br},
				Config: fgSnap, AdmittedAt: f.clock.Now(),
			},
		}
		fgOverlapPlan.Run.AdmitKey = fgOverlapPlan.Key
		_, err = stores.Admit(ctx, fgOverlapPlan)
		must(t, "admit overlap fg", err)
		fgIn, ok := f.claim(runapp.KindAttempt)
		if !ok {
			t.Fatal("missing foreground attempt for overlap test")
		}
		fgRec, err := runs.Get(ctx, fgOverlapID)
		must(t, "get fg run", err)

		startOverlap := make(chan struct{})
		overlapErrs := make(chan error, 2)
		go func() {
			<-startOverlap
			overlapErrs <- stores.EndRun(ctx, runapp.RunEndPlan{Run: fgRec, Lease: fgIn.Lease, Outcome: rundomain.Completed()})
		}()
		go func() {
			<-startOverlap
			overlapErrs <- stores.EndRun(ctx, runapp.RunEndPlan{Run: maintRec, Lease: maintIn.Lease, Outcome: rundomain.Completed()})
		}()
		close(startOverlap)
		for range 2 {
			if eerr := <-overlapErrs; eerr != nil {
				t.Fatalf("overlapping foreground/maintenance EndRun failed: %v", eerr)
			}
		}
		var epCount int
		must(t, "check no episode written", l.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			return query.Of(sn).QueryRow(`SELECT COUNT(*) FROM branch_episodes WHERE branch_id = ?`, string(br)).Scan(&epCount)
		}))
		if epCount != 0 {
			t.Fatalf("branch_episodes count = %d, want 0 (episode writes retired)", epCount)
		}

		// Phase 2: Full 4-chain chaos across Maintain, foreground/maintenance EndRun,
		// files.WriteEntry PathPolicy.Commit slotCheck, and Reset.
		var (
			errMu      sync.Mutex
			unexpected []error
		)
		recordErr := func(op string, e error) {
			if !isAllowedLockRaceErr(e) {
				errMu.Lock()
				unexpected = append(unexpected, errors.New(op+": "+e.Error()))
				errMu.Unlock()
			}
		}

		var wg sync.WaitGroup
		wg.Add(4)
		// Chain 1: Maintain (LockScope -> AdmitIn + lock-free ReadView settle).
		go func() {
			defer wg.Done()
			for range 4 {
				// Each dispatch derives its admission key from the clock. Distinct
				// maintenance passes must not reuse the previous pass's key.
				f.advance(time.Millisecond)
				if err := l.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
					r := memBind(tx)
					if err := r.V2.LockScope(f.owner, domain.DefaultScopeID); err != nil {
						return err
					}
					_, serr := r.V2.ScheduleBranchDue(f.owner, domain.DefaultScopeID, br, f.clock.Now())
					return serr
				}); err != nil {
					recordErr("schedule", err)
				}
				st := f.state()
				payload, merr := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: st.ResetEpoch})
				if merr != nil {
					recordErr("marshal", merr)
					continue
				}
				var cause error
				attempt := context.WithValue(ctx, maintainCauseKey{}, &cause)
				out := f.svc.Maintain(attempt, workapp.AttemptInput{Payload: payload})
				if out.Kind == workdomain.OutcomeFailed {
					if out.Retryable && out.Class == "error" && cause == app.ErrBusy {
						continue
					}
					recordErr("maintain", fmt.Errorf("class=%s retryable=%t cause=%v", out.Class, out.Retryable, cause))
				}
			}
		}()
		// Chain 2: End foreground and maintenance runs on the same source
		// branch while maintenance advances its extraction cursor.
		go func() {
			defer wg.Done()
			for i := range 3 {
				runID := kernel.RunID("r-fg-" + uniq())
				plan := runapp.AdmissionPlan{
					Owner: f.owner, Tree: seedPlan.Tree, Branch: br, RootBranch: br,
					Key: rundomain.AdmitKey("fg-race-" + uniq()), Target: rundomain.ExistingBranch(br),
					Config: fgSnap, Message: &msg.Message{Role: "user", Content: "Turn"},
					Run: &rundomain.Record{
						ID: runID, Owner: f.owner, Tree: seedPlan.Tree, Branch: br,
						Kind: rundomain.KindUser, Lineage: rundomain.Lineage{Root: runID, RootBranch: br},
						Config: fgSnap, AdmittedAt: f.clock.Now().Add(time.Duration(i) * time.Millisecond),
					},
				}
				plan.Run.AdmitKey = plan.Key
				if _, aerr := stores.Admit(ctx, plan); aerr != nil {
					recordErr("fg-admit", aerr)
					continue
				}
				for range 2 {
					in, ok := f.claim(runapp.KindAttempt)
					if !ok {
						break
					}
					var p runapp.AttemptPayload
					if uerr := json.Unmarshal(in.Payload, &p); uerr != nil {
						recordErr("attempt-payload", uerr)
						continue
					}
					rec, gerr := runs.Get(ctx, p.Run)
					if gerr != nil {
						recordErr("attempt-get", gerr)
						continue
					}
					if rec.Kind == rundomain.KindMemoryMaintenance {
						if aerr := appendWithLease(rec.Branch, in.Lease, []wire.Entry{aNode("Extracted episode summary.")}); aerr != nil {
							recordErr("maint-append", aerr)
						}
					}
					if eerr := stores.EndRun(ctx, runapp.RunEndPlan{
						Run: rec, Lease: in.Lease, Outcome: rundomain.Completed(),
					}); eerr != nil {
						recordErr("endrun", eerr)
					}
				}
			}
		}()
		// Chain 3a: Real files.WriteEntry with PathPolicy.Commit slotCheck.
		go func() {
			defer wg.Done()
			cardPath, perr := filesdomain.ParsePath(domain.CloudRoot + "/" + domain.GlobalCardsPrefix + "race.md")
			if perr != nil {
				recordErr("parse-path", perr)
				return
			}
			for range 4 {
				st := f.state()
				runID := st.ActiveRunID
				if runID == "" {
					runID = "r-stale"
				}
				pol, rerr := resolvePolicy(ctx, f.svc, loopapp.RunScopeReq{
					Owner: f.owner, Run: runID, Hidden: true,
					SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID,
				})
				if rerr != nil {
					recordErr("resolve-policy", rerr)
					continue
				}
				_, werr := writer.Do(ctx, filesapp.WriteRequest{
					Actor:     filesdomain.Actor{Owner: f.owner},
					Path:      cardPath,
					Data:      alphaRaw,
					MediaType: "text/markdown; charset=utf-8",
					Check:     pol.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: cardPath.String()}),
				})
				recordErr("files-write-slotcheck", werr)
			}
		}()
		// Chain 3b: Real Reset (memory_state -> files DeleteIn).
		go func() {
			defer wg.Done()
			for range 2 {
				recordErr("reset", f.svc.Reset(ctx, f.owner))
			}
		}()
		wg.Wait()

		if len(unexpected) > 0 {
			t.Fatalf("unexpected concurrent lock-chain errors: %v", unexpected)
		}
		finalSt := f.state()
		if finalSt.ResetEpoch < 1 {
			t.Fatalf("final ResetEpoch = %d, want >= 1 after Reset", finalSt.ResetEpoch)
		}
	})
}
