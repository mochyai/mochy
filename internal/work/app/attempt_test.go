package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/domain"
)

// blocking records the cancel cause and returns out once ctx ends.
type blocking struct {
	started chan AttemptInput
	cause   chan error
	out     domain.Outcome
}

func newBlocking(out domain.Outcome) *blocking {
	return &blocking{started: make(chan AttemptInput, 1), cause: make(chan error, 1), out: out}
}

func (b *blocking) Handle(ctx context.Context, in AttemptInput) domain.Outcome {
	b.started <- in
	<-ctx.Done()
	b.cause <- context.Cause(ctx)
	return b.out
}

// start claims one item as p, as ClaimLoop does, and runs it in the
// background.
func (e *env) start(t *testing.T, p *Process, id domain.ItemID) (AttemptInput, <-chan struct{}) {
	t.Helper()
	reg, _ := e.kinds.Lookup("k")
	held, release := p.live.Hold(context.Background(), "")
	in, err := e.items.Acquire(held, id, e.clock.Now(), reg.Spec)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer release()
		RunAttempt{Items: e.items, Clock: e.clock, Process: p}.Do(held, in, reg)
	}()
	return in, done
}

// claimAs takes id for holder without running it, as a process that then
// crashes or stalls.
func (e *env) claimAs(t *testing.T, holder domain.HolderID, id domain.ItemID) AttemptInput {
	t.Helper()
	held, _ := newFakeLive(holder).Hold(context.Background(), "")
	in, err := e.items.Acquire(held, id, e.clock.Now(), testKindSpec())
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func TestCancelCauses(t *testing.T) {
	cases := []struct {
		name    string
		out     domain.Outcome
		trigger func(e *env, p *Process, in AttemptInput)
		want    error
		state   domain.ItemState
		ends    int
	}{
		{"deadline", domain.Outcome{Kind: domain.OutcomeTimedOut}, func(e *env, _ *Process, _ AttemptInput) {
			e.clock.AdvanceTo(testStart.Add(2 * time.Hour))
		}, ErrTimedOut, domain.Scheduled, 1},
		{"process stopped", domain.Outcome{Kind: domain.OutcomeFailed}, func(_ *env, p *Process, _ AttemptInput) {
			p.live.(*fakeLive).stop()
		}, store.ErrProcessStopped, domain.Running, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newBlocking(c.out)
			e := newEnv(t, h, 1)
			p := e.process("h1")
			id := e.enqueue(t, "")
			in, done := e.start(t, p, id)
			<-h.started
			c.trigger(e, p, in)
			if got := <-h.cause; !errors.Is(got, c.want) {
				t.Fatalf("cause %v, want %v", got, c.want)
			}
			<-done
			if s := e.items.item(id); s.State != c.state {
				t.Fatalf("state %v, want %v", s.State, c.state)
			}
			if n := len(e.items.endCalls()); n != c.ends {
				t.Fatalf("End calls %d, want %d", n, c.ends)
			}
		})
	}
}

// TestForceDrainCancelsBeforeEndingSlot verifies that when Drain forces an
// attempt, the handler's ctx is already cancelled with ErrDraining before
// Drain.Do returns, so an immediate Retire/stop cannot race ahead of it.
func TestForceDrainCancelsBeforeEndingSlot(t *testing.T) {
	for range 20 {
		h := newBlocking(domain.Outcome{Kind: domain.OutcomeYielded})
		e := newEnv(t, h, 1)
		p := e.process("h1")
		id := e.enqueue(t, "")
		_, done := e.start(t, p, id)
		<-h.started
		if forced := (Drain{Process: p}).Do(context.Background(), 0); forced != 1 {
			t.Fatalf("forced = %d, want 1", forced)
		}
		// Immediately simulate Retire stopping the process after Drain returns.
		p.live.(*fakeLive).stop()
		if got := <-h.cause; !errors.Is(got, ErrDraining) {
			t.Fatalf("cause = %v, want ErrDraining (Retire preempted cancel)", got)
		}
		<-done
	}
}
