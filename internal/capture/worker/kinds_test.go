package worker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/capture/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type sweeps struct {
	n   int
	err error
}

func (s *sweeps) Sweep(context.Context) error { s.n++; return s.err }

// Every sweep schedules the next an hour on, a failed one too: the item
// never ends, so retention never stops (the old loop logged and waited for
// the next hour).
func TestSweepReschedulesHourly(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, err := range map[string]error{"done": nil, "failed": errors.New("store down")} {
		t.Run(name, func(t *testing.T) {
			s := &sweeps{err: err}
			regs := worker.Kinds(s, logicalclock.New(at))
			if len(regs) != 1 || regs[0].Name != worker.SweepKind || regs[0].MaxConcurrent != 1 {
				t.Fatalf("registrations %+v", regs)
			}
			if err := workdomain.ValidateSpec(regs[0].Spec); err != nil {
				t.Fatal(err)
			}
			out := regs[0].Handler.Handle(context.Background(), workapp.AttemptInput{})
			if s.n != 1 || out.Kind != workdomain.OutcomeSucceeded || out.Next == nil || !out.Next.Equal(at.Add(time.Hour)) {
				t.Fatalf("outcome %+v after %d sweeps", out, s.n)
			}
		})
	}
}

type enqueuer struct{ got []workapp.EnqueueReq }

func (e *enqueuer) EnqueueTx(_ context.Context, _ store.Tx, r workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	e.got = append(e.got, r)
	return "i1", true, nil
}

// Every process joins the one item under a fixed key, due at once.
func TestJoinSweepUsesOneKey(t *testing.T) {
	e := &enqueuer{}
	for range 2 {
		if err := worker.JoinSweep(context.Background(), nil, e); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.got) != 2 || e.got[0].Key != e.got[1].Key || e.got[0].Key == "" || e.got[0].Kind != worker.SweepKind || !e.got[0].Due.IsZero() {
		t.Fatalf("enqueued %+v", e.got)
	}
}
