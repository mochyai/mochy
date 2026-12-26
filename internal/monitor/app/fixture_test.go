package app_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/app"
	monitordata "github.com/mochyai/mochy/internal/monitor/data"
	"github.com/mochyai/mochy/internal/monitor/domain"
	monitorworker "github.com/mochyai/mochy/internal/monitor/worker"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	runworker "github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func TestMain(m *testing.M) { os.Exit(matrix.Main(m)) }

var migrations = []store.Migrations{workdata.Migrations(), conversationdata.Migrations(), inboxdata.Migrations(),
	activitydata.Migrations(), monitordata.Migrations()}

// The ports the service is given satisfy the monitor's ports with run's
// and environment's own use cases.
var (
	_ app.Notifier = runapp.Stores{}
	_ app.Roots    = (*runapp.Runs)(nil)
	_ app.Targets  = (*envapp.ResolveWorld)(nil)
)

var (
	start         = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	owner         = kernel.OwnerID("o1")
	tree          = kernel.TreeID("t1")
	branch        = kernel.BranchID("b1")
	everyMinute   = int64(time.Minute / time.Millisecond)
	everyTenMin   = int64(10 * time.Minute / time.Millisecond)
	errTestFailed = errors.New("injected")
)

// fx is the monitor service on real stores of one engine: work, the
// conversation, inbox and activity it writes through, run's NotifyIn, a
// logical clock, and fakes for the world targets, the roots of sub-agents
// and the deferred releases. Branch b1 of tree t1 exists, and the fixture
// holds the lease its calls are fenced by.
type fx struct {
	t       *testing.T
	db      store.DB
	clock   *logicalclock.Clock
	work    *workdata.Store
	queue   *workapp.Queue
	reg     *workapp.Registry
	conv    *convapp.Service
	inbox   *inboxdata.Store
	act     actapp.Binder
	list    *activitydata.Store
	notify  *notifier
	roots   *roots
	targets *targets
	defers  *deferrer
	zones   *zones
	svc     *app.Service
	world   *memWorld
	lease   kernel.LeaseRef
}

// both runs fn on SQLite and, with TEST_DATABASE_DSN, PG.
func both(t *testing.T, fn func(t *testing.T, f *fx), opts ...matrix.Option) {
	t.Parallel()
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(*testing.T) store.DB) {
		fn(t, newFx(t, fresh(t)))
	}, opts...)
}

func newFx(t *testing.T, db store.DB) *fx {
	return newFxWith(t, db, func(d app.Deps) app.Deps { return d })
}

// newFxWith is newFx with the service's Deps adjusted by with.
func newFxWith(t *testing.T, db store.DB, with func(app.Deps) app.Deps) *fx {
	t.Helper()
	list := activitydata.New(db)
	f := &fx{t: t, db: db, clock: logicalclock.New(start), reg: workapp.NewRegistry(), act: list.Bind, list: list,
		roots: &roots{top: map[kernel.BranchID]struct {
			b    kernel.BranchID
			tree kernel.TreeID
		}{}}, defers: &deferrer{}, zones: &zones{}, world: newWorld("w1")}
	f.targets = &targets{worlds: map[execenv.Ref]*memWorld{f.world.ref: f.world}}
	terminal := map[workdomain.KindName]workapp.TerminalHook{}
	f.work = workdata.New(db, workdata.Options{Kinds: f.reg.Spec, Terminal: terminal})
	f.queue = workapp.NewQueue(f.work, f.clock)
	conv, inbox := conversationdata.New(db, wire.NewRegistry()), inboxdata.New(db)
	f.conv, f.inbox = convapp.NewService(conv.Bind, conv), inbox
	inboxSvc := inboxapp.NewService(inbox.Bind, inbox)
	stores := runapp.Stores{Tx: db, Leases: db.Leases(), Process: db.Process(), Hints: db.Hints(), Clock: f.clock,
		Conversation: f.conv, Inbox: inboxSvc, Work: f.queue, Activity: f.act}
	f.notify = &notifier{real: stores}
	f.svc = app.New(with(app.Deps{DB: db, Bind: monitordata.Bind, ReadBind: monitordata.ReadBind, Work: f.queue, Conv: f.conv,
		Inbox: inboxSvc, Activity: f.act, Notify: f.notify, Roots: f.roots, Targets: f.targets, Zones: f.zones, Deferrer: f.defers, Clock: f.clock}))
	for _, k := range monitorworker.Kinds(f.svc, f.clock) {
		if err := f.reg.Register(k); err != nil {
			t.Fatal(err)
		}
	}
	// A notice enqueues run.wake; it is registered for its spec only, as
	// these tests never run it.
	for _, k := range runworker.Kinds(nil, nil, nil, f.clock) {
		if k.Name == runapp.KindWake {
			if err := f.reg.Register(k); err != nil {
				t.Fatal(err)
			}
		}
	}
	for k, h := range monitorworker.Terminal(f.svc) {
		terminal[k] = h
	}
	f.openRoot(tree, branch)
	f.lease = f.acquireLease("call-lease")
	return f
}

// acquireLease takes the lease key for the rest of the test.
func (f *fx) acquireLease(key string) kernel.LeaseRef {
	f.t.Helper()
	held, done := f.db.Process().Hold(f.ctx(), key)
	f.t.Cleanup(done)
	var lease kernel.LeaseRef
	err := f.db.InTx(held, func(_ context.Context, tx store.Tx) (err error) {
		lease, err = f.db.Leases().Acquire(tx, key)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return lease
}

func (f *fx) ctx() context.Context { return f.t.Context() }

// inTx runs fn in one Tx with a Listing and conversation's Repos on it.
func (f *fx) inTx(fn func(ctx context.Context, tx store.Tx, r convapp.Repos) error) {
	f.t.Helper()
	err := f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
		l := f.act.Begin(tx)
		if err := fn(ctx, tx, f.conv.Bind(tx, convapp.Listed{List: l, Clock: f.clock})); err != nil {
			return err
		}
		return l.Flush(ctx)
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// openRoot makes tree tr with its root branch b.
func (f *fx) openRoot(tr kernel.TreeID, b kernel.BranchID) {
	f.t.Helper()
	f.inTx(func(ctx context.Context, _ store.Tx, r convapp.Repos) error {
		return convapp.NewOpenRoot().Do(ctx, r, owner, tr, b, f.clock.Now())
	})
}

// deleteBranch deletes b as a user's delete does.
func (f *fx) deleteBranch(b kernel.BranchID) {
	f.t.Helper()
	f.inTx(func(ctx context.Context, _ store.Tx, r convapp.Repos) error {
		site, err := convapp.LockDeleteIn(ctx, r, owner, b)
		if err != nil {
			return err
		}
		_, err = convapp.DeleteBranchIn(ctx, r, site, nil, f.clock.Now())
		return err
	})
}

// subAgent makes b of tree tr a sub-agent under the user's conversation
// b1 of t1.
func (f *fx) subAgent(tr kernel.TreeID, b kernel.BranchID) {
	f.openRoot(tr, b)
	f.roots.under(b, branch, tree)
}

// in is a Monitor call exec on b1 under the fixture's lease with the world
// and req.
func (f *fx) in(exec string, req domain.Request) app.CreateInput {
	return app.CreateInput{Owner: owner, Branch: branch, Tree: tree, Exec: kernel.ExecID(exec), Lease: f.lease,
		World: f.world, Request: req}
}

// create creates a monitor or fails the test.
func (f *fx) create(in app.CreateInput) domain.Monitor {
	f.t.Helper()
	m, err := f.svc.Create(f.ctx(), in)
	if err != nil {
		f.t.Fatalf("create %s: %v", in.Exec, err)
	}
	return m
}

// every is a recurring monitor on interval ms; command is optional.
func every(ms int64, command string) domain.Request {
	r := domain.Request{Description: "watch", Prompt: "look at it", IntervalMS: &ms}
	if command != "" {
		r.Command = &command
	}
	return r
}

// once is a one-time monitor at t; command is optional.
func once(t time.Time, command string) domain.Request {
	at := t.Format(time.RFC3339)
	r := domain.Request{Description: "remind", Prompt: "do it", At: &at}
	if command != "" {
		r.Command = &command
	}
	return r
}

func ptr[T any](v T) *T { return &v }

// row is the monitor id as stored.
func (f *fx) row(id domain.ID) domain.Monitor {
	f.t.Helper()
	var m domain.Monitor
	err := f.db.Read(f.ctx(), func(_ context.Context, h store.Snapshot) (err error) {
		m, err = monitordata.ReadBind(h).Get(id)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

// kinds are the monitor's item kinds the fixture claims.
var kinds = []workdomain.KindName{domain.KindFire, domain.KindStream}

// item is the monitor's live item, of either kind.
func (f *fx) item(id domain.ID) *workdomain.Item {
	f.t.Helper()
	for _, k := range kinds {
		live, _, err := f.work.Get(f.ctx(), workapp.RefKey(k, workdomain.DedupeKey(domain.WorkKey(id))))
		if err == nil {
			return &live
		}
		if !errors.Is(err, workapp.ErrNotFound) {
			f.t.Fatalf("monitor %s item: %v", id, err)
		}
	}
	f.t.Fatalf("monitor %s has no live item", id)
	return nil
}

// noLiveItem asserts the monitor's item has ended.
func (f *fx) noLiveItem(id domain.ID) {
	f.t.Helper()
	for _, k := range kinds {
		_, _, err := f.work.Get(f.ctx(), workapp.RefKey(k, workdomain.DedupeKey(domain.WorkKey(id))))
		if !errors.Is(err, workapp.ErrNotFound) {
			f.t.Fatalf("monitor %s still has a live %s item: %v", id, k, err)
		}
	}
}

// version is the list version of tree tr, which a TaskChanged moves.
func (f *fx) version(tr kernel.TreeID) kernel.Seq {
	f.t.Helper()
	stamps, err := f.list.Stamps(f.ctx(), owner)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, s := range stamps {
		if s.Tree == tr {
			return s.Version
		}
	}
	return 0
}

// to moves the clock to t.
func (f *fx) to(t time.Time) { f.clock.AdvanceTo(t) }

// claim acquires a due monitor item; ok is false when none is due.
func (f *fx) claim() (workapp.AttemptInput, bool) {
	f.t.Helper()
	r, err := f.work.Candidates(f.ctx(), kinds, f.clock.Now(), 100)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, v := range append(r.Takeovers, r.Due...) {
		return f.acquire(v.ID), true
	}
	return workapp.AttemptInput{}, false
}

// takeOver acquires the one monitor item this process holds Running with
// no attempt left on it, as a Resync takes its orphans over.
func (f *fx) takeOver() workapp.AttemptInput {
	f.t.Helper()
	page, err := f.work.Orphans(f.ctx(), kinds, nil, workapp.OrphanCursor{}, 256)
	if err != nil {
		f.t.Fatal(err)
	}
	if len(page.Views) != 1 {
		f.t.Fatalf("%d orphaned items, want 1", len(page.Views))
	}
	return f.acquire(page.Views[0].ID)
}

// acquire starts an attempt of the item id, holding its fence key.
func (f *fx) acquire(id workdomain.ItemID) workapp.AttemptInput {
	f.t.Helper()
	it, _, err := f.work.Get(f.ctx(), workapp.RefID(id))
	if err != nil {
		f.t.Fatal(err)
	}
	spec, _ := f.reg.Spec(it.Kind())
	held, done := f.db.Process().Hold(f.ctx(), it.FenceKey())
	in, err := f.work.Acquire(held, id, f.clock.Now(), spec)
	if err != nil {
		done()
		f.t.Fatalf("acquire: %v", err)
	}
	f.t.Cleanup(done)
	in.Yield = make(chan struct{})
	return in
}

// end records out as the attempt's end, as the attempt runner does; an
// attempt its handler already ended is superseded.
func (f *fx) end(in workapp.AttemptInput, out workdomain.Outcome) {
	f.t.Helper()
	spec, _ := f.reg.Spec(in.Kind)
	_, err := f.work.End(f.ctx(), in.No, in.Lease, out, f.clock.Now(), spec)
	if err != nil && !errors.Is(err, workdomain.ErrStaleAttempt) && !errors.Is(err, store.ErrLeaseLost) {
		f.t.Fatalf("end: %v", err)
	}
}

// fire claims the due item and runs one attempt of it on ctx.
func (f *fx) fireOn(ctx context.Context) workdomain.Outcome {
	f.t.Helper()
	in, ok := f.claim()
	if !ok {
		f.t.Fatal("no monitor item is due")
	}
	return f.attempt(ctx, in)
}

func (f *fx) fire() workdomain.Outcome { f.t.Helper(); return f.fireOn(f.ctx()) }

// attempt runs in to its end.
func (f *fx) attempt(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	f.t.Helper()
	reg, _ := f.reg.Lookup(in.Kind)
	out := reg.Handler.Handle(ctx, in)
	f.end(in, out)
	return out
}

// drain runs every due item, and those they leave due, to its end.
func (f *fx) drain() {
	f.t.Helper()
	for {
		in, ok := f.claim()
		if !ok {
			return
		}
		f.attempt(f.ctx(), in)
	}
}

// fireAt moves the clock to the monitor's next tick and runs it.
func (f *fx) fireAt(id domain.ID) workdomain.Outcome {
	f.t.Helper()
	f.to(f.row(id).NextAt)
	return f.fire()
}

// notices are the monitor notices pending on b.
func (f *fx) notices(b kernel.BranchID) []inboxdomain.Item {
	f.t.Helper()
	items, err := f.inbox.Pending(f.ctx(), b)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []inboxdomain.Item
	for _, it := range items {
		if it.Kind() == inboxdomain.TaskNotice && it.Content().Notice.Monitor != nil {
			out = append(out, it)
		}
	}
	return out
}

// tick is the key of m's tick at at.
func tick(m domain.Monitor, at time.Time) execenv.StartKey {
	return execenv.StartKey(domain.TickKey(m.ID, at))
}

// wantOutcome checks a handler's outcome kind and, when next is set, its
// Next.
func wantOutcome(t *testing.T, out workdomain.Outcome, kind workdomain.OutcomeKind, next *time.Time) {
	t.Helper()
	switch {
	case out.Kind != kind:
		t.Fatalf("outcome %+v, want kind %v", out, kind)
	case next == nil && out.Next != nil:
		t.Fatalf("outcome next %v, want none", *out.Next)
	case next != nil && (out.Next == nil || !out.Next.Equal(*next)):
		t.Fatalf("outcome next %v, want %v", out.Next, *next)
	}
}
