package app_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	execworker "github.com/mochyai/mochy/internal/execution/worker"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	runworker "github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/app/apptest"
	"github.com/mochyai/mochy/internal/tools/web"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// gatedWeb answers every fetch with its URL once release closes, or with
// the ctx's error when the call ends first.
type gatedWeb struct{ release chan struct{} }

func (g gatedWeb) Fetch(ctx context.Context, r web.FetchRequest) (web.FetchResponse, error) {
	select {
	case <-g.release:
		return web.FetchResponse{FinalURL: r.URL, Status: 200, ContentType: "text/plain", Body: []byte("page " + r.URL)}, nil
	case <-ctx.Done():
		return web.FetchResponse{}, ctx.Err()
	}
}

func (gatedWeb) Search(context.Context, web.SearchQuery) ([]web.SearchHit, error) { return nil, nil }

// localRig is one process as host wires it for in-process background
// calls: the real WebFetch, run's tools.await_local registration on a
// running ClaimLoop, execution's AttemptEnd hook and the give-up hook.
type localRig struct {
	fx
	cat  *toolsapp.Catalog
	web  gatedWeb
	reg  *workapp.Registry
	proc *workapp.Process
	// awaiting closes once the item's attempt awaits the call.
	awaiting chan struct{}
	// finished closes when the handler first returns; a retried attempt
	// runs it again.
	finished     chan struct{}
	finishedOnce sync.Once
}

func newLocalRig(t *testing.T, db store.DB) *localRig {
	t.Helper()
	clk := wallclock.Clock{}
	reg := workapp.NewRegistry()
	specOf := func(k workdomain.KindName) (workdomain.KindSpec, error) {
		if k == toolsapp.KindAwaitLocal {
			return reg.Spec(k)
		}
		return kinds(k)
	}
	ws := workdata.New(db, workdata.Options{Kinds: specOf})
	d := newFx(t, db, clk, ws, executiondata.BatchOptions{})
	ws.RegisterAttemptEnd(execworker.AttemptEnd(d.Exec, d.ExecStore))
	r := &localRig{web: gatedWeb{release: make(chan struct{})}, reg: reg,
		proc: workapp.NewProcess(db.Process(), workapp.Options{}), awaiting: make(chan struct{}), finished: make(chan struct{})}
	cat, err := toolsapp.RegisterTools(t.Context(), toolsapp.Deps{Clock: clk}, apptest.WebTools(nil, r.web))
	if err != nil {
		t.Fatal(err)
	}
	r.cat = cat
	await := func(ctx context.Context, sc toolrt.AwaitScope, def tool.Deferred, emit toolrt.Emitter) (toolrt.Outcome, error) {
		close(r.awaiting)
		return cat.AwaitCall(ctx, sc, def, emit)
	}
	awaits := runapp.NewAwaits(toolsapp.NewAwaitBackground(execapp.NewToolExecs(d.Exec), await, d.Exec), d.Stores)
	ws.RegisterTerminal(toolsapp.KindAwaitLocal, runworker.AwaitGivenUpTerminal(awaits, nil))
	for _, k := range runworker.Kinds(nil, nil, awaits, clk) {
		if k.Name == toolsapp.KindAwaitLocal {
			handle := k.Handler
			k.Handler = workapp.HandlerFunc(func(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
				defer r.finishedOnce.Do(func() { close(r.finished) })
				return handle.Handle(ctx, in)
			})
			if err := reg.Register(k); err != nil {
				t.Fatal(err)
			}
		}
	}
	attempt := workapp.RunAttempt{Items: ws, Clock: clk, Process: r.proc}
	d.Claim = workapp.ClaimLocal{Items: ws, Clock: clk, Kinds: reg, Process: r.proc, Attempt: attempt}
	r.fx = d
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		workapp.ClaimLoop{Items: ws, Hints: db.Hints(), Clock: clk, Kinds: reg, Process: r.proc, Attempt: attempt}.Run(ctx)
	}()
	t.Cleanup(func() {
		select {
		case <-r.web.release:
		default:
			close(r.web.release)
		}
		cancel()
		<-done
	})
	d.Exec.StopWatch().Start(ctx)
	return r
}

// moved runs WebFetch as call 0 of a new run, moves it to the background
// with send-now and records its receipt through the loop's write, which
// claims its tools.await_local item here.
func (r *localRig) moved(t *testing.T) (loopapp.Write, kernel.ExecID, workdomain.ItemID) {
	t.Helper()
	w, _ := claimed(t, r.fx, "1", time.Minute)
	rs := adopted(t, r.fx, &w, 1)
	rw := &rs[0]
	now := make(chan struct{})
	close(now)
	inv := toolrt.Invocation{Scope: toolrt.Scope{Owner: w.Owner, Run: w.Ref.Run, RunExec: w.Exec, Branch: w.Branch,
		Tree: w.Tree, Exec: rw.Exec, Pos: rw.Key.Pos(), Lease: &rw.ExecLease,
		Selection: tool.Selection{Mode: "agent", Groups: []string{toolsapp.GroupWeb}}, YieldNow: now},
		Name: toolsapp.ToolWebFetch, Args: `{"url":"https://e.x/slow"}`}
	o, err := r.cat.Execute(ctx, inv)
	if err != nil || o.Deferred == nil {
		t.Fatalf("WebFetch did not move: %+v, %v", o, err)
	}
	rw.Effect, rw.Node, rw.Deferred = loopapp.EffectBackground, result(w, *rw, "receipt", false), o.Deferred
	// The claim loop may not run yet: until it does the write yields.
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		_, err = writes(r.fx).RecordResults(ctx, w, rs)
		if !errors.Is(err, workapp.ErrNoLocalSlot) || time.Now().After(end) {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	it, _, err := r.Work.Get(ctx, workapp.RefKey(toolsapp.KindAwaitLocal, workdomain.DedupeKey(rw.Exec)))
	if err != nil {
		t.Fatal(err)
	}
	return w, rw.Exec, it.ID()
}

func (r *localRig) item(t *testing.T, id workdomain.ItemID) workdomain.ItemSnapshot {
	t.Helper()
	it, _, err := r.Work.Get(ctx, workapp.RefID(id))
	if err != nil {
		t.Fatal(err)
	}
	return it.Snapshot()
}

// until polls cond for up to five seconds.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A WebFetch moved to the background keeps running in this process; its
// item is claimed by this process in the Tx that moved it, so it is never
// Scheduled for another one, and its result is the call's own, delivered
// once as its task notice, which wakes the branch (old adoptBackground and
// finishBackground, TestBackgroundExplicitContinuesAndWakes).
func TestLocalCallDeliversItsResult(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		r := newLocalRig(t, db)
		w, exec, id := r.moved(t)
		s := r.item(t, id)
		if s.State != workdomain.Running || s.Attempt == nil || string(s.Attempt.Holder) != db.Process().Holder() {
			t.Fatalf("item %v; want Running under this process from the move's commit", s.State)
		}
		if e := execution(t, r.fx, exec); e.Delivery() != execdomain.Background || e.IsEnded() {
			t.Fatalf("exec %s ended %v; want a running background task", e.Delivery(), e.IsEnded())
		}
		clearWake(t, r.fx, branchWake(w))
		close(r.web.release)
		until(t, "the notice", func() bool { return len(notices(t, r.fx, w.Branch)) == 1 })
		ns := notices(t, r.fx, w.Branch)
		if c := ns[0].Content(); !strings.Contains(c.Text, "page https://e.x/slow") || c.Notice.Status != "completed" {
			t.Fatalf("notice %+v; want the page, completed", c)
		}
		if !wakeQueued(t, r.fx, branchWake(w)) {
			t.Fatal("the notice woke no run.wake")
		}
		until(t, "the item to end", func() bool { return r.item(t, id).State == workdomain.Succeeded })
		if e := execution(t, r.fx, exec); e.Outcome().Status != execdomain.Completed || e.State() != execdomain.StateDelivered {
			t.Fatalf("exec %+v %s; want completed and delivered", e.Outcome(), e.State())
		}
	})
}

// When the process holding a moved call dies, the call dies with it: the
// next claim takes its item over and, with one attempt, gives it up, so
// the call ends interrupted with the old notice in the Tx that ends it
// (old RecoverExpired with InterruptedExecutionNotice); the dead
// holder's late result writes nothing.
func TestLocalCallLostWithItsHolder(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		r := newLocalRig(t, db)
		w, exec, id := r.moved(t)
		s := r.item(t, id)
		crash(t, r.fx, workapp.AttemptInput{ItemID: id, Lease: s.Attempt.Lease})
		held, done := db.Process().Hold(ctx, s.FenceKey)
		defer done()
		spec, _ := r.reg.Spec(toolsapp.KindAwaitLocal)
		if _, err := r.Work.Acquire(held, id, time.Now(), spec); !errors.Is(err, workdomain.ErrTerminal) {
			t.Fatalf("takeover = %v; want the item given up", err)
		}
		lost := execdomain.LostOutcome(exec, "shell").Reason
		if e := execution(t, r.fx, exec); e.Outcome().Status != execdomain.Interrupted || e.Outcome().Reason != lost {
			t.Fatalf("end %+v; want interrupted with the old notice", e.Outcome())
		}
		ns := notices(t, r.fx, w.Branch)
		if len(ns) != 1 || ns[0].Content().Text != lost || ns[0].Content().Notice.Status != "interrupted" {
			t.Fatalf("notices %+v; want the interrupted notice once", ns)
		}
		close(r.web.release)
		select {
		case <-r.finished:
		case <-time.After(10 * time.Second):
			t.Fatal("the old holder did not finish")
		}
		if ns := notices(t, r.fx, w.Branch); len(ns) != 1 {
			t.Fatalf("the dead holder's result was delivered too: %d notices", len(ns))
		}
		if st := r.item(t, id).State; st != workdomain.Dead {
			t.Fatalf("item %v; want Dead", st)
		}
	})
}

// TaskStop on a moved call ends it: the call's ctx ends, it ends
// cancelled, and since TaskStop showed that end no notice repeats it; the
// client's cancel of the task is not the model reading the end, so it
// notifies.
func TestLocalCallStops(t *testing.T) {
	t.Parallel()
	for _, client := range []bool{false, true} {
		t.Run(fmt.Sprintf("client=%v", client), func(t *testing.T) {
			t.Parallel()
			matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
				r := newLocalRig(t, db)
				w, exec, id := r.moved(t)
				// The stop reaches the call once its attempt awaits it.
				<-r.awaiting
				var view execapp.TaskView
				var err error
				if client {
					view, err = r.Exec.StopTask(ctx, kernel.Principal{Owner: owner}, w.Tree, exec)
				} else {
					var shown execapp.TaskStopped
					shown, err = execapp.NewToolExecs(r.Exec).StopTask(ctx, execapp.ToolScope{Owner: owner, RunExec: w.Exec}, exec)
					view = shown.View
				}
				if err != nil || view.Status != string(execdomain.Cancelled) {
					t.Fatalf("stop = %+v, %v; want cancelled", view, err)
				}
				until(t, "the item to end", func() bool { return r.item(t, id).State.Terminal() })
				want := 0
				if client {
					want = 1
				}
				if ns := notices(t, r.fx, w.Branch); len(ns) != want {
					t.Fatalf("%d notices; want %d", len(ns), want)
				}
			})
		})
	}
}
