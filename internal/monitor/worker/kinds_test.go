package worker_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/monitor/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// fires records what the registration calls and answers with out and err.
type fires struct {
	got []string
	out workdomain.Outcome
	err error
}

var at = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func (f *fires) Fire(_ context.Context, in workapp.AttemptInput) workdomain.Outcome {
	f.got = append(f.got, "fire "+string(in.Payload))
	return f.out
}

func (f *fires) Stream(_ context.Context, in workapp.AttemptInput) workdomain.Outcome {
	f.got = append(f.got, "stream "+string(in.Payload))
	return f.out
}

func (f *fires) Terminated(_ context.Context, _ store.Tx, id domain.ID, dead bool) error {
	if dead {
		f.got = append(f.got, "dead "+string(id))
	} else {
		f.got = append(f.got, "voided "+string(id))
	}
	return f.err
}

func (f *fires) Purge(context.Context) error {
	f.got = append(f.got, "purge")
	return f.err
}

func registry(t *testing.T, f *fires) *workapp.Registry {
	t.Helper()
	reg := workapp.NewRegistry()
	for _, k := range worker.Kinds(f, logicalclock.New(at)) {
		if err := reg.Register(k); err != nil {
			t.Fatal(err)
		}
	}
	return reg
}

func TestKindsRegisterMonitorFire(t *testing.T) {
	f := &fires{out: workdomain.Outcome{Kind: workdomain.OutcomeYielded}}
	reg := registry(t, f)
	if names := reg.Names(); !slices.Equal(names, []workdomain.KindName{domain.KindFire, worker.PurgeKind, domain.KindStream}) {
		t.Fatalf("kinds %v", names)
	}
	k, err := reg.Lookup(domain.KindFire)
	if err != nil {
		t.Fatal(err)
	}
	s := k.Spec
	switch {
	case s.MaxAttempts != 20 || s.Retention != time.Hour || k.MaxConcurrent != 8:
		t.Fatalf("spec %+v, concurrency %d", s, k.MaxConcurrent)
	case s.Timeout != domain.CheckTimeout+domain.KillGrace+time.Minute:
		t.Fatalf("timeout %v must cover a check, its kill and a minute around it", s.Timeout)
	case s.Backoff.Base != 5*time.Second || s.Backoff.Cap != 5*time.Minute:
		t.Fatalf("backoff %+v", s.Backoff)
	}
	if out := k.Handler.Handle(t.Context(), workapp.AttemptInput{Payload: []byte("m1")}); out != f.out || !slices.Equal(f.got, []string{"fire m1"}) {
		t.Fatalf("handler %+v, calls %v", out, f.got)
	}
}

// monitor.stream follows a stream for as long as an attempt lasts, with
// monitor.fire's retry budget and every stream at once.
func TestKindsRegisterMonitorStream(t *testing.T) {
	f := &fires{out: workdomain.Outcome{Kind: workdomain.OutcomeYielded}}
	k, err := registry(t, f).Lookup(domain.KindStream)
	if err != nil {
		t.Fatal(err)
	}
	s := k.Spec
	switch {
	case s.Timeout != 0:
		t.Fatalf("timeout %v: an attempt follows its stream for an hour", s.Timeout)
	case s.MaxAttempts != 20 || s.Retention != time.Hour || k.MaxConcurrent != workapp.Unbounded:
		t.Fatalf("spec %+v, concurrency %d", s, k.MaxConcurrent)
	case s.Backoff.Base != 5*time.Second || s.Backoff.Cap != 5*time.Minute:
		t.Fatalf("backoff %+v", s.Backoff)
	}
	if out := k.Handler.Handle(t.Context(), workapp.AttemptInput{Payload: []byte("m1")}); out != f.out || !slices.Equal(f.got, []string{"stream m1"}) {
		t.Fatalf("handler %+v, calls %v", out, f.got)
	}
}

// The hook of either kind hands a Dead item and a voided one to the
// monitor, with its error; a Succeeded item, which its close ended, does
// not reach it.
func TestTerminalHandsDeadAndVoidedItemsToTheMonitor(t *testing.T) {
	for _, kind := range []workdomain.KindName{domain.KindFire, domain.KindStream} {
		t.Run(string(kind), func(t *testing.T) { testTerminal(t, kind) })
	}
}

func testTerminal(t *testing.T, kind workdomain.KindName) {
	boom := errors.New("end failed")
	f := &fires{err: boom}
	spec, err := registry(t, f).Spec(kind)
	if err != nil {
		t.Fatal(err)
	}
	it, _, err := workdomain.NewItem("i1", kind, "monitor:m1", []byte("m1"), time.Time{}, spec)
	if err != nil {
		t.Fatal(err)
	}
	hook := worker.Terminal(f)[kind]
	if err := hook(t.Context(), nil, *it, workdomain.ItemTerminated{State: workdomain.Succeeded}, kernel.LeaseRef{}); err != nil || len(f.got) != 0 {
		t.Fatalf("succeeded: %v, calls %v", err, f.got)
	}
	for _, st := range []workdomain.ItemState{workdomain.Dead, workdomain.Cancelled} {
		if err := hook(t.Context(), nil, *it, workdomain.ItemTerminated{State: st}, kernel.LeaseRef{}); !errors.Is(err, boom) {
			t.Fatalf("state %v: %v, want the monitor's error", st, err)
		}
	}
	if !slices.Equal(f.got, []string{"dead m1", "voided m1"}) {
		t.Fatalf("calls %v", f.got)
	}
}

// Every purge schedules the next an hour on, a failed one too: the item
// never ends, so the purges never stop.
func TestPurgeReschedulesHourly(t *testing.T) {
	for name, err := range map[string]error{"done": nil, "failed": errors.New("store down")} {
		t.Run(name, func(t *testing.T) {
			f := &fires{err: err}
			k, lerr := registry(t, f).Lookup(worker.PurgeKind)
			if lerr != nil || k.MaxConcurrent != 1 {
				t.Fatalf("monitor.purge %+v: %v", k, lerr)
			}
			out := k.Handler.Handle(t.Context(), workapp.AttemptInput{})
			if !slices.Equal(f.got, []string{"purge"}) || out.Kind != workdomain.OutcomeSucceeded ||
				out.Next == nil || !out.Next.Equal(at.Add(worker.PurgeEvery)) {
				t.Fatalf("outcome %+v after %v", out, f.got)
			}
		})
	}
}

type enqueuer struct{ got []workapp.EnqueueReq }

func (e *enqueuer) EnqueueTx(_ context.Context, _ store.Tx, req workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	e.got = append(e.got, req)
	return "", true, nil
}

// JoinPurge queues the one monitor.purge item, due now, under its fixed
// key, so every process joins the same item.
func TestJoinPurgeQueuesTheOneItem(t *testing.T) {
	e := &enqueuer{}
	for range 2 {
		if err := worker.JoinPurge(t.Context(), nil, e); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.got) != 2 {
		t.Fatalf("requests %+v", e.got)
	}
	a, b := e.got[0], e.got[1]
	if a.Kind != worker.PurgeKind || a.Key == "" || !a.Due.IsZero() || b.Kind != a.Kind || b.Key != a.Key || string(b.Payload) != string(a.Payload) {
		t.Fatalf("requests %+v", e.got)
	}
}
