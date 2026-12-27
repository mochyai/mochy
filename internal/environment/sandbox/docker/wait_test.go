package docker

// Ported from the old runner's internal/infra/sandbox/docker/process_test.go
// (TestWaitExec*, TestExecEnded): how a wait learns an exec's exit.

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
)

// fakeDocker answers exec inspections from a script, whose last entry repeats
// once it runs out, and hands out event subscriptions the test feeds.
type fakeDocker struct {
	mu        sync.Mutex
	steps     []inspectStep
	inspects  int
	eventsErr error // set: every subscription fails at once
	hung      bool  // set: every call waits for its ctx, as on a daemon that never answers
	subs      []*fakeSub
	log       []string
}

type inspectStep struct {
	running bool
	code    int
	pid     int
	err     error
}

type fakeSub struct {
	ctx  context.Context
	opts client.EventsListOptions
	msgs chan events.Message
	errs chan error
}

func (f *fakeDocker) ExecInspect(ctx context.Context, _ string, _ client.ExecInspectOptions) (client.ExecInspectResult, error) {
	if f.hung {
		<-ctx.Done()
		return client.ExecInspectResult{}, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	step := f.steps[min(f.inspects, len(f.steps)-1)]
	f.inspects++
	f.log = append(f.log, "inspect")
	return client.ExecInspectResult{Running: step.running, ExitCode: step.code, PID: step.pid}, step.err
}

func (f *fakeDocker) Events(ctx context.Context, opts client.EventsListOptions) client.EventsResult {
	if f.hung {
		// The client returns only once dockerd sends the response headers.
		<-ctx.Done()
		errs := make(chan error, 1)
		errs <- ctx.Err()
		return client.EventsResult{Err: errs}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	sub := &fakeSub{ctx: ctx, opts: opts, msgs: make(chan events.Message), errs: make(chan error, 1)}
	if f.eventsErr != nil {
		sub.errs <- f.eventsErr
	}
	f.subs = append(f.subs, sub)
	f.log = append(f.log, "subscribe")
	return client.EventsResult{Messages: sub.msgs, Err: sub.errs}
}

func (f *fakeDocker) sub(i int) *fakeSub {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subs[i]
}

func (f *fakeDocker) calls() (inspects, subs int, log []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inspects, len(f.subs), slices.Clone(f.log)
}

func execDie(code int) events.Message {
	return events.Message{
		Type:   events.ContainerEventType,
		Action: events.ActionExecDie,
		Actor:  events.Actor{ID: "ctr", Attributes: map[string]string{"execID": "exec", "exitCode": strconv.Itoa(code)}},
	}
}

type waitResult struct {
	code int
	err  error
}

// startWait runs waitExec and returns once it is blocked.
func startWait(ctx context.Context, cli execWatcher, eof <-chan struct{}) <-chan waitResult {
	done := make(chan waitResult, 1)
	go func() {
		code, err := waitExec(ctx, cli, "exec", eof)
		done <- waitResult{code, err}
	}()
	synctest.Wait()
	return done
}

// A long command costs one inspection: the exit arrives as dockerd's event,
// at once, and the subscription is released afterwards.
func TestWaitExecLearnsExitFromEventWithoutPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := &fakeDocker{steps: []inspectStep{{running: true, pid: 9}}}
		done := startWait(t.Context(), cli, nil)
		time.Sleep(time.Hour)
		synctest.Wait()
		if inspects, subs, _ := cli.calls(); inspects != 1 || subs != 1 {
			t.Fatalf("while running: %d inspections, %d subscriptions; want 1, 1", inspects, subs)
		}
		start := time.Now()
		cli.sub(0).msgs <- execDie(5)
		res := <-done
		if res.err != nil || res.code != 5 {
			t.Fatalf("code=%d err=%v", res.code, res.err)
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("returned %v after the event", waited)
		}
		if inspects, _, _ := cli.calls(); inspects != 1 {
			t.Fatalf("%d inspections, want 1", inspects)
		}
		if cli.sub(0).ctx.Err() == nil {
			t.Fatal("subscription still open after Wait returned")
		}
	})
}

// An exit just after the first inspection reaches a subscription opened
// before it, which asks dockerd for this exec's exec_die only, replayed from
// its buffer.
func TestWaitExecSubscribesBeforeFirstInspection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := &fakeDocker{steps: []inspectStep{{running: true, pid: 9}}}
		done := startWait(t.Context(), cli, nil)
		cli.sub(0).msgs <- execDie(2)
		if res := <-done; res.err != nil || res.code != 2 {
			t.Fatalf("code=%d err=%v", res.code, res.err)
		}
		if _, _, log := cli.calls(); !slices.Equal(log, []string{"subscribe", "inspect"}) {
			t.Fatalf("calls = %v, want subscribe before inspect", log)
		}
		opts := cli.sub(0).opts
		if opts.Since != execDieReplaySince {
			t.Errorf("Since = %q, want replay %q", opts.Since, execDieReplaySince)
		}
		for key, want := range map[string]string{"type": "container", "event": "exec_die", "label": "execID=exec"} {
			if got := opts.Filters[key]; len(got) != 1 || !got[want] {
				t.Errorf("filter %s = %v, want [%s]", key, got, want)
			}
		}
	})
}

// An exit while the event stream is down is found by inspecting after
// subscribing again.
func TestWaitExecReinspectsAfterStreamError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := &fakeDocker{steps: []inspectStep{{running: true, pid: 9}, {code: 4, pid: 9}}}
		done := startWait(t.Context(), cli, nil)
		start := time.Now()
		cli.sub(0).errs <- errors.New("unexpected EOF")
		if res := <-done; res.err != nil || res.code != 4 {
			t.Fatalf("code=%d err=%v", res.code, res.err)
		}
		if waited := time.Since(start); waited != waitRetryInterval {
			t.Fatalf("re-inspected after %v, want %v", waited, waitRetryInterval)
		}
		if _, _, log := cli.calls(); !slices.Equal(log, []string{"subscribe", "inspect", "subscribe", "inspect"}) {
			t.Fatalf("calls = %v", log)
		}
		if cli.sub(0).ctx.Err() == nil {
			t.Fatal("broken subscription not released")
		}
	})
}

// After a gap the wait goes on listening on the new subscription.
func TestWaitExecKeepsWaitingOnNewStreamAfterGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := &fakeDocker{steps: []inspectStep{{running: true, pid: 9}}}
		done := startWait(t.Context(), cli, nil)
		cli.sub(0).errs <- errors.New("unexpected EOF")
		time.Sleep(time.Hour)
		synctest.Wait()
		if inspects, subs, _ := cli.calls(); inspects != 2 || subs != 2 {
			t.Fatalf("%d inspections, %d subscriptions; want 2, 2", inspects, subs)
		}
		cli.sub(1).msgs <- execDie(6)
		if res := <-done; res.err != nil || res.code != 6 {
			t.Fatalf("code=%d err=%v", res.code, res.err)
		}
	})
}

// An exec that fails to start has no exec_die event; output ending makes
// the wait inspect at once.
func TestWaitExecInspectsWhenOutputEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := &fakeDocker{steps: []inspectStep{{}, {code: 127}}}
		eof := make(chan struct{})
		done := startWait(t.Context(), cli, eof)
		start := time.Now()
		close(eof)
		if res := <-done; res.err != nil || res.code != 127 {
			t.Fatalf("code=%d err=%v", res.code, res.err)
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("waited %v after output ended", waited)
		}
	})
}

// Docker answers the start request before it marks the exec running: an
// inspection in between must not read as the command exiting with code 0.
func TestWaitExecWaitsForAnExecNotStartedYet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := &fakeDocker{steps: []inspectStep{{}}}
		done := startWait(t.Context(), cli, nil)
		select {
		case res := <-done:
			t.Fatalf("returned code=%d err=%v before the exec ran", res.code, res.err)
		default:
		}
		cli.sub(0).msgs <- execDie(3)
		if res := <-done; res.err != nil || res.code != 3 {
			t.Fatalf("code=%d err=%v", res.code, res.err)
		}
	})
}

func TestExecEnded(t *testing.T) {
	for name, tc := range map[string]struct {
		inspect client.ExecInspectResult
		ended   bool
	}{
		"not started yet":   {client.ExecInspectResult{}, false},
		"running":           {client.ExecInspectResult{Running: true, PID: 9}, false},
		"exited 0":          {client.ExecInspectResult{PID: 9}, true},
		"exited non-zero":   {client.ExecInspectResult{ExitCode: 2, PID: 9}, true},
		"failed to start":   {client.ExecInspectResult{ExitCode: 126}, true},
		"command not found": {client.ExecInspectResult{ExitCode: 127}, true},
	} {
		if got := execEnded(tc.inspect); got != tc.ended {
			t.Errorf("%s: execEnded = %v, want %v", name, got, tc.ended)
		}
	}
}

func TestWaitExecRidesOutTransientInspectErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		blip := errors.New("connection reset by peer")
		cli := &fakeDocker{steps: []inspectStep{{err: blip}, {err: blip}, {err: blip}, {code: 7, pid: 9}}}
		code, err := waitExec(t.Context(), cli, "exec", nil)
		if err != nil || code != 7 {
			t.Fatalf("code=%d err=%v", code, err)
		}
		if inspects, subs, _ := cli.calls(); inspects != 4 || subs != 1 {
			t.Fatalf("%d inspections, %d subscriptions; want 4, 1", inspects, subs)
		}
	})
}

// Inspections failing past the grace end the wait, at the retry pace even
// when the event stream fails at once too.
func TestWaitExecGivesUpAfterPersistentErrors(t *testing.T) {
	for name, eventsErr := range map[string]error{
		"stream up":   nil,
		"daemon down": errors.New("connection refused"),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cli := &fakeDocker{steps: []inspectStep{{err: errors.New("daemon unavailable")}}, eventsErr: eventsErr}
				start := time.Now()
				_, err := waitExec(t.Context(), cli, "exec", nil)
				if err == nil || !strings.Contains(err.Error(), "daemon unavailable") {
					t.Fatalf("err = %v", err)
				}
				if waited := time.Since(start); waited < waitInspectGrace || waited > waitInspectGrace+2*time.Second {
					t.Fatalf("gave up after %v", waited)
				}
				limit := int(waitInspectGrace/waitRetryInterval) + 2
				if inspects, subs, _ := cli.calls(); inspects > limit || subs > limit {
					t.Fatalf("%d inspections, %d subscriptions in the grace; want at most %d each", inspects, subs, limit)
				}
			})
		})
	}
}

// A daemon that accepts the connection and never answers fails Wait after
// the grace, as one that refuses it does: neither subscribing nor
// inspecting hangs it.
func TestWaitExecGivesUpOnAHungDaemon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := &fakeDocker{steps: []inspectStep{{}}, hung: true}
		start := time.Now()
		if _, err := waitExec(t.Context(), cli, "exec", nil); err == nil {
			t.Fatal("waited out a hung daemon without an error")
		}
		// Each try costs a timed-out subscription and inspection.
		try := 2*waitInspectTimeout + waitRetryInterval
		if waited := time.Since(start); waited < waitInspectGrace || waited > waitInspectGrace+2*try {
			t.Fatalf("gave up after %v", waited)
		}
	})
}

func TestWaitExecStopsWhenContainerIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := &fakeDocker{steps: []inspectStep{{err: errors.New("Error: No such container: abc")}}}
		if _, err := waitExec(t.Context(), cli, "exec", nil); !errors.Is(err, errContainerGone) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestWaitExecHonoursContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		cli := &fakeDocker{steps: []inspectStep{{running: true, pid: 9}}}
		if _, err := waitExec(ctx, cli, "exec", nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
		if cli.sub(0).ctx.Err() == nil {
			t.Fatal("subscription still open after Wait returned")
		}
	})
}
