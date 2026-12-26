package app_test

import (
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	runworker "github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
	"sync"
	"testing"
	"time"
)

var migrations = []store.Migrations{
	workdata.Migrations(), conversationdata.Migrations(), executiondata.Migrations(),
	inboxdata.Migrations(), environmentdata.Migrations(), usagedata.Migrations(), modelsql.Migrations(), activitydata.Migrations(),
}

var spec = workdomain.KindSpec{MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
	Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}

// kinds gives run.attempt its WriterKey fence and every other kind its id.
func kinds(k workdomain.KindName) (workdomain.KindSpec, error) {
	s := spec
	s.FenceKey = func(id workdomain.ItemID, _ []byte) string { return "item:" + string(id) }
	switch k {
	case runapp.KindAttempt:
		s.FenceKey = func(_ workdomain.ItemID, p []byte) string { return runapp.AttemptFenceKey(p) }
	case toolsapp.KindAwait:
		s.FenceKey = func(_ workdomain.ItemID, p []byte) string { return toolsapp.AwaitFenceKey(p) }
	}
	return s, nil
}

func newDepsTTL(t *testing.T, db store.DB, ttl time.Duration) fx {
	return newDepsHooks(t, db, ttl, nil)
}

// newDepsHooks also registers terminal, which the caller may fill after
// the fx exist.
func newDepsHooks(t *testing.T, db store.DB, ttl time.Duration, terminal map[workdomain.KindName]workapp.TerminalHook) fx {
	return newDepsAs(t, db, terminal)
}

// fx is one process's Deps with the concrete stores under them, which the
// tests read directly.
type fx struct {
	runapp.Stores
	// DB is the store the Stores were taken from.
	DB           store.DB
	Runs         *runapp.Runs
	Conversation *conversationdata.Store
	ExecStore    *executiondata.Store
	Inbox        *inboxdata.Store
	Work         *workdata.Store
}

// newDepsAs is one process's stores, services and batcher on db. Every
// Deps on one db shares its process identity (one DB handle is one
// process); another process's holding is TakeOver's rows.
func newDepsAs(t *testing.T, db store.DB, terminal map[workdomain.KindName]workapp.TerminalHook) fx {
	t.Helper()
	clk := wallclock.Clock{}
	ws := workdata.New(db, workdata.Options{Kinds: kinds, Terminal: terminal})
	return newFx(t, db, clk, ws, executiondata.BatchOptions{})
}

// newFx builds the services on ws and the batcher with bo.
func newFx(t *testing.T, db store.DB, clk wallclock.Clock, ws *workdata.Store, bo executiondata.BatchOptions) fx {
	t.Helper()
	q := workapp.NewQueue(ws, clk)
	es, err := executiondata.New(db, bo)
	if err != nil {
		t.Fatal(err)
	}
	exec, err := execapp.New(execapp.Deps{Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(), Batcher: es.Batcher(), Tail: es, Hints: db.Hints(),
		Work: q, Clock: clk, Runs: es.Runs()})
	if err != nil {
		t.Fatal(err)
	}
	// t.Context is canceled before cleanup. Let the final flush finish before closing db.
	ctx := t.Context()
	var batch sync.WaitGroup
	batchErr := make(chan error, 1)
	batch.Go(func() { batchErr <- es.Batcher().Run(ctx) })
	t.Cleanup(func() {
		batch.Wait()
		if err := <-batchErr; err != nil {
			t.Errorf("batcher: %v", err)
		}
	})
	reg := wire.NewRegistry()
	conv, inbox := conversationdata.New(db, reg), inboxdata.New(db)
	runs := runapp.NewRuns(exec)
	return fx{DB: db, Stores: runapp.Stores{Tx: db, Leases: db.Leases(), Process: db.Process(), Hints: db.Hints(), Clock: clk, Conversation: convapp.NewService(conv.Bind, conv),
		Runs: runs, BindRuns: runs.Bind, Exec: exec, Inbox: inboxapp.NewService(inbox.Bind, inbox), Work: q,
		Env: environmentdata.Binder(db), EnvBranches: environmentdata.New(db).Branches,
		Activity: activitydata.New(db).Bind, Models: modelapp.NewRouter(nil, modelsql.NewRoutes(db), nil, nil, nil, nil, modelapp.UsageLog{}, false)},
		Runs: runs, Conversation: conv, ExecStore: es, Inbox: inbox, Work: ws}
}

// both runs fn on SQLite and, with TEST_DATABASE_DSN, PG.
func both(t *testing.T, fn func(t *testing.T, d fx)) { bothTTL(t, 30*time.Second, fn) }

// one runs fn on the single engine selected by matrix.One (PG when
// TEST_DATABASE_DSN is set, SQLite otherwise).
func one(t *testing.T, fn func(t *testing.T, d fx)) {
	t.Helper()
	matrix.FreshOne(t, migrations, func(t *testing.T, fresh func(*testing.T) store.DB) {
		fn(t, newDepsTTL(t, fresh(t), 30*time.Second))
	})
}

func bothTTL(t *testing.T, ttl time.Duration, fn func(t *testing.T, d fx)) {
	// Each case owns its database copy. No second instance is needed inside it.
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(*testing.T) store.DB) {
		fn(t, newDepsTTL(t, fresh(t), ttl))
	})
}

// giveUpHook is the run.attempt give-up Terminal hook on d's stores, as
// host registers it.
func giveUpHook(d fx) workapp.TerminalHook {
	a := runapp.NewAttempts(runapp.AttemptsDeps{Runs: d.Runs, Stores: d.Stores,
		BranchesIn: func(tx store.Tx) runapp.BranchReader { return convapp.BranchReads{R: d.Conversation.ReadBind(tx)} }})
	return runworker.GiveUpTerminal(a, a.ScopeIn)
}

func withRedos(t *testing.T, fn func(*testing.T, fx, *storetest.Redos)) {
	t.Helper()
	var redos storetest.Redos
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		fn(t, newDepsAs(t, db, nil), &redos)
	}, matrix.Wrap(redos.Wrap))
}

// Separate DB handles have separate pools, holders, hint listeners and batchers.
func pgProcesses(t *testing.T, n int, redos *storetest.Redos) []*rig {
	t.Helper()
	dsn := matrix.Storage(t, store.EnginePG, migrations)
	out := make([]*rig, n)
	for i := range n {
		db, err := pg.OpenWrapped(nil, redos.Wrap)(t.Context(), dsn, migrations)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Errorf("close: %v", err)
			}
		})
		out[i] = newRig(t, newDepsWired(t, db))
	}
	return out
}
