//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

const (
	monitorID = "m0123456789abcdef0123456789abcdef"
	stopTree  = kernel.TreeID("tree-1")
)

type stopCall struct {
	owner kernel.OwnerID
	tree  kernel.TreeID
	id    string
}

// fakeStopper answers every stop with text and err and records the calls.
type fakeStopper struct {
	mu    sync.Mutex
	calls []stopCall
	text  string
	err   error
}

func (f *fakeStopper) StopTask(_ context.Context, sc toolrt.Scope, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, stopCall{owner: sc.Owner, tree: sc.Tree, id: id})
	return f.text, f.err
}

func (f *fakeStopper) seen() []stopCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]stopCall(nil), f.calls...)
}

var _ toolrt.TaskStopper = (*fakeStopper)(nil)

// countedSessions is the sessions fake that records which ids reached
// execution's stop.
type countedSessions struct {
	*sessions
	mu  sync.Mutex
	ids []kernel.ExecID
}

func (c *countedSessions) StopTask(ctx context.Context, sc execapp.ToolScope, id kernel.ExecID) (execapp.TaskStopped, error) {
	c.mu.Lock()
	c.ids = append(c.ids, id)
	c.mu.Unlock()
	return c.sessions.StopTask(ctx, sc, id)
}

func (c *countedSessions) stopped() []kernel.ExecID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]kernel.ExecID(nil), c.ids...)
}

// stopEnv is an env whose TaskStop has stopper (nil allowed) beside a
// sessions fake.
type stopEnv struct {
	*env
	s *countedSessions
}

func newStopEnv(t *testing.T, stopper toolrt.TaskStopper) stopEnv {
	t.Helper()
	s := &countedSessions{sessions: newSessions(wallClock{})}
	e := newEnv(t, generalTools(app.GeneralDeps{Sessions: s, Reads: s, TaskStopper: stopper}))
	return stopEnv{env: e, s: s}
}

// stop runs TaskStop with task_id in tree stopTree.
func (e stopEnv) stop(t *testing.T, taskID string) toolrt.Outcome {
	t.Helper()
	inv := e.inv(domain.ToolTaskStop, `{"task_id":"`+taskID+`"}`)
	inv.Tree = stopTree
	return e.exec(t, inv)
}

// A Monitor-form id goes to the stopper with the call's owner and tree and
// the trimmed id; its text is the result as is, and execution never sees
// the id.
func TestTaskStopMonitorIDGoesToStopper(t *testing.T) {
	t.Parallel()
	want := `{"id":"` + monitorID + `","tool":"Monitor","status":"cancelled"}`
	f := &fakeStopper{text: want}
	e := newStopEnv(t, f)
	wantExact(t, e.stop(t, "  "+monitorID+"\\n"), false, want)
	if got := f.seen(); len(got) != 1 || got[0] != (stopCall{owner: owner, tree: stopTree, id: monitorID}) {
		t.Fatalf("stopper calls = %+v, want one for %s in %s", got, monitorID, stopTree)
	}
	if got := e.s.stopped(); len(got) != 0 {
		t.Fatalf("execution saw %v, want no call", got)
	}
}

// Whatever the stopper does not find reads as today's missing task, so a
// foreign or unknown Monitor is indistinguishable from a missing one.
func TestTaskStopMonitorNotFound(t *testing.T) {
	t.Parallel()
	for _, err := range []error{toolrt.ErrTaskNotFound, fmt.Errorf("monitor %s: %w", monitorID, toolrt.ErrTaskNotFound)} {
		f := &fakeStopper{err: err}
		e := newStopEnv(t, f)
		wantExact(t, e.stop(t, monitorID), true, errText("background task not found"))
		if len(f.seen()) != 1 || len(e.s.stopped()) != 0 {
			t.Fatalf("stopper calls %v, execution calls %v; want one and none", f.seen(), e.s.stopped())
		}
	}
}

// With no stopper wired, a Monitor-form id answers as it did before
// Monitors existed.
func TestTaskStopMonitorIDWithoutStopper(t *testing.T) {
	t.Parallel()
	e := newStopEnv(t, nil)
	wantExact(t, e.stop(t, monitorID), true, errText("background task not found"))
}

// Any other stopper failure is settled as a tool failure is: an error
// result, an unreachable world in the words the model can act on.
func TestTaskStopMonitorFailure(t *testing.T) {
	t.Parallel()
	f := &fakeStopper{err: errors.New("database down")}
	wantExact(t, newStopEnv(t, f).stop(t, monitorID), true, errText("database down"))

	f = &fakeStopper{err: fmt.Errorf("check: %w", execenv.ErrUnavailable)}
	o := newStopEnv(t, f).stop(t, monitorID)
	if !o.IsError || !strings.Contains(text(o), "temporarily unreachable") {
		t.Fatalf("unavailable = %q (IsError %v), want the offline error result", text(o), o.IsError)
	}
}

// Every id not in a Monitor's form takes execution's path exactly as
// before: the same result with or without a stopper wired, the stopper
// never called. Near misses of the form and a machine id are among them.
func TestTaskStopOtherIDsUnchanged(t *testing.T) {
	t.Parallel()
	hex32 := strings.TrimPrefix(monitorID, "m")
	machine := kernel.ExecID("m" + hex32[:24])
	other := kernel.ExecID("x" + hex32)
	ids := []string{string(other), string(machine), "absent", "a b", "",
		"m" + hex32[:31], "m" + strings.ToUpper(hex32), "M" + hex32, "m" + hex32 + "0"}
	results := map[bool][]string{}
	for _, wired := range []bool{false, true} {
		f := &fakeStopper{text: "stopper"}
		var stopper toolrt.TaskStopper
		if wired {
			stopper = f
		}
		e := newStopEnv(t, stopper)
		e.s.mu.Lock()
		for _, id := range []kernel.ExecID{other, machine} {
			e.s.tasks[id] = &task{view: execapp.TaskView{ID: id, Tool: "WebFetch", Status: execapp.TaskRunning}}
		}
		e.s.mu.Unlock()
		for _, id := range ids {
			o := e.stop(t, id)
			results[wired] = append(results[wired], fmt.Sprintf("%v %s", o.IsError, text(o)))
		}
		if len(f.seen()) != 0 {
			t.Fatalf("stopper called with %+v", f.seen())
		}
		if got := e.s.stopped(); !slices.Contains(got, other) || !slices.Contains(got, machine) {
			t.Fatalf("execution saw %v, want %s and %s among them", got, other, machine)
		}
	}
	for i, id := range ids {
		if results[true][i] != results[false][i] {
			t.Errorf("TaskStop(%q) = %s with a stopper, %s without", id, results[true][i], results[false][i])
		}
	}
	if got := results[true][1]; !strings.HasPrefix(got, `false {"id":"`+string(machine)+`"`) {
		t.Fatalf("machine id = %s, want its task view from execution", got)
	}
	for _, r := range results[true][2:] {
		if r != "true "+errText("background task not found") {
			t.Fatalf("missing id = %s, want the missing task's words", r)
		}
	}
}
