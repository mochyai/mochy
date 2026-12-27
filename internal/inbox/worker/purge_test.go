package worker_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/worker"
	mstore "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func TestPurgeKindsSpec(t *testing.T) {
	s := &store{}
	regs := worker.PurgeKinds(worker.NewJobs(s.deps(), &clock{now: t0}), logicalclock.New(t0))
	if len(regs) != 1 || regs[0].Name != worker.KindPurge {
		t.Fatalf("registrations = %+v", regs)
	}
	r := regs[0]
	sp := r.Spec
	if r.MaxConcurrent != 1 || sp.MaxAttempts != 3 || sp.Timeout != 10*time.Minute ||
		sp.Retention != time.Hour || sp.Backoff.Base != time.Second || sp.Backoff.Cap != time.Minute {
		t.Fatalf("purge kind = %d %+v", r.MaxConcurrent, sp)
	}
}

// Every purge schedules the next an hour on, a failed one too: the item
// never ends, so the passes never stop.
func TestPurgeReschedulesHourly(t *testing.T) {
	cut := t0.Add(-app.DefaultRetention).Format(time.RFC3339)
	pres := t0.Add(-app.PresenceRetention).Format(time.RFC3339)
	for _, tc := range []struct {
		name string
		err  error
		want []string
	}{
		{"done", nil, []string{"items.purge " + cut, "presence.purge " + pres}},
		{"failed", errors.New("store down"), []string{"items.purge " + cut}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &store{err: tc.err}
			reg := workapp.NewRegistry()
			for _, k := range worker.PurgeKinds(worker.NewJobs(s.deps(), &clock{now: t0}), logicalclock.New(t0)) {
				if rerr := reg.Register(k); rerr != nil {
					t.Fatal(rerr)
				}
			}
			k, lerr := reg.Lookup(worker.KindPurge)
			if lerr != nil || k.MaxConcurrent != 1 {
				t.Fatalf("inbox.purge %+v: %v", k, lerr)
			}
			out := k.Handler.Handle(t.Context(), workapp.AttemptInput{})
			if !slices.Equal(s.log, tc.want) || out.Kind != workdomain.OutcomeSucceeded ||
				out.Next == nil || !out.Next.Equal(t0.Add(worker.PurgeEvery)) {
				t.Fatalf("outcome %+v after %v, want %v", out, s.log, tc.want)
			}
		})
	}
}

type enqueuer struct{ got []workapp.EnqueueReq }

func (e *enqueuer) EnqueueTx(_ context.Context, _ mstore.Tx, req workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	e.got = append(e.got, req)
	return "", true, nil
}

// JoinPurge queues the one inbox.purge item, due now, under its fixed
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
	if a.Kind != worker.KindPurge || a.Key == "" || !a.Due.IsZero() || b.Kind != a.Kind || b.Key != a.Key || string(b.Payload) != string(a.Payload) {
		t.Fatalf("requests %+v", e.got)
	}
}
