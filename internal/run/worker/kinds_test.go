package worker_test

import (
	"context"
	"fmt"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"
)

// kindUses answers both handlers with result and err and records the
// handler ctx's cancel cause.
type kindUses struct {
	got    []string
	result app.AttemptResult
	err    error
	cause  error
	yield  <-chan struct{}
}

func (k *kindUses) add(s string, args ...any) { k.got = append(k.got, fmt.Sprintf(s, args...)) }

func (k *kindUses) FailAbandonedRunIn(context.Context, app.EndScope, app.GiveUp) error { return nil }

func (k *kindUses) RunAttempt(ctx context.Context, a app.Attempt) (app.AttemptResult, error) {
	k.cause = context.Cause(ctx)
	k.add("attempt %s canceled=%v gen=%d", a.Run, a.Canceled, a.Lease.Gen)
	return k.result, k.err
}
func (k *kindUses) WakeOnFacts(_ context.Context, j app.WakeJob, item string) error {
	k.add("wake %s %s", j.Branch, item)
	return k.err
}
func (k *kindUses) Run(ctx context.Context, p toolsapp.AwaitPayload, l kernel.LeaseRef, yield <-chan struct{}) error {
	k.cause, k.yield = context.Cause(ctx), yield
	k.add("await %s gen=%d", p.Scope.Exec, l.Gen)
	return k.err
}

func (k *kindUses) GivenUpIn(_ context.Context, _ store.Tx, item workdomain.ItemID) error {
	k.add("given up %s", item)
	return k.err
}

// kinds is run's registration with every use case on u.
func kinds(u *kindUses) []workapp.KindReg { return worker.Kinds(u, u, u, logicalclock.New(t0)) }

// t0 is the clock the tools.await rerun of an offline world is dated by.
var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func lookup(t *testing.T, regs []workapp.KindReg, name workdomain.KindName) workapp.KindReg {
	t.Helper()
	reg := workapp.NewRegistry()
	for _, r := range regs {
		if err := reg.Register(r); err != nil {
			t.Fatal(err)
		}
	}
	k, err := reg.Lookup(name)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// TestKindsSpecs: run.attempt is the old agentRunPolicy (no overall
// timeout, three lease expiries); run.wake is the old inbox wake, picked
// again every 30s until a run answers it (910e189
// internal/service/inbox.go:282-310); tools.await is the
// old agentRunPolicy too, fenced on its call's execution so a takeover
// reclaims the same lease; tools.await_local, fenced the same, has one
// attempt.
func TestKindsSpecs(t *testing.T) {
	regs := kinds(&kindUses{})
	type policy struct {
		max, attempts      int
		base, cap, timeout time.Duration
		retention          time.Duration
	}
	want := map[workdomain.KindName]policy{
		app.KindAttempt:    {workapp.Unbounded, 3, time.Second, 10 * time.Second, 0, 0},
		app.KindWake:       {16, math.MaxInt32, time.Second, 30 * time.Second, 30 * time.Second, time.Hour},
		toolsapp.KindAwait: {workapp.Unbounded, 3, time.Second, 10 * time.Second, 0, 0},
		// A call running in its holder's memory is lost with the holder:
		// the first takeover gives it up.
		toolsapp.KindAwaitLocal: {workapp.Unbounded, 0, time.Second, 10 * time.Second, 0, 0},
	}
	if len(regs) != len(want) {
		t.Fatalf("registered %d kinds, want %d", len(regs), len(want))
	}
	for _, r := range regs {
		s := r.Spec
		got := policy{r.MaxConcurrent, s.MaxAttempts, s.Backoff.Base, s.Backoff.Cap, s.Timeout, s.Retention}
		if got != want[r.Name] {
			t.Errorf("%s = %+v, want %+v", r.Name, got, want[r.Name])
		}
	}
	attempt, _ := app.EncodeAttempt(app.AttemptPayload{Run: "r1", Exec: "x1", Branch: "b1"})
	await, _ := toolsapp.EncodeAwait(awaitPayload)
	for _, c := range []struct {
		kind    workdomain.KindName
		payload []byte
		want    string
	}{
		{app.KindAttempt, attempt, kernel.WriterKey("b1")},
		{toolsapp.KindAwait, await, kernel.ExecFenceKey("x9")},
		{toolsapp.KindAwaitLocal, await, kernel.ExecFenceKey("x9")},
		{app.KindWake, []byte(`{}`), "work:item-1"},
	} {
		got, err := workdomain.FenceKeyFor(lookup(t, regs, c.kind).Spec, "item-1", c.payload)
		if err != nil || got != c.want {
			t.Errorf("%s fence = %q, %v; want %q", c.kind, got, err, c.want)
		}
	}
}

func failed(retry bool) workdomain.Outcome {
	return workdomain.Outcome{Kind: workdomain.OutcomeFailed, Retryable: retry, Class: "error"}
}

var succeeded = workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}

// TestKindsHandlers: each handler calls its use case and maps the result
// to work's outcome; tools.await's errors are final, so only a lease
// expiry spends one of its retries, and run.attempt's too but a database
// failure, which spends one as well; run.wake retries.
// An offline world reruns tools.await after machine's OfflineRetry without
// spending a retry; a yield goes to the next process.
func TestKindsHandlers(t *testing.T) {
	attempt, _ := app.EncodeAttempt(app.AttemptPayload{Run: "r1", Exec: "x1", Branch: "b1"})
	await, _ := toolsapp.EncodeAwait(awaitPayload)
	const awaitCall = "await x9 gen=4"
	offline := t0.Add(machinedomain.OfflineRetry)
	wake, _ := app.EncodeWake(app.WakeJob{Kind: app.WakeBranch, Owner: "o1", Branch: "b1"})
	const call = "attempt r1 canceled=false gen=4"
	deadline := time.Date(2026, 11, 7, 12, 2, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		kind    workdomain.KindName
		payload []byte
		result  app.AttemptResult
		err     error
		call    string
		want    workdomain.Outcome
	}{
		{"attempt done", app.KindAttempt, attempt, app.AttemptResult{Kind: app.ResultDone}, nil, call, succeeded},
		{"attempt done already recorded", app.KindAttempt, attempt, app.AttemptResult{Kind: app.ResultDone, Ended: true}, nil, call,
			workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Recorded: true}},
		{"attempt waits", app.KindAttempt, attempt, app.AttemptResult{Kind: app.ResultWait}, nil, call,
			workdomain.Outcome{Kind: workdomain.OutcomeParked}},
		{"attempt waits until a foreground deadline", app.KindAttempt, attempt, app.AttemptResult{Kind: app.ResultWait, Next: deadline},
			nil, call, workdomain.Outcome{Kind: workdomain.OutcomeParked, Next: &deadline}},
		{"attempt yields", app.KindAttempt, attempt, app.AttemptResult{Kind: app.ResultRetry}, nil, call,
			workdomain.Outcome{Kind: workdomain.OutcomeYielded}},
		{"attempt error is final", app.KindAttempt, attempt, app.AttemptResult{}, errBoom, call, failed(false)},
		{"attempt drain is final", app.KindAttempt, attempt, app.AttemptResult{}, workapp.ErrDraining, call, failed(false)},
		{"attempt redo budget spent retries", app.KindAttempt, attempt, app.AttemptResult{},
			fmt.Errorf("commit round: %w", store.ErrRetryable), call, failed(true)},
		{"attempt unknown commit retries", app.KindAttempt, attempt, app.AttemptResult{},
			fmt.Errorf("end run: %w", store.ErrCommitUnknown), call, failed(true)},
		{"attempt Tx past its deadline retries", app.KindAttempt, attempt, app.AttemptResult{},
			fmt.Errorf("%w: %w", store.ErrTxAborted, context.DeadlineExceeded), call, failed(true)},
		{"attempt malformed payload", app.KindAttempt, []byte(`{"run":"r1"}`), app.AttemptResult{}, nil, "", failed(false)},
		{"attempt not json", app.KindAttempt, []byte(`x`), app.AttemptResult{}, nil, "", failed(false)},
		{"attempt bad payload is final", app.KindAttempt, []byte(`{}`), app.AttemptResult{}, nil, "", failed(false)},
		{"attempt lost lease yields", app.KindAttempt, attempt, app.AttemptResult{}, store.ErrLeaseLost, call,
			workdomain.Outcome{Kind: workdomain.OutcomeYielded}},
		{"branch wake", app.KindWake, wake, app.AttemptResult{}, nil, "wake b1 item-1", succeeded},
		{"wake error retries", app.KindWake, wake, app.AttemptResult{}, errBoom, "wake b1 item-1", failed(true)},
		{"wake lost lease yields", app.KindWake, wake, app.AttemptResult{}, store.ErrLeaseLost, "wake b1 item-1",
			workdomain.Outcome{Kind: workdomain.OutcomeYielded}},
		{"wake not json", app.KindWake, []byte(`x`), app.AttemptResult{}, nil, "", failed(false)},
		{"wake obsolete kind", app.KindWake, []byte(`{"kind":"run","run":"r1"}`), app.AttemptResult{}, nil, "", failed(false)},
		{"wake bad payload is final", app.KindWake, []byte(`{}`), app.AttemptResult{}, nil, "", failed(false)},
		{"await done", toolsapp.KindAwait, await, app.AttemptResult{}, nil, awaitCall, succeeded},
		{"await offline reruns", toolsapp.KindAwait, await, app.AttemptResult{}, toolsdomain.ErrWorldOffline, awaitCall,
			workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &offline}},
		{"await yields", toolsapp.KindAwait, await, app.AttemptResult{}, toolsapp.ErrYielded, awaitCall,
			workdomain.Outcome{Kind: workdomain.OutcomeYielded}},
		{"await lost lease yields", toolsapp.KindAwait, await, app.AttemptResult{}, store.ErrLeaseLost, awaitCall,
			workdomain.Outcome{Kind: workdomain.OutcomeYielded}},
		{"await error is final", toolsapp.KindAwait, await, app.AttemptResult{}, errBoom, awaitCall, failed(false)},
		{"await bad payload is final", toolsapp.KindAwait, []byte(`{`), app.AttemptResult{}, nil, "", failed(false)},
		{"local await done", toolsapp.KindAwaitLocal, await, app.AttemptResult{}, nil, awaitCall, succeeded},
		{"local await error is final", toolsapp.KindAwaitLocal, await, app.AttemptResult{}, errBoom, awaitCall, failed(false)},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := &kindUses{result: c.result, err: c.err}
			k := lookup(t, kinds(u), c.kind)
			got := k.Handler.Handle(t.Context(), workapp.AttemptInput{ItemID: "item-1", Kind: c.kind,
				Payload: c.payload, Lease: kernel.LeaseRef{Key: "k", Gen: 4}})
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("outcome = %+v, want %+v", got, c.want)
			}
			var want []string
			if c.call != "" {
				want = []string{c.call}
			}
			if !slices.Equal(u.got, want) {
				t.Errorf("calls = %q, want %q", u.got, want)
			}
		})
	}
}

// A deadline error is a store fault only while the attempt's own ctx
// lives: once that has ended, the process gave the attempt up and the
// error stays final.
func TestAttemptDeadlineOfItsOwnCtxIsFinal(t *testing.T) {
	attempt, _ := app.EncodeAttempt(app.AttemptPayload{Run: "r1", Exec: "x1", Branch: "b1"})
	ctx, cancel := context.WithDeadline(t.Context(), t0)
	defer cancel()
	u := &kindUses{err: fmt.Errorf("loop: attempt given up: %w", context.DeadlineExceeded)}
	got := lookup(t, kinds(u), app.KindAttempt).Handler.Handle(ctx, workapp.AttemptInput{ItemID: "item-1",
		Kind: app.KindAttempt, Payload: attempt, Lease: kernel.LeaseRef{Key: "k", Gen: 4}})
	if !reflect.DeepEqual(got, failed(false)) {
		t.Errorf("outcome = %+v, want final", got)
	}
}

// A drain yields a tools.await attempt to the next process, but not a
// tools.await_local one: its call runs in this process's memory and
// cannot move, so it may still finish within the drain's grace.
func TestLocalAwaitIgnoresTheDrain(t *testing.T) {
	await, _ := toolsapp.EncodeAwait(awaitPayload)
	drain := make(chan struct{})
	for kind, want := range map[workdomain.KindName]<-chan struct{}{toolsapp.KindAwait: drain, toolsapp.KindAwaitLocal: nil} {
		u := &kindUses{}
		lookup(t, kinds(u), kind).Handler.Handle(t.Context(), workapp.AttemptInput{ItemID: "item-1", Kind: kind,
			Payload: await, Lease: kernel.LeaseRef{Key: "k", Gen: 4}, Yield: drain})
		if u.yield != want {
			t.Errorf("%s: yield passed on = %v, want %v", kind, u.yield != nil, want != nil)
		}
	}
}

// TestAttemptCausePasses: the handler ctx's cause reaches the attempt and
// the background call as it is: a stop is the StopWatch's
// execdomain.ErrStopped, which kills a background call's process; a drain or
// a timeout only detaches.
func TestAttemptCausePasses(t *testing.T) {
	attempt, _ := app.EncodeAttempt(app.AttemptPayload{Run: "r1", Exec: "x1", Branch: "b1"})
	await, _ := toolsapp.EncodeAwait(awaitPayload)
	for _, c := range []struct {
		kind    workdomain.KindName
		payload []byte
		causes  []error
	}{
		{app.KindAttempt, attempt, []error{execdomain.Stopped(execdomain.StopUser), workapp.ErrDraining}},
		{toolsapp.KindAwait, await, []error{execdomain.Stopped(execdomain.StopUser), workapp.ErrDraining, workapp.ErrTimedOut}},
	} {
		for _, cause := range c.causes {
			t.Run(string(c.kind)+"/"+cause.Error(), func(t *testing.T) {
				u := &kindUses{result: app.AttemptResult{Kind: app.ResultDone}}
				ctx, cancel := context.WithCancelCause(t.Context())
				cancel(cause)
				lookup(t, kinds(u), c.kind).Handler.Handle(ctx, workapp.AttemptInput{ItemID: "i", Payload: c.payload})
				if u.cause != cause {
					t.Fatalf("cause = %v, want %v", u.cause, cause)
				}
			})
		}
	}
}
