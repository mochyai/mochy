//go:build darwin || linux

package wiretest

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/mochyai/mochy/internal/host/wire"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// killCounter counts the Kills that reach a world's processes.
type killCounter struct{ n atomic.Int32 }

type countingWorld struct {
	execenv.World
	k *killCounter
}

func (w countingWorld) Process() execenv.Process { return countingProcess{w.World.Process(), w.k} }

type countingProcess struct {
	execenv.Process
	k *killCounter
}

func (p countingProcess) Kill(ctx context.Context, key execenv.StartKey, grace time.Duration) error {
	p.k.n.Add(1)
	return p.Process.Kill(ctx, key, grace)
}

type countingWorlds struct {
	p *fake.Provisioner
	k *killCounter
}

func (w countingWorlds) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	world, err := w.p.Open(ctx, ref)
	if err != nil {
		return nil, err
	}
	return countingWorld{world, w.k}, nil
}

// shellRig is a real Shell over a fake world whose Kills are counted.
type shellRig struct {
	cat   *toolsapp.Catalog
	world execenv.World
	kills *killCounter
	round int
}

func newShellRig(t *testing.T) *shellRig {
	t.Helper()
	b := fake.NewBackend(t.TempDir())
	p := b.New()
	ref, err := p.Ensure(t.Context(), "w", execenv.Spec{Owner: "o1", Label: "t"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), ref) })
	k := &killCounter{}
	worlds := countingWorlds{b.New(), k}
	w, err := worlds.Open(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	clock := logicalclock.New(time.Now())
	cat, err := toolsapp.RegisterTools(t.Context(), toolsapp.Deps{Clock: clock, Worlds: worlds},
		toolsapp.GeneralTools(toolsapp.GeneralDeps{Reads: unread{}, Clock: clock}))
	if err != nil {
		t.Fatal(err)
	}
	return &shellRig{cat: cat, world: w, kills: k}
}

// shell is a foreground exec_command call of cmd, or one that goes to the
// background at once (a send-now before it started).
func (r *shellRig) shell(cmd string, background bool) toolrt.Invocation {
	r.round++
	pos := tool.Pos{Path: "t", Round: r.round}
	exec := kernel.DeriveExecID("x1", pos)
	args, _ := json.Marshal(struct {
		Cmd string `json:"cmd"`
	}{cmd})
	inv := toolrt.Invocation{
		Scope: toolrt.Scope{Owner: "o1", Run: "r1", RunExec: "x1", Branch: "b1", Exec: exec, Pos: pos,
			Lease:     &kernel.LeaseRef{Key: kernel.ExecFenceKey(exec), Gen: 1},
			Selection: tool.Selection{Mode: "agent", Groups: []string{toolsapp.GroupShell}}, World: r.world},
		Name: toolsapp.ToolExecCommand, Args: string(args),
	}
	if background {
		now := make(chan struct{})
		close(now)
		inv.YieldNow = now
	}
	return inv
}

// unread is a command nobody has read yet.
type unread struct{}

func (unread) WaitRead(context.Context, kernel.ExecID) (execapp.ReadState, error) {
	return execapp.ReadState{}, nil
}

func (unread) ReadOf(context.Context, kernel.ExecID) (execapp.ReadState, bool, error) {
	return execapp.ReadState{}, false, nil
}

// stopJobs runs real Shell calls behind run.attempt and tools.await: the
// attempt runs inv in the foreground, the await continues the payload's call.
type stopJobs struct {
	jobsFake
	rig  *shellRig
	inv  toolrt.Invocation
	out  toolrt.Outcome
	err  error
	last toolrt.Outcome  // the await's result
	done *toolrt.Outcome // handed to run's commit by the await
}

func (j *stopJobs) RunAttempt(ctx context.Context, _ runapp.Attempt) (runapp.AttemptResult, error) {
	j.out, j.err = j.rig.cat.Execute(ctx, j.inv)
	return runapp.AttemptResult{Kind: runapp.ResultDone}, nil
}

// Run is the real AwaitBackground over the rig's AwaitCall; the result it
// hands run to commit lands in j.done.
func (j *stopJobs) Run(ctx context.Context, p toolsapp.AwaitPayload, lease kernel.LeaseRef, yield <-chan struct{}) error {
	await := func(ctx context.Context, sc toolrt.AwaitScope, d tool.Deferred, emit toolrt.Emitter) (toolrt.Outcome, error) {
		o, err := j.rig.cat.AwaitCall(ctx, sc, d, emit)
		j.last, j.err = o, err
		return o, err
	}
	_, ok, err := toolsapp.NewAwaitBackground(nilStreams{}, await, liveExec{}).Await(ctx, p, lease, yield, nil)
	if ok {
		j.done = &j.last
	}
	return err
}

// liveExec is an execution no one stops: the stop under test is the
// handler ctx's own cause.
type liveExec struct{}

func (liveExec) Watch(ctx context.Context, _ kernel.ExecID, _ kernel.OwnerID) (context.Context, func()) {
	return ctx, func() {}
}
func (liveExec) Stopping(context.Context, kernel.ExecID) (error, error) { return nil, nil }

type nilStreams struct{}

func (nilStreams) OpenAttempt(context.Context, kernel.ExecID, kernel.LeaseRef) (toolrt.Emitter, error) {
	return nil, nil
}

func (j *stopJobs) jobs() wire.Jobs {
	js := j.jobsFake.jobs()
	js.Attempts, js.Await = j, j
	return js
}

// TestUserStopKillsTool: a stop reaches the tool as execdomain.ErrStopped
// (the StopWatch's cause), so the process is killed and its partial output
// is an error result; a drain or a lost lease only detaches.
func TestUserStopKillsTool(t *testing.T) {
	t.Parallel()
	const cmd = "echo partial; sleep 30"
	for _, c := range []struct {
		name    string
		kind    workdomain.KindName
		cause   error         // cancel cause of the handler ctx
		after   time.Duration // when work sets it
		kills   int32
		stopped bool
	}{
		{"attempt stopped", runapp.KindAttempt, execdomain.Stopped(execdomain.StopUser), 300 * time.Millisecond, 1, true},
		{"attempt drain detaches", runapp.KindAttempt, workapp.ErrDraining, 300 * time.Millisecond, 0, false},
		{"attempt lease lost detaches", runapp.KindAttempt, workapp.ErrLeaseLost, 300 * time.Millisecond, 0, false},
		{"await stopped", toolsapp.KindAwait, execdomain.Stopped(execdomain.StopUser), 300 * time.Millisecond, 1, true},
		{"await stopped before it ran", toolsapp.KindAwait, execdomain.Stopped(execdomain.StopUser), 0, 1, true},
		{"await drain detaches", toolsapp.KindAwait, workapp.ErrDraining, 300 * time.Millisecond, 0, false},
		{"await timeout detaches", toolsapp.KindAwait, workapp.ErrTimedOut, 300 * time.Millisecond, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rig := newShellRig(t)
			j := &stopJobs{rig: rig, inv: rig.shell(cmd, false)}
			payload, err := runapp.EncodeAttempt(runapp.AttemptPayload{Run: "r1", Exec: "x1", Branch: "b1"})
			if c.kind == toolsapp.KindAwait {
				bg := rig.shell(cmd, true)
				o, err := rig.cat.Execute(t.Context(), bg)
				if err != nil || o.Deferred == nil {
					t.Fatalf("background start = %+v, %v", o, err)
				}
				if payload, err = toolsapp.EncodeAwait(toolsapp.AwaitPayload{Deferred: *o.Deferred,
					Scope: toolrt.AwaitScope{Owner: "o1", Run: "r1", RunExec: "x1", Exec: bg.Exec}}); err != nil {
					t.Fatal(err)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			k, err := registry(t, j.jobs()).Lookup(c.kind)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			time.AfterFunc(c.after, func() { cancel(c.cause) })
			k.Handler.Handle(ctx, workapp.AttemptInput{ItemID: "item-1", Kind: c.kind, Payload: payload,
				Lease: kernel.LeaseRef{Key: "k", Gen: 1}})

			if got := rig.kills.n.Load(); got != c.kills {
				t.Errorf("kills = %d, want %d", got, c.kills)
			}
			if !c.stopped {
				if !errors.Is(j.err, c.cause) {
					t.Errorf("err = %v, want the cause %v", j.err, c.cause)
				}
				return
			}
			got, isError := "", j.out.IsError
			switch {
			case c.kind == toolsapp.KindAwait && j.done != nil:
				got, isError = j.done.Result.Parts[0].Text, j.done.IsError
			case j.out.Result != nil && len(j.out.Result.Parts) > 0:
				got = j.out.Result.Parts[0].Text
			}
			// The foreground call says it was stopped; the background one
			// how its command exited.
			stoppedText := "Stopped by the user"
			if c.kind == toolsapp.KindAwait {
				stoppedText = "Process exited with code 143"
			}
			if j.err != nil || !isError || !strings.Contains(got, stoppedText) {
				t.Errorf("outcome = %q isError=%v, %v; want a stopped error result", got, isError, j.err)
			}
			if c.after > 0 && !strings.Contains(got, "partial") {
				t.Errorf("outcome %q lacks the partial output", got)
			}
		})
	}
}

// TestAwaitYieldDetaches: a drain's Yield reaches tools.await, which
// detaches from the background call without Complete or Kill; work records
// Yielded and the next process awaits the same handle again.
func TestAwaitYieldDetaches(t *testing.T) {
	t.Parallel()
	rig := newShellRig(t)
	j := &stopJobs{rig: rig}
	bg := rig.shell("echo partial; sleep 30", true)
	o, err := rig.cat.Execute(t.Context(), bg)
	if err != nil || o.Deferred == nil {
		t.Fatalf("background start = %+v, %v", o, err)
	}
	payload, err := toolsapp.EncodeAwait(toolsapp.AwaitPayload{Deferred: *o.Deferred,
		Scope: toolrt.AwaitScope{Owner: "o1", Run: "r1", RunExec: "x1", Exec: bg.Exec}})
	if err != nil {
		t.Fatal(err)
	}
	k, err := registry(t, j.jobs()).Lookup(toolsapp.KindAwait)
	if err != nil {
		t.Fatal(err)
	}
	yield := make(chan struct{})
	time.AfterFunc(300*time.Millisecond, func() { close(yield) })
	got := k.Handler.Handle(t.Context(), workapp.AttemptInput{ItemID: "item-1", Kind: toolsapp.KindAwait, Payload: payload,
		Lease: kernel.LeaseRef{Key: "k", Gen: 1}, Yield: yield})
	if got.Kind != workdomain.OutcomeYielded || j.done != nil || rig.kills.n.Load() != 0 {
		t.Fatalf("outcome %+v, committed %+v, kills %d; want Yielded with no Complete and no Kill",
			got, j.done, rig.kills.n.Load())
	}
}
