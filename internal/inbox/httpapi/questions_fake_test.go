package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/inbox/httpapi"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type qTestEnv struct {
	questions     map[domain.QuestionID]domain.Question
	presence      map[domain.PresenceKey]domain.Presence
	execs         map[kernel.ExecID]execdomain.Snapshot
	branches      map[kernel.BranchID]kernel.OwnerID
	clock         *logicalclock.Clock
	byBranchCalls int
	txCalls       int
}

func newQTestEnv(now time.Time) *qTestEnv {
	return &qTestEnv{
		questions: map[domain.QuestionID]domain.Question{},
		presence:  map[domain.PresenceKey]domain.Presence{},
		execs:     map[kernel.ExecID]execdomain.Snapshot{},
		branches:  map[kernel.BranchID]kernel.OwnerID{"b1": "o1", "b_bob": "o2"},
		clock:     logicalclock.New(now),
	}
}

func (e *qTestEnv) addQuestion(t *testing.T, spec domain.AskSpec, askedAt time.Time, engaged bool) domain.Question {
	t.Helper()
	id := domain.QuestionIDFor(spec.Run, spec.ToolCallID)
	q, err := domain.RestoreQuestion(domain.QuestionSnapshot{
		ID: id, Spec: spec, AskedAt: askedAt, AwayFrom: askedAt, Engaged: engaged,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.questions[id] = q
	parentID := kernel.ExecID(spec.Run)
	if _, ok := e.execs[parentID]; !ok {
		parent := kernel.ExecID("")
		if spec.Run != spec.RootRun {
			parent = kernel.ExecID(spec.RootRun)
		}
		e.execs[parentID] = execdomain.Snapshot{
			ID: parentID, Kind: execdomain.KindRun, Parent: parent, Root: kernel.ExecID(spec.RootRun),
			Placement: execdomain.Placement{Owner: spec.Owner, Branch: spec.Branch, RootRun: spec.RootRun},
			FenceKey:  kernel.WriterKey(spec.Branch), Work: workdomain.ItemID("w_" + string(spec.Run)),
			Delivery: execdomain.Foreground, State: execdomain.StateLive, StartedAt: askedAt,
		}
	}
	execID := app.QuestionExec(id)
	e.execs[execID] = execdomain.Snapshot{
		ID: execID, Kind: execdomain.KindQuestion, Parent: kernel.ExecID(spec.Run), Root: kernel.ExecID(spec.RootRun),
		Placement: execdomain.Placement{Owner: spec.Owner, Branch: spec.Branch, RootRun: spec.RootRun},
		FenceKey:  kernel.ExecFenceKey(execID), Delivery: execdomain.Foreground, State: execdomain.StateLive, StartedAt: askedAt,
	}
	return q
}

func (e *qTestEnv) mux(t *testing.T) *http.ServeMux {
	t.Helper()
	exec, err := execapp.New(execapp.Deps{
		Tx: qDB{e: e}, Bind: func(store.Tx) execapp.Unit { return qExecUnit{e} },
		Leases: qNoopLeases{}, Holds: qNoopHolds{}, Batcher: qNoopBatcher{}, Tail: qNoopTail{},
		Hints: qNoopHints{}, Work: qNoopWork{}, Clock: e.clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	actBind := actapp.Binder(func(store.Tx) actapp.Repos {
		return actapp.Repos{Entries: qActEntries{}, Receipts: qActReceipts{}, Trees: qActTrees{}, Publisher: qActPub{}}
	})
	qs := app.NewQuestions(app.QuestionDeps{
		Tx: qDB{e: e}, Process: qProc{}, Clock: e.clock, Activity: actBind, Exec: exec, Work: qWork{},
		Bind: func(store.Tx, app.FactSink) app.Repos {
			return app.Repos{Questions: qRepo{e: e}, Presence: qPresRepo{e: e}, Facts: qFacts{}}
		},
	})
	sessions := actapp.NewGetSessions(func(_ store.Snapshot, p actapp.SessionPage) ([]actapp.SessionEntry, error) {
		if e.branches[p.Branch] == p.Owner {
			return []actapp.SessionEntry{{Branch: p.Branch}}, nil
		}
		return nil, nil
	})
	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.UseCases{
		Questions: qs,
		Clock:     e.clock,
	}, actapp.NewBranchAccess(qDB{e: e}, sessions))
	return mux
}

type qDB struct {
	store.DB
	e *qTestEnv
}

func (d qDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	d.e.txCalls++
	return fn(ctx, fakeTx{})
}

func (d qDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	return fn(ctx, fakeTx{})
}

type qProc struct{}

func (qProc) StartedAlone() bool { return false }

type qFacts struct{}

func (qFacts) Publish(context.Context, app.Fact) error { return nil }

type qWork struct{}

func (qWork) EnqueueTx(context.Context, store.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "", false, nil
}
func (qWork) RescheduleTx(context.Context, store.Tx, workapp.ItemRef, time.Time) error { return nil }

type qRepo struct {
	app.QuestionRepo
	e *qTestEnv
}

func (r qRepo) Get(_ context.Context, id domain.QuestionID) (domain.Question, int64, error) {
	q, ok := r.e.questions[id]
	if !ok {
		return domain.Question{}, 0, app.ErrNotFound
	}
	return q, 1, nil
}

func (r qRepo) ByBranch(_ context.Context, b kernel.BranchID) ([]app.VersionedQuestion, error) {
	r.e.byBranchCalls++
	var out []app.VersionedQuestion
	for _, q := range r.e.questions {
		if q.Branch() == b || q.RootBranch() == b {
			out = append(out, app.VersionedQuestion{Question: q, Version: 1})
		}
	}
	return out, nil
}

func (r qRepo) ByRootRun(_ context.Context, o kernel.OwnerID, root kernel.RunID) ([]app.VersionedQuestion, error) {
	var out []app.VersionedQuestion
	for _, q := range r.e.questions {
		if q.Owner() == o && q.RootRun() == root {
			out = append(out, app.VersionedQuestion{Question: q, Version: 1})
		}
	}
	return out, nil
}

type qPresRepo struct {
	app.PresenceRepo
	e *qTestEnv
}

func (r qPresRepo) Get(_ context.Context, o kernel.OwnerID, root kernel.RunID) (domain.Presence, error) {
	k := domain.PresenceKey{Owner: o, RootRun: root}
	if p, ok := r.e.presence[k]; ok {
		return p, nil
	}
	return domain.NewPresence(k), nil
}

func (r qPresRepo) Put(_ context.Context, k domain.PresenceKey, l domain.Lease) error {
	r.e.presence[k] = domain.RestorePresence(k, []domain.Lease{l})
	return nil
}

type qExecUnit struct{ e *qTestEnv }

func (u qExecUnit) Executions() execapp.ExecutionRepo { return qExecRepo{e: u.e} }
func (u qExecUnit) EarlyStops() execapp.EarlyStopRepo { return nil }
func (u qExecUnit) Stream() execapp.StreamLog         { return nil }
func (u qExecUnit) Purges() execapp.PurgeStore        { return nil }
func (u qExecUnit) Runs() execapp.RunRepo             { return nil }
func (u qExecUnit) Tx() store.Tx                      { return fakeTx{} }
func (u qExecUnit) OnCommit(fn func())                { fn() }

type qExecRepo struct {
	execapp.ExecutionRepo
	e *qTestEnv
}

func (r qExecRepo) LockRoots(context.Context, []kernel.ExecID) error { return nil }

func (r qExecRepo) Get(_ context.Context, id kernel.ExecID) (*execdomain.Execution, execapp.Version, error) {
	sn, ok := r.e.execs[id]
	if !ok {
		return nil, 0, execapp.ErrNotFound
	}
	e, err := execdomain.Restore(sn)
	return e, 1, err
}

func (r qExecRepo) ByIDs(_ context.Context, ids []kernel.ExecID) ([]*execdomain.Execution, error) {
	var out []*execdomain.Execution
	for _, id := range ids {
		if sn, ok := r.e.execs[id]; ok {
			e, err := execdomain.Restore(sn)
			if err != nil {
				return nil, err
			}
			out = append(out, e)
		}
	}
	return out, nil
}

func (r qExecRepo) Save(_ context.Context, e *execdomain.Execution, _ execapp.Version, _ ...execdomain.Event) error {
	r.e.execs[e.ID()] = e.Snapshot()
	return nil
}

type (
	qNoopLeases  struct{ execapp.Leases }
	qNoopHolds   struct{}
	qNoopBatcher struct{ execapp.StreamBatcher }
	qNoopTail    struct{ execapp.Tail }
	qNoopHints   struct{ execapp.Hints }
	qNoopWork    struct{ execapp.Work }
	qActEntries  struct{ actapp.EntryRepo }
	qActReceipts struct{ actapp.ReceiptRepo }
	qActTrees    struct{ actapp.TreeRepo }
	qActPub      struct{ actapp.TreePublisher }
)

func (qNoopHolds) Hold(ctx context.Context, _ string) (context.Context, func()) {
	return ctx, func() {}
}
func (qNoopWork) WakeTx(context.Context, store.Tx, workapp.ItemRef, time.Time) error { return nil }
func (qNoopWork) VoidTx(context.Context, store.Tx, workapp.ItemRef) error            { return nil }
func (qNoopLeases) Forget(store.Tx, string) error                                    { return nil }
func (qNoopLeases) Release(store.Tx, kernel.LeaseRef) error                          { return nil }
func (qActEntries) Get(context.Context, kernel.BranchID) (actdomain.Entry, bool, error) {
	return actdomain.Entry{}, false, nil
}
func (qActEntries) ListByTree(context.Context, kernel.TreeID) ([]actdomain.Entry, error) {
	return nil, nil
}
func (qActPub) Changed(context.Context, kernel.OwnerID, kernel.TreeID) error { return nil }
