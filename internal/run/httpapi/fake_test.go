package httpapi_test

import (
	"context"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	msgwire "github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var migrations = []store.Migrations{
	workdata.Migrations(), conversationdata.Migrations(), executiondata.Migrations(),
	inboxdata.Migrations(), environmentdata.Migrations(), usagedata.Migrations(), modelsql.Migrations(), activitydata.Migrations(),
}

// kinds gives run.attempt its WriterKey fence and every other kind its id.
func kinds(k workdomain.KindName) (workdomain.KindSpec, error) {
	s := workdomain.KindSpec{MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
		Backoff:  workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
		FenceKey: func(id workdomain.ItemID, _ []byte) string { return "item:" + string(id) }}
	if k == app.KindAttempt {
		s.FenceKey = func(_ workdomain.ItemID, p []byte) string { return app.AttemptFenceKey(p) }
	}
	return s, nil
}

// world is run's use cases on one process's real stores, with the stop
// path's execution and inbox narrowed to fakes: claimed turns
// were queued and delivered, so a stop by their key finds ErrTurnQueued,
// then ErrReceiptDelivered; stopped records the execs a stop reached.
type world struct {
	app.Stores
	// DB is the store the Stores were taken from.
	DB      store.DB
	runs    *app.Runs
	conv    *conversationdata.Store
	inbox   *inboxdata.Store
	work    *workdata.Store
	mu      sync.Mutex
	claimed map[domain.AdmitKey]bool
	stopped []kernel.ExecID
}

func newWorld(t *testing.T, db store.DB) *world {
	t.Helper()
	clk := wallclock.Clock{}
	ws := workdata.New(db, workdata.Options{Kinds: kinds})
	q := workapp.NewQueue(ws, clk)
	es, err := executiondata.New(db, executiondata.BatchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	exec, err := execapp.New(execapp.Deps{Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(),
		Batcher: es.Batcher(), Tail: es, Hints: db.Hints(), Work: q, Clock: clk, Runs: es.Runs()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var batch sync.WaitGroup
	batchErr := make(chan error, 1)
	batch.Go(func() { batchErr <- es.Batcher().Run(ctx) })
	t.Cleanup(func() {
		cancel()
		batch.Wait()
		if err := <-batchErr; err != nil {
			t.Errorf("batcher: %v", err)
		}
	})
	reg := msgwire.NewRegistry()
	conv, inbox := conversationdata.New(db, reg), inboxdata.New(db)
	runs := app.NewRuns(exec)
	return &world{DB: db, Stores: app.Stores{Tx: db, Leases: db.Leases(), Process: db.Process(), Hints: db.Hints(), Clock: clk, Conversation: convapp.NewService(conv.Bind, conv),
		Runs: runs, BindRuns: runs.Bind, Exec: exec, Inbox: inboxapp.NewService(inbox.Bind, inbox),
		Work: q, Env: environmentdata.Binder(db), Activity: activitydata.New(db).Bind},
		runs: runs, conv: conv, inbox: inbox, work: ws, claimed: map[domain.AdmitKey]bool{}}
}

// seed opens tree t1 with branch b1 holding a user and an assistant node,
// branch b2 of tree t2 holding only a user node, and deleted branch gone of
// tree t3.
func (w *world) seed(t *testing.T) {
	t.Helper()
	w.open(t, "t1", "b1", userNode("n1"), msgwire.Node{ID: "n2", Role: msgwire.RoleAssistant,
		Parts: msgwire.Parts{msgwire.Text{Text: "ok"}}})
	w.open(t, "t2", "b2", userNode("n3"))
	w.open(t, "t3", "gone", userNode("n4"))
	if _, err := app.NewDeleteBranch(w.DeleteDeps()).Do(context.Background(), "o1", "gone"); err != nil {
		t.Fatal(err)
	}
}

// open opens o1's tree with branch b holding nodes, written as a run would:
// under the branch's writer key, released again so the runs the test admits
// can take it.
func (w *world) open(t *testing.T, tree kernel.TreeID, b kernel.BranchID, nodes ...msgwire.Node) {
	t.Helper()
	err := w.Loop().InTx(context.Background(), func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		repos := w.Conversation.Bind(tx, convapp.Listed{List: l, Clock: w.Clock})
		if err := convapp.NewOpenRoot().Do(ctx, repos, "o1", tree, b, time.Now()); err != nil {
			return err
		}
		v, err := repos.Branches().WriteView(ctx, b)
		if err != nil {
			return err
		}
		lease, err := storetest.Take(t, w.DB, tx, kernel.WriterKey(b))
		if err != nil {
			return err
		}
		if _, _, err = w.Loop().AppendEntries(ctx, l, b, v.Head, &lease, loopapp.NodeEntries(nodes)); err != nil {
			return err
		}
		return w.DB.Leases().Release(tx, lease)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func userNode(id kernel.NodeID) msgwire.Node {
	return msgwire.Node{ID: id, Role: msgwire.RoleUser, Parts: msgwire.Parts{msgwire.Text{Text: "q"}}}
}

// config is the resolved snapshot every admission freezes.
type config struct{}

func (config) Resolve(context.Context, kernel.OwnerID, kernel.BranchID, *app.AgentSelection) (domain.ConfigSnapshot, error) {
	return domain.ConfigSnapshot{Body: []byte(`{"v":1}`), Mode: agentdomain.ModeAgent}, nil
}

func (c config) ResolveWithLast(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, last *domain.Record) (domain.ConfigSnapshot, error) {
	if last != nil {
		return last.Config, nil
	}
	return c.Resolve(ctx, o, b, nil)
}

// images allows every key and lets every model take images: the routes'
// tests send no stored image.
type images struct{}

func (images) Allowed(context.Context, kernel.OwnerID, string) (bool, error) { return true, nil }

func (images) ProbeImage(context.Context, kernel.OwnerID, string) (filesapp.ImageProbe, error) {
	return filesapp.ImageProbe{Format: "png", MIME: "image/png", Width: 16, Height: 16}, nil
}

func (images) VerifyFileIDTarget(context.Context, kernel.OwnerID, filesapp.FileShareTarget) error {
	return nil
}

func (images) ProbeFileIDImage(context.Context, kernel.OwnerID, filesapp.FileShareTarget) (filesapp.ImageProbe, error) {
	return filesapp.ImageProbe{Format: "png", MIME: "image/png", Width: 16, Height: 16}, nil
}

func (images) ShareFileIDs(context.Context, store.Tx, kernel.OwnerID, []filesapp.FileShareTarget) error {
	return nil
}

func (images) Capabilities(context.Context, kernel.OwnerID, modeldomain.ModelID) (modelapp.Capabilities, error) {
	return modelapp.Capabilities{Out: []modeldomain.Modality{modeldomain.ModalityText}, SupportsTools: true}, nil
}

func (images) List(context.Context, kernel.OwnerID) ([]modelapp.ModelEntry, error) { return nil, nil }

// end ends run id with outcome o under its attempt's lease.
func (w *world) end(t *testing.T, id kernel.RunID, o execdomain.Outcome) {
	t.Helper()
	ctx := context.Background()
	it, _, err := w.work.Get(ctx, workapp.RefKey(app.KindAttempt, workdomain.DedupeKey(id)))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := kinds(app.KindAttempt)
	held, done := w.DB.Process().Hold(ctx, it.FenceKey())
	t.Cleanup(done)
	in, err := w.work.Acquire(held, it.ID(), time.Now(), s)
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.runs.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if o.Status == execdomain.Completed {
		w.answer(t, r.Branch, id, in.Lease)
	}
	if err := w.EndRun(ctx, app.RunEndPlan{Run: r, Lease: in.Lease, Outcome: o}); err != nil {
		t.Fatal(err)
	}
}

// answer appends run's answer to b under lease, as a completed run has.
func (w *world) answer(t *testing.T, b kernel.BranchID, run kernel.RunID, lease kernel.LeaseRef) {
	t.Helper()
	n := msgwire.Node{ID: kernel.NodeID("a-" + string(run)), Role: msgwire.RoleAssistant,
		Origin: msgwire.Origin{Run: run}, Parts: msgwire.Parts{msgwire.Text{Text: "done"}}}
	err := w.Loop().InTx(context.Background(), func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		if err := w.DB.Leases().Check(tx, lease); err != nil {
			return err
		}
		_, err := w.Loop().AppendAtHead(ctx, l, b, lease, []msgwire.Node{n})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// turns is inbox's WithdrawItem: a claimed turn is delivered, any other
// is not found.
type turns struct{ *world }

func (w turns) Do(_ context.Context, p kernel.Principal, id inboxdomain.ItemID) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for k := range w.claimed {
		if inboxdomain.ItemIDFor(p.Owner, inboxdomain.IdempotencyKey(k)) == id {
			return inboxdomain.ErrItemClaimed
		}
	}
	return inboxapp.ErrNotFound
}

// stopper is execution's Cancel: the root of a claimed turn's key was
// claimed by a queue-only admission.
type stopper struct{ *world }

func (w stopper) Cancel(_ context.Context, c execapp.CancelCmd) (execapp.CancelResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for k := range w.claimed {
		if domain.UserRootExec(c.Owner, k) == c.ID {
			return execapp.CancelResult{}, execapp.ErrStartClaimed
		}
	}
	w.stopped = append(w.stopped, c.ID)
	return execapp.CancelResult{}, nil
}
