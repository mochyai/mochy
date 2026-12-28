package docker

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
)

// waitInspectGrace is how long exec inspections may keep failing before a
// wait gives up; a daemon hiccup must not be mistaken for the exit.
const waitInspectGrace = 30 * time.Second

// waitInspectTimeout bounds one inspection, so a hung daemon connection
// counts as a failure instead of stalling the wait.
const waitInspectTimeout = 10 * time.Second

// waitRetryInterval paces retries while the daemon or its event stream is
// failing. A healthy wait does not poll: dockerd reports the exit.
const waitRetryInterval = time.Second

// execDieReplaySince makes dockerd replay this exec's past exec_die events
// from its event buffer. dockerd sends the response headers of an events
// request before it subscribes, so without a replay an exit in between
// would be lost. Exec IDs are unique, so replaying from the epoch cannot
// match a stale event, and the daemon's clock does not matter.
const execDieReplaySince = "1"

// errContainerGone ends a wait whose container went away.
var errContainerGone = errors.New("container is gone")

// execEnded reports whether an inspected exec has ended. Docker answers the
// start request before it marks the exec running, so an exec not started
// yet also reads as not running, with no PID and a null exit code (decoded
// as 0). One that ran has its PID; one that failed to start has a non-zero
// exit code.
func execEnded(inspect client.ExecInspectResult) bool {
	return !inspect.Running && (inspect.PID != 0 || inspect.ExitCode != 0)
}

// waitExec learns an exec's exit from dockerd's exec_die event. It
// subscribes before each inspection, so an exit after the inspection
// reaches the subscription; after the stream breaks it subscribes and
// inspects again, which covers an exit during the gap. eof (output ended)
// also triggers an inspection, since an exec that fails to start has no
// exec_die.
func waitExec(ctx context.Context, cli execWatcher, execID string, eof <-chan struct{}) (int, error) {
	w := &execDieWatch{cli: cli, execID: execID, eof: eof}
	defer w.unsubscribe()
	var failingSince time.Time
	for {
		w.subscribe(ctx)
		inspectCtx, cancel := context.WithTimeout(ctx, waitInspectTimeout)
		inspect, err := cli.ExecInspect(inspectCtx, execID, client.ExecInspectOptions{})
		cancel()
		switch {
		case err == nil:
			failingSince = time.Time{}
			if execEnded(inspect) {
				return inspect.ExitCode, nil
			}
		case gone(err):
			return -1, errContainerGone
		case ctx.Err() != nil:
			return -1, ctx.Err()
		case failingSince.IsZero():
			failingSince = time.Now()
		case time.Since(failingSince) >= waitInspectGrace:
			return -1, fmt.Errorf("exec inspect: %w", err)
		}
		if err != nil {
			w.retryLater()
		}
		if code, done, err := w.next(ctx); done {
			return code, err
		}
	}
}

// execDieWatch is one wait's subscription to its exec's exec_die event,
// filtered by dockerd down to that one event.
type execDieWatch struct {
	cli    execWatcher
	execID string
	eof    <-chan struct{}
	events <-chan events.Message
	errs   <-chan error
	cancel context.CancelFunc // nil while unsubscribed
	retry  <-chan time.Time
}

func (w *execDieWatch) subscribe(ctx context.Context) {
	if w.cancel != nil {
		return
	}
	ctx, w.cancel = context.WithCancel(ctx)
	// Events returns once dockerd answers: a hung connection is cancelled
	// as an inspection's is, and the stream's error retries.
	hung := time.AfterFunc(waitInspectTimeout, w.cancel)
	res := w.cli.Events(ctx, client.EventsListOptions{
		Since: execDieReplaySince,
		Filters: make(client.Filters).
			Add("type", string(events.ContainerEventType)).
			Add("event", string(events.ActionExecDie)).
			Add("label", "execID="+w.execID),
	})
	w.events, w.errs = res.Messages, res.Err
	hung.Stop()
}

func (w *execDieWatch) unsubscribe() {
	if w.cancel != nil {
		w.cancel()
		w.cancel, w.events, w.errs = nil, nil, nil
	}
}

func (w *execDieWatch) retryLater() {
	if w.retry == nil {
		w.retry = time.After(waitRetryInterval)
	}
}

// next blocks until dockerd reports the exit (done), or the exec needs
// inspecting again: output ended, or a retry is due. A broken stream waits
// for the retry, so a daemon refusing streams is not asked in a busy loop.
func (w *execDieWatch) next(ctx context.Context) (code int, done bool, err error) {
	for {
		select {
		case <-ctx.Done():
			return -1, true, ctx.Err()
		case msg := <-w.events:
			code, err := strconv.Atoi(msg.Actor.Attributes["exitCode"])
			if err != nil {
				return -1, true, fmt.Errorf("exec_die event: exit code %q", msg.Actor.Attributes["exitCode"])
			}
			return code, true, nil
		case <-w.errs:
			w.unsubscribe()
			w.retryLater()
		case <-w.eof:
			w.eof = nil
			return 0, false, nil
		case <-w.retry:
			w.retry = nil
			return 0, false, nil
		}
	}
}
