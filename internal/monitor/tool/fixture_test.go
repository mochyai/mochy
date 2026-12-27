package tool_test

import (
	"context"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/app"
	monitordata "github.com/mochyai/mochy/internal/monitor/data"
	"github.com/mochyai/mochy/internal/monitor/domain"
	monitortool "github.com/mochyai/mochy/internal/monitor/tool"
	monitorworker "github.com/mochyai/mochy/internal/monitor/worker"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

func TestMain(m *testing.M) { os.Exit(matrix.Main(m)) }

var migrations = []store.Migrations{workdata.Migrations(), conversationdata.Migrations(),
	activitydata.Migrations(), monitordata.Migrations()}

var start = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

// fx is the monitor tools and TaskStop in one catalog over the monitor
// service on real stores of one engine. Every tree it opens is a user's
// conversation of its own, so a branch's root is itself.
type fx struct {
	t     *testing.T
	db    store.DB
	clock *logicalclock.Clock
	conv  *convapp.Service
	act   actapp.Binder
	svc   *app.Service
	cat   *toolsapp.Catalog
	// world is what every monitor's target opens to.
	world *outputWorld
}

// calls numbers the tool calls of the package, so each has an exec and a
// lease of its own whatever fixture or store it runs on.
var calls atomic.Int64

// both runs fn on SQLite and, with TEST_DATABASE_DSN, PG.
func both(t *testing.T, fn func(t *testing.T, f *fx)) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) { fn(t, newFx(t, db)) })
}

func newFx(t *testing.T, db store.DB) *fx {
	t.Helper()
	reg := workapp.NewRegistry()
	clock := logicalclock.New(start)
	conv := conversationdata.New(db, wire.NewRegistry())
	f := &fx{t: t, db: db, clock: clock, conv: convapp.NewService(conv.Bind, conv), act: activitydata.New(db).Bind,
		world: &outputWorld{}}
	queue := workapp.NewQueue(workdata.New(db, workdata.Options{Kinds: reg.Spec}), clock)
	f.svc = app.New(app.Deps{DB: db, Bind: monitordata.Bind, ReadBind: monitordata.ReadBind, Work: queue, Conv: f.conv, Activity: f.act,
		Roots: selfRoots{}, Targets: f.world, Zones: userZone("Asia/Shanghai"), Clock: clock})
	for _, k := range monitorworker.Kinds(f.svc, f.clock) {
		if err := reg.Register(k); err != nil {
			t.Fatal(err)
		}
	}
	tools := append(monitortool.Tools(f.svc), toolsapp.GeneralTools(toolsapp.GeneralDeps{TaskStopper: monitortool.Stopper{Svc: f.svc}})...)
	cat, err := toolsapp.RegisterTools(t.Context(), toolsapp.Deps{Clock: clock}, tools)
	if err != nil {
		t.Fatal(err)
	}
	f.cat = cat
	return f
}

// selfRoots finds every branch to be its own user's conversation.
// userZone is every user's time zone.
type userZone string

func (z userZone) TimeZone(context.Context, kernel.OwnerID) (string, error) { return string(z), nil }

type selfRoots struct{}

func (selfRoots) Root(_ context.Context, b kernel.BranchID, tree kernel.TreeID) (kernel.BranchID, kernel.TreeID, error) {
	return b, tree, nil
}

// refWorld is a world already open at ref: what a call's world is once its
// first operation opened it. The monitor tools only read its Ref.
type refWorld struct {
	execenv.World
	ref execenv.Ref
}

func (w refWorld) Ref() execenv.Ref { return w.ref }

var pinned = refWorld{ref: execenv.Ref{Provider: "fake", Handle: "w1"}}

// open makes tree tr with its root branch b for owner o.
func (f *fx) open(o kernel.OwnerID, tr kernel.TreeID, b kernel.BranchID) {
	f.t.Helper()
	err := f.db.InTx(f.t.Context(), func(ctx context.Context, tx store.Tx) error {
		l := f.act.Begin(tx)
		if err := convapp.NewOpenRoot().Do(ctx, f.conv.Bind(tx, convapp.Listed{List: l, Clock: f.clock}), o, tr, b, f.clock.Now()); err != nil {
			return err
		}
		return l.Flush(ctx)
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// scope is a call in owner o's tree tr on branch b, with a lease of its
// own, the shell group selected and no world.
func (f *fx) scope(o kernel.OwnerID, tr kernel.TreeID, b kernel.BranchID) toolrt.Scope {
	f.t.Helper()
	n := strconv.FormatInt(calls.Add(1), 10)
	key := "call-lease-" + n
	held, done := f.db.Process().Hold(f.t.Context(), key)
	f.t.Cleanup(done)
	var lease kernel.LeaseRef
	err := f.db.InTx(held, func(_ context.Context, tx store.Tx) (err error) {
		lease, err = f.db.Leases().Acquire(tx, key)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return toolrt.Scope{Owner: o, Tree: tr, Branch: b, Run: "r1", Exec: kernel.ExecID("x-call-" + n),
		Lease: &lease, Selection: tool.Selection{Mode: "agent", Groups: []string{toolsapp.GroupShell}}}
}

// exec runs the tool name with args in sc through the catalog.
func (f *fx) exec(sc toolrt.Scope, name, args string) toolrt.Outcome {
	f.t.Helper()
	out, err := f.cat.Execute(f.t.Context(), toolrt.Invocation{Name: name, Scope: sc, Args: args})
	if err != nil {
		f.t.Fatalf("%s %s: %v", name, args, err)
	}
	return out
}

// text is the outcome's one text part.
func text(t *testing.T, o toolrt.Outcome) string {
	t.Helper()
	if o.Result == nil || len(o.Result.Parts) != 1 {
		t.Fatalf("outcome %+v has no single text part", o)
	}
	return o.Result.Parts[0].Text
}

// ok is the text of an outcome that must not be an error.
func ok(t *testing.T, o toolrt.Outcome) string {
	t.Helper()
	s := text(t, o)
	if o.IsError {
		t.Fatalf("error result %s", s)
	}
	return s
}

// end ends the monitor id for a reason other than a stop.
func (f *fx) end(id string, reason domain.EndReason) {
	f.t.Helper()
	err := f.db.InTx(f.t.Context(), func(_ context.Context, tx store.Tx) error {
		_, ended, err := monitordata.Bind(tx).End(domain.ID(id), reason, f.clock.Now())
		if err == nil && !ended {
			f.t.Errorf("monitor %s was not active", id)
		}
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// list is every monitor of owner o in tree tr, as the store has them.
func (f *fx) list(o kernel.OwnerID, tr kernel.TreeID) []domain.Monitor {
	f.t.Helper()
	ms, err := f.svc.List(f.t.Context(), domain.Reach{Owner: o, Tree: tr})
	if err != nil {
		f.t.Fatal(err)
	}
	return ms
}
