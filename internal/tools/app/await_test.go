//go:build darwin || linux

package app_test

import (
	"context"

	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/execenv"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func backgrounded(t *testing.T, e shellEnv, cmd string) (toolrt.Invocation, tool.Deferred) {
	t.Helper()
	inv, o := e.background(t, cmd, "yield_time_ms", 250)
	return inv, *o.Deferred
}

func generalEnv(t *testing.T) shellEnv { return frozenEnv(t) }

func TestAwaitCallErrors(t *testing.T) {
	t.Parallel()
	e := generalEnv(t)
	inv, d := backgrounded(t, e, "sleep 30")
	sc := awaitScope(inv.Scope)

	if _, err := e.cat.AwaitCall(testCtx(t), sc, tool.Deferred{Kind: tool.DeferQuestion}, &recorder{}); !errors.Is(err, toolrt.ErrNotAwaitable) {
		t.Fatalf("question Deferred err = %v, want ErrNotAwaitable", err)
	}
	bad := d
	bad.Handle = []byte("{")
	o, err := e.cat.AwaitCall(testCtx(t), sc, bad, &recorder{})
	if err != nil {
		t.Fatal(err)
	}
	wantText(t, o, true, domain.ErrBadHandle.Error())

	notResumable := d
	notResumable.Handle = domain.EncodeHandle(domain.AwaitHandle{Tool: app.ToolReadFile, Provider: "fake", StartKey: "k"})
	o, _ = e.cat.AwaitCall(testCtx(t), sc, notResumable, &recorder{})
	wantText(t, o, true, "not resumable")

	// Stopping a background call kills it; its result is how it exited.
	ctx, cancel := context.WithCancelCause(testCtx(t))
	time.AfterFunc(200*time.Millisecond, func() { cancel(execdomain.Stopped(execdomain.StopUser)) })
	o, err = e.cat.AwaitCall(ctx, sc, d, &recorder{})
	if err != nil {
		t.Fatal(err)
	}
	wantText(t, o, true, "Process exited with code 143")

	// A destroyed world is a final error result.
	if err := e.prov.Destroy(testCtx(t), e.ref); err != nil {
		t.Fatal(err)
	}
	o, err = e.cat.AwaitCall(testCtx(t), sc, d, &recorder{})
	if err != nil {
		t.Fatal(err)
	}
	wantText(t, o, true, domain.ErrWorldGone.Error())
}

type failingWorlds struct{ err error }

func (f failingWorlds) Open(context.Context, execenv.Ref) (execenv.World, error) { return nil, f.err }

// Background AwaitCall keeps ErrWorldOffline as a returned Go error (both for
// transient ErrUnavailable and confirmed ErrOffline) so tools.await reschedules
// instead of failing the background task.
func TestAwaitCallKeepsWorldOfflineForReschedule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"unavailable", execenv.ErrUnavailable},
		{"offline", fmt.Errorf("%w: %w", execenv.ErrOffline, execenv.ErrUnavailable)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat, err := app.RegisterTools(testCtx(t), app.Deps{Clock: wallClock{}, Worlds: failingWorlds{tc.err}},
				app.GeneralTools(app.GeneralDeps{Clock: wallClock{}}))
			if err != nil {
				t.Fatal(err)
			}
			h := domain.AwaitHandle{Tool: app.ToolExecCommand, Provider: "fake", RefHandle: "r1", StartKey: "k1", Args: execArgs("echo hi")}
			d := tool.Deferred{Kind: tool.DeferBackground, Exec: "x1", Handle: domain.EncodeHandle(h)}
			o, err := cat.AwaitCall(testCtx(t), toolrt.AwaitScope{Owner: "o1", Run: "r1", Exec: "x1"}, d, &recorder{})
			if !errors.Is(err, domain.ErrWorldOffline) || o.Result != nil {
				t.Fatalf("AwaitCall(%s) = %+v, %v; want ErrWorldOffline and nil Result", tc.name, o, err)
			}
		})
	}
}

// liveStops is execution's stop path for a call: stopped, when set, is the
// stop already recorded; Watch keeps the call's ctx.
type liveStops struct{ stopped error }

func (liveStops) Watch(ctx context.Context, _ kernel.ExecID, _ kernel.OwnerID) (context.Context, func()) {
	return ctx, func() {}
}
func (s liveStops) Stopping(context.Context, kernel.ExecID) (error, error) { return s.stopped, nil }

// Await opens a stream generation and runs the continuation once: it hands
// back the call's result text and outcome; a lost stream, an unfinished
// await or no result hands back nothing, and a call already ended has
// nothing left to commit. A stop recorded before the attempt reaches the
// continuation as its ctx's cause, and the call it stopped ends
// cancelled.
func TestAwaitBackground(t *testing.T) {
	t.Parallel()
	errStream, errAwait := errors.New("stream"), errors.New("await")
	ok := toolrt.Outcome{Result: textResultOf("done")}
	stop := execdomain.Stopped(execdomain.StopUser)
	for _, tc := range []struct {
		name      string
		streamErr error
		stopped   error
		out       toolrt.Outcome
		awaitErr  error
		wantErr   error
		want      *app.Completion
		calls     int
	}{
		{"completes", nil, nil, ok, nil, nil, &app.Completion{Text: "done", Outcome: execdomain.Outcome{Status: execdomain.Completed}}, 1},
		{"error result fails", nil, nil, toolrt.Outcome{Result: textResultOf("bad"), IsError: true}, nil, nil,
			&app.Completion{Text: "bad", Outcome: execdomain.Outcome{Status: execdomain.Failed}}, 1},
		{"stream lease lost", errStream, nil, ok, nil, errStream, nil, 0},
		{"already ended", execdomain.ErrAlreadyEnded, nil, ok, nil, nil, nil, 0},
		{"await not finished", nil, nil, ok, errAwait, errAwait, nil, 1},
		{"no result", nil, nil, toolrt.Outcome{}, nil, errAny, nil, 1},
		{"stop recorded first", nil, stop, ok, nil, nil, &app.Completion{Text: "done", Outcome: execdomain.Outcome{Status: execdomain.Cancelled}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			emitter := &recorder{}
			base := func(ctx context.Context, _ toolrt.AwaitScope, _ tool.Deferred, emit toolrt.Emitter) (toolrt.Outcome, error) {
				calls++
				if emit != emitter {
					t.Error("base did not get the attempt's Emitter")
				}
				if got := context.Cause(ctx); tc.stopped != nil && got != tc.stopped {
					t.Errorf("continuation cause = %v, want the recorded stop", got)
				}
				return tc.out, tc.awaitErr
			}
			job := app.NewAwaitBackground(&fakeStreams{em: emitter, err: tc.streamErr}, base, liveStops{tc.stopped})
			p := app.AwaitPayload{Scope: toolrt.AwaitScope{Owner: "o", Exec: "x1"}, Deferred: tool.Deferred{Kind: tool.DeferBackground, Exec: "x1"}}
			c, done, err := job.Await(testCtx(t), p, kernel.LeaseRef{Key: kernel.ExecFenceKey("x1"), Gen: 2}, nil, nil)
			switch {
			case tc.wantErr == nil && err != nil, tc.wantErr == errAny && err == nil,
				tc.wantErr != nil && tc.wantErr != errAny && !errors.Is(err, tc.wantErr):
				t.Fatalf("Await = %v, want %v", err, tc.wantErr)
			}
			if done != (tc.want != nil) || tc.want != nil && (c.Text != tc.want.Text || c.Outcome != tc.want.Outcome) {
				t.Fatalf("completion %+v (%v), want %+v", c, done, tc.want)
			}
			if calls != tc.calls {
				t.Fatalf("continuation ran %d times, want %d", calls, tc.calls)
			}
		})
	}
}

var errAny = errors.New("any error")

func textResultOf(s string) *schema.ToolResult {
	return &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: s}}}
}

type fakeStreams struct {
	em  toolrt.Emitter
	err error
}

func (f *fakeStreams) OpenAttempt(context.Context, kernel.ExecID, kernel.LeaseRef) (toolrt.Emitter, error) {
	return f.em, f.err
}

// TestAwaitYieldDetaches: when the attempt's Yield closes, Await detaches
// from the background call without a result and without killing the world
// process, so the next process awaits the same handle and gets the result.
func TestAwaitYieldDetaches(t *testing.T) {
	t.Parallel()
	e := generalEnv(t)
	inv, d := backgrounded(t, e, gated("a")+"; echo mid; "+gated("go")+"; echo still")
	// The attempt yields once it has read "mid", while the command waits for
	// "go": the detach lands in the middle of the read.
	yield := make(chan struct{})
	reader := &watcher{seen: "mid\n", fn: func() { close(yield) }}
	job := app.NewAwaitBackground(&fakeStreams{em: reader}, e.cat.AwaitCall, liveStops{})
	p := app.AwaitPayload{Scope: awaitScope(inv.Scope), Deferred: d}
	lease := kernel.LeaseRef{Key: kernel.ExecFenceKey(inv.Scope.Exec), Gen: 2}

	writeWorldFile(t, e.env, "a", "a")
	if _, done, err := job.Await(testCtx(t), p, lease, yield, nil); !errors.Is(err, app.ErrYielded) || done {
		t.Fatalf("Await = %v (result %v), want ErrYielded and none", err, done)
	}
	// The process was not killed: the next attempt awaits it to its end.
	writeWorldFile(t, e.env, "go", "go")
	c, done, err := job.Await(testCtx(t), p, lease, nil, nil)
	if err != nil || !done {
		t.Fatalf("second Await = %v (result %v)", err, done)
	}
	if c.Outcome.Status != execdomain.Completed || !strings.Contains(c.Text, "still") {
		t.Fatalf("second Await %+v, want the process's own output", c)
	}
}

// watchedStop is a stop Watch already applied: the ctx it hands out is
// cancelled with the stop before the attempt reads anything, as when the
// stop came while no process ran the call (a hand-over).
type watchedStop struct{ stop error }

func (s watchedStop) Watch(ctx context.Context, _ kernel.ExecID, _ kernel.OwnerID) (context.Context, func()) {
	c, cancel := context.WithCancelCause(ctx)
	cancel(s.stop)
	return c, func() {}
}

func (s watchedStop) Stopping(ctx context.Context, _ kernel.ExecID) (error, error) {
	return s.stop, ctx.Err() // a read on the cancelled ctx would fail
}

// A stop that came before the attempt still reaches the continuation, so
// the process it started is killed: the attempt's own reads do not run on
// the ctx the stop cancelled.
func TestAwaitStopBeforeTheAttemptReachesTheCall(t *testing.T) {
	t.Parallel()
	stop := execdomain.Stopped(execdomain.StopUser)
	ran := false
	base := func(ctx context.Context, _ toolrt.AwaitScope, _ tool.Deferred, _ toolrt.Emitter) (toolrt.Outcome, error) {
		ran = true
		if context.Cause(ctx) != stop {
			t.Errorf("continuation cause %v, want the stop", context.Cause(ctx))
		}
		return toolrt.Outcome{Result: textResultOf("Stopped."), IsError: true}, nil
	}
	job := app.NewAwaitBackground(&fakeStreams{em: &recorder{}}, base, watchedStop{stop})
	p := app.AwaitPayload{Scope: toolrt.AwaitScope{Owner: "o", Exec: "x1"}, Deferred: tool.Deferred{Kind: tool.DeferBackground, Exec: "x1"}}
	c, done, err := job.Await(testCtx(t), p, kernel.LeaseRef{Key: kernel.ExecFenceKey("x1"), Gen: 2}, nil, nil)
	if err != nil || !done || !ran || c.Outcome.Status != execdomain.Cancelled {
		t.Fatalf("Await = %+v %v %v, ran %v", c, done, err, ran)
	}
}
