package worker_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
	"github.com/mochyai/mochy/internal/work/worker"
)

// purgeItems records the purges it was asked for; err fails them.
type purgeItems struct {
	items
	limits []int
	kinds  []domain.KindName
	err    error
}

func (p *purgeItems) Purge(_ context.Context, _ time.Time, specs map[domain.KindName]domain.KindSpec, limit int) (int, error) {
	p.limits = append(p.limits, limit)
	for k := range specs {
		p.kinds = append(p.kinds, k)
	}
	return 0, p.err
}

// TestKindsSpec: work.purge is the old purgePolicy, one at a time.
func TestKindsSpec(t *testing.T) {
	regs := worker.Kinds(&purgeItems{}, app.NewRegistry(), logicalclock.New(time.Now()))
	if len(regs) != 1 || regs[0].Name != app.PurgeKind || regs[0].MaxConcurrent != 1 {
		t.Fatalf("registrations = %+v", regs)
	}
	want := domain.KindSpec{MaxAttempts: 5, Timeout: 30 * time.Second, Retention: time.Hour,
		Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
	if !reflect.DeepEqual(regs[0].Spec, want) {
		t.Errorf("spec = %+v, want %+v", regs[0].Spec, want)
	}
}

// TestKindsHandler: one round clears at most 64 items of the registered
// kinds and reruns after the old sweep's 45s; a store error retries.
func TestKindsHandler(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	next := t0.Add(45 * time.Second)
	for _, c := range []struct {
		name string
		err  error
		want domain.Outcome
	}{
		{"reruns", nil, domain.Outcome{Kind: domain.OutcomeSucceeded, Next: &next}},
		{"store error retries", store.ErrNotFound, domain.Outcome{Kind: domain.OutcomeFailed, Retryable: true, Class: "store"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &purgeItems{err: c.err}
			reg := app.NewRegistry()
			regs := worker.Kinds(p, reg, logicalclock.New(t0))
			if err := reg.Register(regs[0]); err != nil {
				t.Fatal(err)
			}
			got := regs[0].Handler.Handle(t.Context(), app.AttemptInput{ItemID: "i"})
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("outcome = %+v, want %+v", got, c.want)
			}
			if !reflect.DeepEqual(p.limits, []int{64}) || !reflect.DeepEqual(p.kinds, []domain.KindName{app.PurgeKind}) {
				t.Errorf("purged limits %v kinds %v", p.limits, p.kinds)
			}
		})
	}
}

// enqueues records the work.purge requests.
type enqueues struct{ got []app.EnqueueReq }

func (e *enqueues) EnqueueTx(_ context.Context, _ store.Tx, req app.EnqueueReq) (domain.ItemID, bool, error) {
	e.got = append(e.got, req)
	return "i", true, nil
}

// TestJoinPurge: every process joins the one work.purge item under its
// fixed key, which reschedules itself.
func TestJoinPurge(t *testing.T) {
	e := &enqueues{}
	if err := worker.JoinPurge(t.Context(), nil, e); err != nil {
		t.Fatal(err)
	}
	want := []app.EnqueueReq{{Kind: app.PurgeKind, Key: "work.purge", Payload: []byte("work.purge")}}
	if !reflect.DeepEqual(e.got, want) {
		t.Errorf("enqueued %+v, want %+v", e.got, want)
	}
}
