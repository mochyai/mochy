//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// frozenEnv is a shell env on the wall clock; wall() blanks the times a
// result reports.
func frozenEnv(t *testing.T) shellEnv { return newShellEnv(t, app.Deps{Clock: wallClock{}}) }

var wallTime = regexp.MustCompile(`Wall time: [0-9.]+ seconds`)

// wall is s with its wall time read as 0.
func wall(s string) string { return wallTime.ReplaceAllString(s, "Wall time: 0.0000 seconds") }

// Port of 910e189 TestExecCommandToolContract: the parameters, the one
// required one, no run_in_background, and the description's promises.
func TestExecCommandToolContract(t *testing.T) {
	t.Parallel()
	info, err := toolInfo(t, frozenEnv(t), app.ToolExecCommand).ParamsOneOf.ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cmd", "workdir", "shell", "tty", "yield_time_ms", "max_output_tokens", "description"} {
		if _, ok := info.Properties.Get(name); !ok {
			t.Errorf("missing parameter %s", name)
		}
	}
	if _, ok := info.Properties.Get("run_in_background"); ok {
		t.Error("exec_command offers run_in_background")
	}
	if len(info.Required) != 1 || info.Required[0] != "cmd" {
		t.Errorf("required = %v", info.Required)
	}
	desc := toolInfo(t, frozenEnv(t), app.ToolExecCommand).Desc
	for _, want := range []string{"session ID", "write_stdin", "TaskStop", "tty=true", "user_machine", "running, not success",
		"continue independent work", "exit notification resumes the conversation", "On Windows the default is PowerShell",
		"ask the user before installing software"} {
		if !strings.Contains(desc, want) {
			t.Errorf("description lacks %q", want)
		}
	}
}

// Port of 910e189 TestExecCommandReturnsExitWithinYield: a command that
// exits within the yield answers the exit layout and stays in the call.
func TestExecCommandReturnsExitWithinYield(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv := e.inv(app.ToolExecCommand, execArgs("echo hello"))
	inv.YieldNow = make(chan struct{})
	o := e.exec(t, inv)
	if want := "Wall time: 0.0000 seconds\nProcess exited with code 0\nOutput:\nhello\n"; wall(text(o)) != want || o.Deferred != nil || o.IsError {
		t.Fatalf("result %q (deferred %v), want %q", text(o), o.Deferred, want)
	}
	if got := app.CallOutcome(o).Status; got != execdomain.Completed {
		t.Fatalf("status %s", got)
	}
}

// Ports of 910e189 TestExecCommandPassesSpec and TestExecCommandWorkdir
// (code:tools#43): workdir resolves against the world's root and must be a
// directory before anything runs; tty runs on a terminal; shell picks the
// shell.
func TestExecCommandPassesSpec(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	writeWorldFile(t, e.env, "sub/f.txt", "x")
	for _, tc := range []struct {
		name, args string
		isError    bool
		contains   string
	}{
		{"workdir", execArgs("pwd", "workdir", "sub"), false, "/sub\n"},
		{"absolute workdir", execArgs("pwd", "workdir", "/"), false, "Output:\n/\n"},
		{"missing workdir", execArgs("pwd", "workdir", "nope"), true, "workdir nope: "},
		{"workdir not a directory", execArgs("pwd", "workdir", "sub/f.txt"), true, "workdir sub/f.txt is not a directory"},
		{"tty", execArgs(`[ -t 0 ] && echo tty`, "tty", true), false, "tty\n"},
		{"shell", execArgs(`echo "${BASH_VERSION:+bash}"`, "shell", "bash"), false, "bash\n"},
		{"empty cmd", execArgs("  "), true, errText("cmd is required")},
		{"non-zero exit is a result", execArgs("echo out; echo err >&2; exit 3"), false, "Process exited with code 3\nOutput:\nout\nerr\n"},
		{"signal", execArgs("kill -9 $$"), false, "Process exited with code 137\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantText(t, e.exec(t, e.inv(app.ToolExecCommand, tc.args)), tc.isError, tc.contains)
		})
	}
}

// An argument of the wrong type is an error result naming the argument, and
// nothing runs: the command would have left a file. The next call in the
// same world works (the old commits-3#42 case, restated for exec_command now
// that run_in_background is gone).
func TestExecCommandMalformedTypedArgsStartNothing(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	for _, tc := range []struct{ name, args, param string }{
		{"tty is text", `{"cmd":"echo ran > marker","tty":"yes"}`, "tty"},
		{"yield is text", `{"cmd":"echo ran > marker","yield_time_ms":"x"}`, "yield_time_ms"},
		{"yield is a fraction", `{"cmd":"echo ran > marker","yield_time_ms":1.5}`, "yield_time_ms"},
		{"cmd is a number", `{"cmd":7}`, "cmd"},
		{"workdir is a list", `{"cmd":"echo ran > marker","workdir":["a"]}`, "workdir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := e.exec(t, e.inv(app.ToolExecCommand, tc.args))
			wantText(t, o, true, "invalid arguments")
			if !strings.Contains(text(o), tc.param) {
				t.Fatalf("result %q does not name %s", text(o), tc.param)
			}
		})
	}
	wantText(t, e.exec(t, e.inv(app.ToolExecCommand, execArgs("[ -e marker ] && echo ran || echo none"))), false, "Output:\nnone\n")
}

// Port of 910e189 TestExecCommandKeepsRunningCommandAsSession: a command
// still running at the end of the yield goes to the background under its
// exec, which is its session ID; the result shows it running with the
// output so far, which the model has then read; its exit later is the
// task's result, with only what the model did not read.
func TestExecCommandKeepsRunningCommandAsSession(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, o := e.backgroundAt(t, "building\n", "echo building; "+gated("go")+"; echo done")
	writeWorldFile(t, e.env, "go", "go")
	want := "You will be notified when this command exits.\n" +
		"Wall time: 0.0000 seconds\nProcess running with session ID " + string(inv.Exec) + "\nOutput:\nbuilding\n"
	if wall(text(o)) != want || o.Deferred == nil || o.Deferred.Exec != inv.Exec {
		t.Fatalf("result %q deferred %+v, want %q in the background", text(o), o.Deferred, want)
	}
	if o.Read == nil || o.Read.Session != inv.Exec || o.Read.Offset != int64(len("building\n")) || o.Read.Exit {
		t.Fatalf("read %+v, want the output it showed", o.Read)
	}
	h, err := domain.DecodeHandle(o.Deferred.Handle)
	if err != nil || h.Tool != app.ToolExecCommand || h.Args != inv.Args {
		t.Fatalf("handle %+v, %v; want the call's arguments", h, err)
	}
	rec := &recorder{}
	got, err := e.cat.AwaitCall(testCtx(t), awaitScope(inv.Scope), *o.Deferred, rec)
	if want := "Wall time: 0.0000 seconds\nProcess exited with code 0\nOutput:\ndone\n"; err != nil || wall(text(got)) != want {
		t.Fatalf("completion %q, %v; want %q", text(got), err, want)
	}
	if string(rec.out) != "building\ndone\n" || rec.n == 0 {
		t.Fatalf("continuation streamed %q with %d progress, want the whole output", rec.out, rec.n)
	}
}

// Port of 910e189 TestExecCommandSendNowWhileStartingSkipsYield (B07): a
// send-now before the wait moves the command to the background at once.
func TestExecCommandSendNowWhileStartingSkipsYield(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv := e.inv(app.ToolExecCommand, execArgs("sleep 5", "yield_time_ms", 30000))
	now := make(chan struct{})
	close(now)
	inv.YieldNow = now
	start := time.Now()
	o := e.exec(t, inv)
	if o.Deferred == nil || time.Since(start) > 2*time.Second || !strings.Contains(text(o), "Process running with session ID "+string(inv.Exec)) {
		t.Fatalf("result %q after %v, want the running layout at once", text(o), time.Since(start))
	}
	stopNow(t, e.env, inv, o)
}

// A drain ends the wait of a running command as its yield would, with or
// without a batch that can send now (a call run again after a takeover
// has none): the command keeps running in the background, and its
// continuation reads the same process on.
func TestExecCommandDrainMovesTheWait(t *testing.T) {
	t.Parallel()
	for _, batch := range []bool{true, false} {
		t.Run(fmt.Sprintf("batch=%v", batch), func(t *testing.T) {
			e := frozenEnv(t)
			inv := e.inv(app.ToolExecCommand, execArgs("echo mark-1; sleep 0.8; echo mark-2", "yield_time_ms", 30000))
			if batch {
				inv.YieldNow = make(chan struct{})
			}
			drain := make(chan struct{})
			inv.Drain = drain
			time.AfterFunc(300*time.Millisecond, func() { close(drain) })
			start := time.Now()
			o := e.exec(t, inv)
			if o.Deferred == nil || time.Since(start) > 3*time.Second || !strings.Contains(text(o), "Process running with session ID "+string(inv.Exec)) {
				t.Fatalf("result %q after %v, want the running layout at the drain", text(o), time.Since(start))
			}
			e.s.add(t, inv, o)
			got, err := e.cat.AwaitCall(testCtx(t), awaitScope(inv.Scope), *o.Deferred, &recorder{})
			if err != nil || !strings.Contains(text(got), "Process exited with code 0") {
				t.Fatalf("continuation %q, %v; want the exit", text(got), err)
			}
			// The receipt and the continuation read each line once between them.
			for _, m := range []string{"mark-1", "mark-2"} {
				if n := strings.Count(text(o)+text(got), m); n != 1 {
					t.Fatalf("%s read %d times across %q and %q", m, n, text(o), text(got))
				}
			}
		})
	}
}

// stopNow ends a background command by stopping its continuation.
func stopNow(t *testing.T, e *env, inv toolrt.Invocation, o toolrt.Outcome) toolrt.Outcome {
	t.Helper()
	ctx, cancel := context.WithCancelCause(testCtx(t))
	cancel(execdomain.Stopped(execdomain.StopUser))
	got, err := e.cat.AwaitCall(ctx, awaitScope(inv.Scope), *o.Deferred, &recorder{})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Port of 910e189 TestExecCommandSessionExitStatus: a background command
// ends as it exited: 0 completed, non-zero failed, a stop cancelled with
// the code a shell reports (143 for TERM), in the exit layout.
func TestExecCommandSessionExitStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, cmd string
		stop      bool
		want      execdomain.Status
		output    string
	}{
		{"success", "sleep 0.3; echo ok", false, execdomain.Completed, "Process exited with code 0\nOutput:\nok\n"},
		{"failure", "sleep 0.3; exit 2", false, execdomain.Failed, "Process exited with code 2\n"},
		{"stopped", "sleep 30", true, execdomain.Cancelled, "Process exited with code 143\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := frozenEnv(t)
			inv, o := e.background(t, tc.cmd, "yield_time_ms", 250)
			var got toolrt.Outcome
			if tc.stop {
				got = stopNow(t, e.env, inv, o)
			} else {
				var err error
				if got, err = e.cat.AwaitCall(testCtx(t), awaitScope(inv.Scope), *o.Deferred, &recorder{}); err != nil {
					t.Fatal(err)
				}
			}
			status := app.CallOutcome(got).Status
			if tc.stop {
				status = execdomain.Cancelled // the recorded stop wins (run's awaitOutcome)
			}
			if status != tc.want || !strings.Contains(text(got), tc.output) {
				t.Fatalf("%s: %q, want %s with %q", status, text(got), tc.want, tc.output)
			}
		})
	}
}

// Ports of 910e189 TestExecCommandForegroundLimitKills and
// TestExecCommandWithoutHostRunsInForeground: a command that cannot go to
// the background ignores the yield and is killed after ten minutes,
// its result saying so above the exit layout; one that ends sooner is not
// touched. The ten minutes pass on a logical clock once the command has
// printed.
func TestExecCommandForegroundLimit(t *testing.T) {
	t.Parallel()
	clock := logicalclock.New(time.Now())
	e := newShellEnv(t, app.Deps{Clock: clock})
	start := time.Now()
	inv := e.inv(app.ToolExecCommand, execArgs("echo begun; sleep 30", "yield_time_ms", 250))
	onOutput(&inv, "begun\n", func() { clock.AdvanceTo(clock.Now().Add(domain.ForegroundLimit)) })
	o := e.exec(t, inv)
	if !strings.HasPrefix(text(o), "Killed after running for 10 minutes.\nWall time: ") ||
		!strings.Contains(text(o), "Process exited with code 143\nOutput:\nbegun\n") || o.Deferred != nil {
		t.Fatalf("result %q", text(o))
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("returned after %v", d)
	}
	wantText(t, e.exec(t, e.inv(app.ToolExecCommand, execArgs("sleep 0.2; echo done", "yield_time_ms", 250))), false, "done\n")
}

// A run's stop kills the command and keeps its output so far; any other
// end of ctx only detaches, and the redispatch reattaches (old
// TestExecCommandCancelKills; crash-only).
func TestExecCommandStop(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv := e.inv(app.ToolExecCommand, execArgs("echo begun; sleep 30"))
	ctx, cancel := context.WithCancelCause(testCtx(t))
	onOutput(&inv, "begun\n", func() { cancel(execdomain.Stopped(execdomain.StopUser)) })
	o, err := e.cat.Execute(ctx, inv)
	if err != nil {
		t.Fatal(err)
	}
	wantText(t, o, true, "begun")

	detach := e.inv(app.ToolExecCommand, execArgs("echo run >> count.txt; echo started; "+gated("go")+"; echo still"))
	ctx, cancel2 := context.WithCancel(testCtx(t))
	onOutput(&detach, "started\n", cancel2)
	if _, err := e.cat.Execute(ctx, detach); !errors.Is(err, context.Canceled) {
		t.Fatalf("detached Execute err = %v, want context.Canceled", err)
	}
	writeWorldFile(t, e.env, "go", "go")
	wantText(t, e.exec(t, detach), false, "still\n")
	if n := e.exec(t, e.inv(app.ToolExecCommand, execArgs("wc -l < count.txt | tr -d ' '"))); !strings.Contains(text(n), "Output:\n1\n") {
		t.Fatalf("the command ran %q times; want once", text(n))
	}
}

// A stop that reaches the call before its start is answered still kills the
// command: the host may have started it, and a stopped call is not run
// again to find it. A start refused before anything was sent has no
// command to kill, and its stop is the call's error as for any tool.
func TestExecCommandStopDuringStart(t *testing.T) {
	t.Parallel()
	t.Run("start sent", func(t *testing.T) {
		e := frozenEnv(t)
		inv := e.inv(app.ToolExecCommand, execArgs("sleep 30"))
		ctx, stop := context.WithCancelCause(testCtx(t))
		inv.World = stopAfterStart{e.world, stop}
		o, err := e.cat.Execute(ctx, inv)
		if err != nil {
			t.Fatal(err)
		}
		wantText(t, o, true, "Stopped by the user")
		if !strings.Contains(text(o), "Process exited with code 143") {
			t.Fatalf("the command was not killed: %q", text(o))
		}
	})
	t.Run("start refused", func(t *testing.T) {
		e := frozenEnv(t)
		inv := e.inv(app.ToolExecCommand, execArgs("sleep 30", "workdir", "/"))
		ctx, stop := context.WithCancelCause(testCtx(t))
		inv.World = stopInResolve{e.world, stop}
		if o, err := e.cat.Execute(ctx, inv); !errors.Is(err, context.Canceled) || o.Result != nil {
			t.Fatalf("Execute = %+v, %v; want the stop as the error and no result", o, err)
		}
	})
}

// stopAfterStart is a world whose process start reaches its host and is
// then cut off by the run's stop, as a start whose answer is on its way back
// when the stop arrives.
type stopAfterStart struct {
	execenv.World
	stop context.CancelCauseFunc
}

func (w stopAfterStart) Process() execenv.Process {
	return stopAfterStartProcess{w.World.Process(), w.stop}
}

type stopAfterStartProcess struct {
	execenv.Process
	stop context.CancelCauseFunc
}

func (p stopAfterStartProcess) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	if err := p.Process.Start(ctx, key, c); err != nil {
		return err
	}
	p.stop(execdomain.Stopped(execdomain.StopUser))
	return ctx.Err()
}

// stopInResolve is a world whose path resolution is cut off by the run's
// stop, which refuses the start before it sends anything.
type stopInResolve struct {
	execenv.World
	stop context.CancelCauseFunc
}

func (w stopInResolve) FS() execenv.FS { return stopInResolveFS{w.World.FS(), w.stop} }

type stopInResolveFS struct {
	execenv.FS
	stop context.CancelCauseFunc
}

func (f stopInResolveFS) Resolve(ctx context.Context, _ string) (execenv.Target, error) {
	f.stop(execdomain.Stopped(execdomain.StopUser))
	return execenv.Target{}, ctx.Err()
}

// startFailWorld is a world whose processes fail to start with err.
type startFailWorld struct {
	execenv.World
	err error
}

func (w startFailWorld) Process() execenv.Process { return startFailProcess{w.World.Process(), w.err} }

type startFailProcess struct {
	execenv.Process
	err error
}

func (p startFailProcess) Start(context.Context, execenv.StartKey, execenv.Cmd) error { return p.err }

// Port of legacy TestExecCommandStartFailure + wrapToolErrors: on foreground
// Execute, an unreachable or offline environment becomes an error result for
// the model rather than failing the run; a gone world is an error result too.
func TestExecCommandStartFailure(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv := e.inv(app.ToolExecCommand, execArgs("echo hi"))
	inv.World = startFailWorld{e.world, execenv.ErrUnavailable}
	wantText(t, e.exec(t, inv), true, "did not respond in time")

	inv = e.inv(app.ToolExecCommand, execArgs("echo hi"))
	inv.World = startFailWorld{e.world, fmt.Errorf("%w: %w", execenv.ErrOffline, execenv.ErrUnavailable)}
	wantText(t, e.exec(t, inv), true, "offline")

	inv = e.inv(app.ToolExecCommand, execArgs("echo hi"))
	inv.World = startFailWorld{e.world, execenv.ErrNotFound}
	wantText(t, e.exec(t, inv), true, "no longer exists")
}

// scriptedStartWorld wraps a World so a test can script Start, Kill, and Ref.
type scriptedStartWorld struct {
	execenv.World
	ref   *execenv.Ref
	start func(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error
	kill  func(ctx context.Context, key execenv.StartKey, grace time.Duration) error
}

func (w scriptedStartWorld) Ref() execenv.Ref {
	if w.ref != nil {
		return *w.ref
	}
	return w.World.Ref()
}

func (w scriptedStartWorld) Process() execenv.Process {
	return scriptedStartProcess{w.World.Process(), w.start, w.kill}
}

type scriptedStartProcess struct {
	execenv.Process
	start func(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error
	kill  func(ctx context.Context, key execenv.StartKey, grace time.Duration) error
}

func (p scriptedStartProcess) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	if p.start != nil {
		return p.start(ctx, key, c)
	}
	return p.Process.Start(ctx, key, c)
}

func (p scriptedStartProcess) Kill(ctx context.Context, key execenv.StartKey, grace time.Duration) error {
	if p.kill != nil {
		return p.kill(ctx, key, grace)
	}
	return p.Process.Kill(ctx, key, grace)
}

// TestExecCommandStartRetryAndAbandon verifies how foreground exec_command
// handles unconfirmed Start failures:
//   - a lost start reply retries once with the same StartKey (at-most-once)
//     and attaches to the running command;
//   - a repeated unreachable failure on an opened world stops or defers the
//     key and reports the outcome to the model;
//   - an unopened world (zero Ref, e.g. Ensure failed) skips Stop;
//   - an immediate ErrOffline never retries and never calls Stop;
//   - a transient first failure followed by ErrOffline on retry still stops
//     an opened world because the first start may have reached the host.
func TestExecCommandStartRetryAndAbandon(t *testing.T) {
	t.Parallel()
	offlineErr := fmt.Errorf("%w: %w", execenv.ErrOffline, execenv.ErrUnavailable)

	t.Run("lost start reply retries once and runs command once", func(t *testing.T) {
		e := frozenEnv(t)
		starts := 0
		kills := 0
		inv := e.inv(app.ToolExecCommand, execArgs(`printf x >> ran.log; echo ok`))
		inv.World = scriptedStartWorld{
			World: e.world,
			start: func(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
				starts++
				if err := e.world.Process().Start(ctx, key, c); err != nil {
					return err
				}
				if starts == 1 {
					// Command started on host, but the reply was lost.
					return execenv.ErrUnavailable
				}
				return nil
			},
			kill: func(ctx context.Context, key execenv.StartKey, grace time.Duration) error {
				kills++
				return e.world.Process().Kill(ctx, key, grace)
			},
		}
		o := e.exec(t, inv)
		wantText(t, o, false, "Process exited with code 0")
		if !strings.Contains(text(o), "ok") {
			t.Fatalf("result %q lacks command output", text(o))
		}
		if starts != 2 || kills != 0 {
			t.Fatalf("starts=%d kills=%d, want starts=2 kills=0", starts, kills)
		}
		if got := readWorldFile(t, e.env, "ran.log"); got != "x" {
			t.Fatalf("ran.log = %q, want single execution %q", got, "x")
		}
	})

	for _, tc := range []struct {
		name        string
		firstErr    error
		secondErr   error
		zeroRef     bool
		killErr     error
		wantStarts  int
		wantKills   int
		wantRelease bool
		wantSubstr  string
	}{
		{
			name:        "retry fails and Stop cancels on reachable host",
			firstErr:    execenv.ErrUnavailable,
			secondErr:   execenv.ErrUnavailable,
			wantStarts:  2,
			wantKills:   1,
			wantRelease: true,
			wantSubstr:  "command was cancelled",
		},
		{
			name:        "retry fails and Stop defers release when offline",
			firstErr:    execenv.ErrUnavailable,
			secondErr:   execenv.ErrUnavailable,
			killErr:     fmt.Errorf("%w: %w", execenv.ErrDeferred, execenv.ErrUnavailable),
			wantStarts:  2,
			wantKills:   1,
			wantRelease: false,
			wantSubstr:  "terminated when the environment reconnects",
		},
		{
			name:        "retry fails and Stop returns unexpected error",
			firstErr:    execenv.ErrUnavailable,
			secondErr:   execenv.ErrUnavailable,
			killErr:     errors.New("defer store down"),
			wantStarts:  2,
			wantKills:   1,
			wantRelease: false,
			wantSubstr:  "cancellation could not be confirmed",
		},
		{
			name:        "unopened world skips Stop",
			firstErr:    execenv.ErrUnavailable,
			secondErr:   execenv.ErrUnavailable,
			zeroRef:     true,
			wantStarts:  2,
			wantKills:   0,
			wantRelease: false,
			wantSubstr:  "temporarily unreachable",
		},
		{
			name:        "immediate ErrOffline skips retry and Stop",
			firstErr:    offlineErr,
			wantStarts:  1,
			wantKills:   0,
			wantRelease: false,
			wantSubstr:  "offline",
		},
		{
			name:        "transient first failure then ErrOffline still calls Stop",
			firstErr:    execenv.ErrUnavailable,
			secondErr:   offlineErr,
			killErr:     fmt.Errorf("%w: %w", execenv.ErrDeferred, execenv.ErrUnavailable),
			wantStarts:  2,
			wantKills:   1,
			wantRelease: false,
			wantSubstr:  "terminated when the environment reconnects",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := frozenEnv(t)
			starts := 0
			var killed []execenv.StartKey
			w := scriptedStartWorld{
				World: e.world,
				start: func(context.Context, execenv.StartKey, execenv.Cmd) error {
					starts++
					if starts == 1 {
						return tc.firstErr
					}
					return tc.secondErr
				},
				kill: func(ctx context.Context, key execenv.StartKey, grace time.Duration) error {
					killed = append(killed, key)
					if tc.killErr != nil {
						return tc.killErr
					}
					return e.world.Process().Kill(ctx, key, grace)
				},
			}
			if tc.zeroRef {
				zero := execenv.Ref{}
				w.ref = &zero
			}
			inv := e.inv(app.ToolExecCommand, execArgs("echo hi"))
			inv.World = w
			o := e.exec(t, inv)
			wantText(t, o, true, tc.wantSubstr)
			if starts != tc.wantStarts {
				t.Fatalf("starts = %d, want %d", starts, tc.wantStarts)
			}
			if len(killed) != tc.wantKills {
				t.Fatalf("kills = %d (%v), want %d", len(killed), killed, tc.wantKills)
			}
			if tc.wantKills > 0 && killed[0] != execenv.StartKey(inv.Exec) {
				t.Fatalf("killed key = %q, want %q", killed[0], inv.Exec)
			}
			if (o.Release != nil) != tc.wantRelease {
				t.Fatalf("Release set = %v, want %v", o.Release != nil, tc.wantRelease)
			}
			if tc.wantKills > 0 && tc.killErr == nil {
				// Confirm the key was fenced on the real world.
				c, err := e.world.Process().Read(testCtx(t), killed[0], 0, 1024)
				if err != nil || c.Exit == nil || !c.Exit.Aborted {
					t.Fatalf("fenced key Read = %+v, %v; want Aborted exit", c, err)
				}
			}
		})
	}

	t.Run("workdir unavailable skips Start retry and Stop", func(t *testing.T) {
		e := frozenEnv(t)
		resolves := 0
		starts := 0
		kills := 0
		baseFS := e.world.FS()
		w := scriptedStartWorld{
			World: failResolveWorld{World: e.world, fs: countFailFS{FS: baseFS, onResolve: func() error {
				resolves++
				return execenv.ErrUnavailable
			}}},
			start: func(context.Context, execenv.StartKey, execenv.Cmd) error {
				starts++
				return nil
			},
			kill: func(context.Context, execenv.StartKey, time.Duration) error {
				kills++
				return nil
			},
		}
		inv := e.inv(app.ToolExecCommand, execArgs("echo hi", "workdir", "sub"))
		inv.World = w
		wantText(t, e.exec(t, inv), true, "temporarily unreachable")
		if resolves != 1 || starts != 0 || kills != 0 {
			t.Fatalf("resolves=%d starts=%d kills=%d, want resolves=1 starts=0 kills=0", resolves, starts, kills)
		}
	})
}

type failResolveWorld struct {
	execenv.World
	fs execenv.FS
}

func (w failResolveWorld) FS() execenv.FS { return w.fs }

type countFailFS struct {
	execenv.FS
	onResolve func() error
}

func (f countFailFS) Resolve(ctx context.Context, path string) (execenv.Target, error) {
	if err := f.onResolve(); err != nil {
		return execenv.Target{}, err
	}
	return f.FS.Resolve(ctx, path)
}

// failFSWorld fails every FS operation with err.
type failFSWorld struct {
	execenv.World
	err error
}

func (w failFSWorld) FS() execenv.FS { return failFS{err: w.err} }

type failFS struct{ err error }

func (f failFS) Resolve(context.Context, string) (execenv.Target, error) {
	return execenv.Target{}, f.err
}
func (f failFS) Stat(context.Context, execenv.Target) (execenv.Info, error) {
	return execenv.Info{}, f.err
}
func (f failFS) Read(context.Context, execenv.Target, int64, int64) ([]byte, execenv.Version, error) {
	return nil, "", f.err
}
func (f failFS) Write(context.Context, execenv.Target, []byte, execenv.Guard) (execenv.Version, error) {
	return "", f.err
}
func (f failFS) Remove(context.Context, execenv.Target, execenv.Guard) error { return f.err }
func (f failFS) ReadDir(context.Context, execenv.Target) ([]execenv.Info, error) {
	return nil, f.err
}
func (f failFS) Walk(context.Context, execenv.Target, execenv.WalkSpec) (execenv.WalkResult, error) {
	return execenv.WalkResult{}, f.err
}
func (f failFS) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{}, f.err
}

// TestForegroundToolsReturnErrorResultWhenWorldUnreachable verifies that
// foreground Read, Edit, Glob, and write_stdin return model-facing error
// results when the environment is offline or temporarily unreachable, and
// Edit leaves the underlying file unchanged.
func TestForegroundToolsReturnErrorResultWhenWorldUnreachable(t *testing.T) {
	t.Parallel()
	offlineErr := fmt.Errorf("%w: %w", execenv.ErrOffline, execenv.ErrUnavailable)
	for _, tc := range []struct {
		name       string
		err        error
		wantSubstr string
	}{
		{"unavailable", execenv.ErrUnavailable, "temporarily unreachable"},
		{"offline", offlineErr, "offline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := frozenEnv(t)
			writeWorldFile(t, e.env, "note.txt", "before")

			readInv := e.inv(app.ToolReadFile, `{"file_path":"note.txt"}`)
			readInv.World = failFSWorld{e.world, tc.err}
			wantText(t, e.exec(t, readInv), true, tc.wantSubstr)

			editInv := e.inv(app.ToolEditFile, `{"file_path":"note.txt","old_string":"before","new_string":"after"}`)
			editInv.World = failFSWorld{e.world, tc.err}
			wantText(t, e.exec(t, editInv), true, tc.wantSubstr)
			if got := readWorldFile(t, e.env, "note.txt"); got != "before" {
				t.Fatalf("note.txt after failed Edit = %q, want %q", got, "before")
			}

			globInv := e.inv(app.ToolGlob, `{"pattern":"*.txt"}`)
			globInv.World = failFSWorld{e.world, tc.err}
			wantText(t, e.exec(t, globInv), true, tc.wantSubstr)

			// write_stdin against a running session whose world cannot be opened.
			bgInv, _ := e.background(t, "sleep 30", "yield_time_ms", 250)
			eOff := newEnvWith(t, app.Deps{Clock: wallClock{}}, app.GeneralTools(app.GeneralDeps{
				Sessions: e.s, Reads: e.s, Worlds: failingWorlds{tc.err}, Clock: wallClock{},
			}))
			stdinInv := eOff.inv(app.ToolWriteStdin, fmt.Sprintf(`{"session_id":%q,"chars":"hi\n"}`, bgInv.Exec))
			wantText(t, eOff.exec(t, stdinInv), true, tc.wantSubstr)
		})
	}
}

func readWorldFile(t *testing.T, e *env, path string) string {
	t.Helper()
	tg, err := e.world.FS().Resolve(testCtx(t), path)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := execenv.ReadFile(testCtx(t), e.world.FS(), tg, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Port of 910e189 TestExecCommandHintsOnlyInBackground: only a terminal
// session in the background hints a prompt, once per silence, quoting
// what the model has not read; in the foreground the call's own result
// shows the prompt.
func TestExecCommandHintsOnlyInBackground(t *testing.T) {
	t.Parallel()
	// The shell tools' clock runs 50 times faster: the silence is 0.1s.
	// The catalog's is the wall clock, so the yield waits for the output.
	e := newShellEnvTimed(t, app.Deps{Clock: wallClock{}}, newFastClock(50))
	fg := e.exec(t, e.inv(app.ToolExecCommand, execArgs(`printf 'Continue? [y/N] '; sleep 0.5`, "tty", true)))
	if !strings.Contains(text(fg), "Continue? [y/N] ") {
		t.Fatalf("foreground result %q lacks the prompt", text(fg))
	}
	for _, tty := range []bool{true, false} {
		gate := fmt.Sprintf("go-%v", tty)
		// printf avoids a trailing newline that can arrive after "seen" triggers
		// the yield and leak into the unread prompt tail.
		inv, o := e.backgroundAt(t, "seen", `printf 'seen'; `+gated(gate)+`; printf 'Continue? [y/N] '; sleep 1`, "tty", tty)
		if !strings.Contains(text(o), "seen") {
			t.Fatalf("receipt %q lacks the output so far", text(o))
		}
		writeWorldFile(t, e.env, gate, "go")
		var hints []string
		sc := awaitScope(inv.Scope)
		sc.Hint = func(tail string) { hints = append(hints, tail) }
		if _, err := e.cat.AwaitCall(testCtx(t), sc, *o.Deferred, &recorder{}); err != nil {
			t.Fatal(err)
		}
		switch {
		case tty && (len(hints) != 1 || hints[0] != "Continue? [y/N] "):
			t.Fatalf("terminal hints %q, want the prompt once without what was read", hints)
		case !tty && len(hints) != 0:
			t.Fatalf("pipe hints %q, want none", hints)
		}
		// Port of 910e189 TestHintDoesNotConsumeOutput: a hint commits no read.
		if st := e.s.read(inv.Exec); st.Offset != o.Read.Offset || st.Exit {
			t.Fatalf("read after the hints %+v, want the receipt's %+v", st, o.Read)
		}
	}
	// Port of 910e189 TestDetectSkipsWhileInteracting: while a read is in
	// flight the model is already watching; no hint.
	inv, o := e.backgroundAt(t, "seen", `printf 'seen'; `+gated("go-read")+`; printf 'Continue? [y/N] '; sleep 1`, "tty", true)
	if _, err := e.s.BeginRead(testCtx(t), execapp.ToolScope{}, inv.Exec, "reader"); err != nil {
		t.Fatal(err)
	}
	writeWorldFile(t, e.env, "go-read", "go")
	sc := awaitScope(inv.Scope)
	sc.Hint = func(tail string) { t.Errorf("hinted %q during a read", tail) }
	if _, err := e.cat.AwaitCall(testCtx(t), sc, *o.Deferred, &recorder{}); err != nil {
		t.Fatal(err)
	}
}

// Port of 910e189 TestExecCommandSavesTruncatedOutput (commits-2#69):
// output over the budget keeps head and tail, says how long it was and
// where the full output went, which Read then reads.
func TestExecCommandSavesTruncatedOutput(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv := e.inv(app.ToolExecCommand, execArgs(`echo HEAD; i=0; while [ $i -lt 3000 ]; do echo padding-padding; i=$((i+1)); done; echo TAIL; exit 3`))
	o := e.exec(t, inv)
	path := domain.ExecSpillPath(string(inv.Exec), 0)
	t.Cleanup(func() { os.Remove(path) })
	out := text(o)
	for _, want := range []string{"Process exited with code 3\nOriginal token count: ", "\nFull output saved to " + path +
		"; Read or Grep it for the omitted part.\nOutput:\nHEAD\n", "tokens truncated", "TAIL\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("result lacks %q:\n%.400s", want, out)
		}
	}
	if o.Spill != nil || len(out) > domain.OutputBudget(0)+300 {
		t.Fatalf("result %d bytes, spill %+v; want the budget's own cut", len(out), o.Spill)
	}
	read := e.exec(t, e.inv(app.ToolReadFile, `{"file_path":"`+path+`","limit":1}`))
	wantText(t, read, false, "HEAD")
	if small := e.exec(t, e.inv(app.ToolExecCommand, execArgs("echo hello-world", "max_output_tokens", 1))); !strings.Contains(text(small), "Original token count: 3\n") {
		t.Fatalf("max_output_tokens ignored: %q", text(small))
	}
}

// readOnlyWorld refuses every write.
type readOnlyWorld struct{ execenv.World }

func (w readOnlyWorld) FS() execenv.FS { return readOnlyFS{w.World.FS()} }

type readOnlyFS struct{ execenv.FS }

func (readOnlyFS) Write(context.Context, execenv.Target, []byte, execenv.Guard) (execenv.Version, error) {
	return "", errors.New("disk full")
}

// Port of 910e189 TestExecCommandReportsUnsavedOutput: a full output that
// cannot be saved says why instead of naming a file.
func TestExecCommandReportsUnsavedOutput(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv := e.inv(app.ToolExecCommand, execArgs(`i=0; while [ $i -lt 3000 ]; do echo padding-padding; i=$((i+1)); done`))
	inv.World = readOnlyWorld{e.world}
	if out := text(e.exec(t, inv)); !strings.Contains(out, "\nFull output could not be saved: disk full\nOutput:\n") {
		t.Fatalf("result %.300q", out)
	}
}

// failingWorld's process fails every read after the first chunk.
type failingWorld struct{ execenv.World }

func (w failingWorld) Process() execenv.Process { return failingProcess{w.World.Process()} }

type failingProcess struct{ execenv.Process }

var errReadBroke = errors.New("read broke")

func (p failingProcess) Read(ctx context.Context, key execenv.StartKey, off int64, max int) (execenv.Chunk, error) {
	if off > 0 {
		return execenv.Chunk{}, errReadBroke
	}
	for {
		c, err := p.Process.Read(ctx, key, off, max)
		if err != nil || len(c.Data) > 0 || c.Exit != nil {
			return c, err
		}
	}
}

// An error reading the command's output ends the call with that error
// alone, as the old exec_command returned it: the output read before it
// is not in the result.
func TestExecCommandReadErrorIsTheError(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv := e.inv(app.ToolExecCommand, execArgs("echo first; sleep 2; echo second"))
	inv.World = failingWorld{e.world}
	wantExact(t, e.exec(t, inv), true, `{"error":"read broke"}`)
}

// blipWorld's process reads find the world temporarily unreachable left
// times, then forward, as a computer that dropped and came back.
type blipWorld struct {
	execenv.World
	left *int
}

func (w blipWorld) Process() execenv.Process { return blipProcess{w.World.Process(), w.left} }

type blipProcess struct {
	execenv.Process
	left *int
}

var errBlip = errors.New("write tcp: broken pipe")

func (p blipProcess) Read(ctx context.Context, key execenv.StartKey, off int64, max int) (execenv.Chunk, error) {
	if *p.left > 0 {
		*p.left--
		return execenv.Chunk{}, fmt.Errorf("%w: %w", execenv.ErrUnavailable, errBlip)
	}
	return p.Process.Read(ctx, key, off, max)
}

// A read that finds the world temporarily unreachable is another round of
// the same wait, not the call's end: the offset is fixed, so the command's
// output arrives once the world is back.
func TestExecCommandWaitsOutAnUnreachableWorld(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	left := 1
	inv := e.inv(app.ToolExecCommand, execArgs(`echo first; echo second`))
	inv.World = blipWorld{e.world, &left}
	if o := e.exec(t, inv); !strings.Contains(text(o), "first\nsecond") {
		t.Fatalf("result %q lacks the output from before the blip", text(o))
	}
}

// Port of 910e189 TestFinalReturnsWaitError: a command that vanished
// without an exit status (its world restarted under it) ends as an error
// that says so, with the exit layout of what it printed.
func TestExecCommandLostIsError(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, o := e.background(t, "echo before; sleep 30", "yield_time_ms", 300)
	if err := e.back.RestartWorld(testCtx(t), e.ref); err != nil {
		t.Fatal(err)
	}
	got, err := e.cat.AwaitCall(testCtx(t), awaitScope(inv.Scope), *o.Deferred, &recorder{})
	if err != nil || !got.IsError || !strings.HasPrefix(text(got), "The command vanished without an exit status.\nWall time: ") {
		t.Fatalf("lost command = %q (IsError %v), %v", text(got), got.IsError, err)
	}
}

// A world that cannot be reopened cannot carry a command to the
// background: it is stopped instead.
func TestBackgroundNeedsAddressableWorld(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv := e.inv(app.ToolExecCommand, execArgs("sleep 30", "yield_time_ms", 250))
	inv.YieldNow = make(chan struct{})
	inv.World = scratchWorld{e.world}
	wantText(t, e.exec(t, inv), true, "cannot be reopened")
}

type scratchWorld struct{ execenv.World }

func (scratchWorld) Ref() execenv.Ref { return execenv.Ref{} }

// toolInfo is the registered description of name.
func toolInfo(t *testing.T, e shellEnv, name string) toolEntryInfo {
	t.Helper()
	snaps, _ := e.cat.Select(owner, allGroups)
	for _, s := range snaps {
		if s.Name == name {
			info, err := toolrt.ToolInfoOf(s)
			if err != nil {
				t.Fatal(err)
			}
			return toolEntryInfo{info.Desc, info.ParamsOneOf}
		}
	}
	t.Fatalf("no tool %s", name)
	return toolEntryInfo{}
}

// writeWorldFile writes a file into the env's world.
func writeWorldFile(t *testing.T, e *env, path, content string) {
	t.Helper()
	tg, err := e.world.FS().Resolve(testCtx(t), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.world.FS().Write(testCtx(t), tg, []byte(content), execenv.Any()); err != nil {
		t.Fatal(err)
	}
}

// toolEntryInfo is the part of a tool's info the tests read.
type toolEntryInfo struct {
	Desc        string
	ParamsOneOf *schema.ParamsOneOf
}
