//go:build darwin || linux || windows

package hostexec

import (
	"context"
	"path/filepath"
	"sort"
	"time"
)

// Active reports how many commands or calls this Executor is currently
// running: the greater of its live supervised processes and its unfinished
// calls.
func (e *Executor) Active() int {
	e.pmu.Lock()
	procs := len(e.live)
	e.pmu.Unlock()

	e.mu.Lock()
	calls := 0
	for _, cl := range e.calls {
		if cl.doneAt.IsZero() {
			calls++
		}
	}
	e.mu.Unlock()
	return max(procs, calls)
}

// TryCloseIdle atomically verifies that no calls or supervised processes are
// active and closes the Executor under the same lock so no concurrent Call can
// slip in. When active > 0 it leaves the Executor open and returns (active, false).
func (e *Executor) TryCloseIdle() (int, bool) {
	e.mu.Lock()
	e.pmu.Lock()
	procs := len(e.live)
	calls := 0
	for _, cl := range e.calls {
		if cl.doneAt.IsZero() {
			calls++
		}
	}
	if active := max(procs, calls); active > 0 {
		e.pmu.Unlock()
		e.mu.Unlock()
		return active, false
	}
	e.closed, e.send = true, nil
	e.stop()
	e.pmu.Unlock()
	e.mu.Unlock()
	e.previews.closeAll(true)
	return 0, true
}

// Open lists the calls this Executor still has, for a reconnect's hello:
// running, or ended with chunks the server has not acked.
func (e *Executor) Open() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for id, cl := range e.calls {
		if cl.doneAt.IsZero() || len(cl.unacked) > 0 {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// pending reports whether any call is running or has unacked chunks a
// connection could still take; offline, nothing would take them.
func (e *Executor) pending() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.send == nil {
		return false
	}
	for _, cl := range e.calls {
		if cl.doneAt.IsZero() || len(cl.unacked) > 0 {
			return true
		}
	}
	return false
}

// StopGrace is how long a stopped command gets between TERM and KILL.
const StopGrace = 2 * time.Second

// Shutdown is the daemon's user stopping it: every command it started
// this boot is stopped (TERM, StopGrace, KILL), so the calls reading them
// end with their exit, and every call still running is cancelled; it then
// waits until the attached connection acked every chunk, or ctx ends (at
// once when none is attached), and closes. A command records its end,
// which the next daemon reports.
func (e *Executor) Shutdown(ctx context.Context) {
	recs := e.allRecords()
	for _, rec := range recs {
		if m, ok := readMeta(rec); ok && m.Boot == e.boot && m.owns() {
			m.signal(stopTerm)
		}
	}
	deadline := time.Now().Add(StopGrace)
	for _, rec := range recs {
		e.pmu.Lock()
		l := e.live[rec]
		e.pmu.Unlock()
		_ = e.waitEnd(ctx, rec, l, time.Until(deadline))
		if m, ok := readMeta(rec); ok && m.Boot == e.boot && m.owns() {
			m.signal(stopKill)
		}
		_ = e.waitEnd(ctx, rec, l, shimGone)
	}
	// The reads and waits of the stopped commands end with their exits;
	// what still runs after that is cancelled.
	e.settle(ctx, endsSeen)
	e.mu.Lock()
	for _, cl := range e.calls {
		if cl.doneAt.IsZero() {
			cl.cancelled = true
			cl.cancel()
		}
	}
	e.mu.Unlock()
	e.settle(ctx, 0)
	e.Close()
}

// endsSeen bounds how long a call reading a stopped command takes to see
// its end.
const endsSeen = time.Second

// settle waits until no call runs or has unacked chunks, for at most d
// (0: until ctx ends).
func (e *Executor) settle(ctx context.Context, d time.Duration) {
	var limit <-chan time.Time
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		limit = t.C
	}
	for e.pending() {
		select {
		case <-ctx.Done():
			return
		case <-limit:
			return
		case <-time.After(pollEvery):
		}
	}
}

// allRecords lists the process records of every world.
func (e *Executor) allRecords() []string {
	worlds, _ := filepath.Glob(filepath.Join(e.dir, "worlds", "*")) // fixed pattern; malformed pattern is impossible
	var recs []string
	for _, w := range worlds {
		recs = append(recs, e.records(w)...)
	}
	return recs
}

// Shell is the shell a call's script runs in.
func (e *Executor) Shell() string { return e.shell }
