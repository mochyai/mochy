package worker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type fakeSweeper struct {
	calls int
	err   error
}

func (f *fakeSweeper) SweepStep(_ context.Context) error {
	f.calls++
	return f.err
}

type fakeEnqueuer struct {
	reqs []workapp.EnqueueReq
}

func (f *fakeEnqueuer) EnqueueTx(_ context.Context, _ store.Tx, req workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	f.reqs = append(f.reqs, req)
	return "item-1", true, nil
}

func TestSweepKindsAndJoin(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	clk := logicalclock.New(t0)
	sw := &fakeSweeper{}
	regs := worker.Kinds(sw, clk)
	if len(regs) != 1 || regs[0].Name != worker.SweepKind {
		t.Fatalf("regs = %+v", regs)
	}
	out := regs[0].Handler.Handle(t.Context(), workapp.AttemptInput{})
	if sw.calls != 1 || out.Kind != workdomain.OutcomeSucceeded || out.Next == nil || !out.Next.Equal(t0.Add(worker.SweepEvery)) {
		t.Fatalf("success outcome = %+v (calls=%d)", out, sw.calls)
	}

	// Failed pass still reschedules so sweeps never stop permanently.
	sw.err = errors.New("temporary db error")
	out = regs[0].Handler.Handle(t.Context(), workapp.AttemptInput{})
	if sw.calls != 2 || out.Kind != workdomain.OutcomeSucceeded || out.Next == nil {
		t.Fatalf("error outcome = %+v (calls=%d)", out, sw.calls)
	}

	enq := &fakeEnqueuer{}
	if err := worker.JoinSweep(t.Context(), nil, enq); err != nil {
		t.Fatal(err)
	}
	if len(enq.reqs) != 1 || enq.reqs[0].Kind != worker.SweepKind || enq.reqs[0].Key != "env.sweep" {
		t.Fatalf("enqueued = %+v", enq.reqs)
	}
}

func TestSweepKindsWithPreSweepDefersUntilReconciled(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	clk := logicalclock.New(t0)
	sw := &fakeSweeper{}
	preErr := errors.New("docker temporarily unreachable")
	regs := worker.Kinds(sw, clk, func(context.Context) error {
		return preErr
	})
	out := regs[0].Handler.Handle(t.Context(), workapp.AttemptInput{})
	if sw.calls != 0 || out.Kind != workdomain.OutcomeSucceeded || out.Next == nil {
		t.Fatalf("preSweep error should defer SweepStep: out=%+v calls=%d", out, sw.calls)
	}
	preErr = nil
	out = regs[0].Handler.Handle(t.Context(), workapp.AttemptInput{})
	if sw.calls != 1 || out.Kind != workdomain.OutcomeSucceeded || out.Next == nil {
		t.Fatalf("after preSweep succeeds SweepStep should run: out=%+v calls=%d", out, sw.calls)
	}
}
