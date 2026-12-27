package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// Held chunks are numbered at EmitHeld, since every emit returns its
// cursor at once. Writing the frame only in the cut's Tx and publishing it
// on commit is therefore not enough on its own: chunks numbered after it
// must wait (held), and a commit that fails for good must be settled
// against the durable head (Unhold), because a lost ack may have written
// the frame and a rollback did not.

// wroteHeld records that a cut in u wrote held after the batcher's
// chunks: on commit they show live; a u that ends without commit leaves
// them held for a rerun's cut, and after the last one Unhold settles them.
// Caller holds a.mu.
func (a *Attempt) wroteHeld(u Unit, held []domain.Chunk) {
	if len(held) == 0 {
		return
	}
	to := held[len(held)-1].Seq
	a.heldIn, a.heldTo = u.Tx(), to
	u.OnCommit(func() { a.release(to) })
}

// release publishes the held chunks up to seq to, which a committed cut
// wrote, and queues the ones numbered after them as plain writes. A
// stopped attempt shows nothing more.
func (a *Attempt) release(to int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err == nil {
		a.releaseTo(to)
	}
}

// releaseTo is release for a caller that holds a.mu.
func (a *Attempt) releaseTo(to int64) {
	rest := after(a.held, to)
	done := a.held[:len(a.held)-len(rest)]
	a.held, a.holds, a.heldIn, a.heldTx = nil, nil, nil, nil
	a.s.hub.Publish(a.exec, done)
	a.s.hub.Durable(a.exec, to)
	if len(rest) > 0 {
		_ = a.enqueue(rest) // a refusal is sticky in the batcher: the attempt's next write or its End returns it, and a lost lease stops the attempt
	}
}

// Unhold settles the chunks held for a commit that failed for good, once
// no rerun will cut them. The durable tail tells which way it went: a
// commit whose ack was lost wrote them, so they show as committed; a
// rollback took their rows, so the EmitHeld frames are dropped and the
// chunks numbered after them are renumbered and queued. The read ignores
// ctx's cancel, since a stop that cancels ctx still ends the attempt; a
// failed read stops the attempt, which then writes nothing more.
func (s *Service) Unhold(ctx context.Context, lease kernel.LeaseRef) {
	a, ok := s.Live(lease)
	if !ok || !a.holding() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	var d domain.StreamHead
	err := s.do(ctx, func(u Unit) error {
		var err error
		d, err = u.Stream().Head(ctx, a.exec)
		return err
	})
	if err != nil {
		a.stop(fmt.Errorf("execution: settle held chunks of %s: %w", a.exec, err))
		return
	}
	a.mu.Lock()
	switch {
	case a.err != nil || len(a.held) == 0:
		a.mu.Unlock()
	case d.Gen != a.lease.Gen:
		// Another generation took over the stream: gen 1's held chunks must
		// neither be published as durable nor re-enqueued to the batcher.
		a.held, a.holds, a.heldIn, a.heldTx = nil, nil, nil, nil
		a.mu.Unlock()
		a.stop(ErrLeaseLost)
	case d.Tail >= a.held[0].Seq:
		a.releaseTo(d.Tail)
		a.mu.Unlock()
	default:
		a.dropHolds()
		a.mu.Unlock()
	}
}

// holding reports whether a holds chunks for a commit.
func (a *Attempt) holding() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err == nil && len(a.held) > 0
}

// dropHolds drops the EmitHeld frames from held and queues the other held
// chunks, renumbered from heldBase. Caller holds a.mu.
func (a *Attempt) dropHolds() {
	h := a.heldBase
	var keep []domain.Chunk
	for _, c := range a.held {
		if slices.Contains(a.holds, c.Seq) {
			continue
		}
		c.Seq = h.Next
		keep, h = append(keep, c), h.Apply(c)
	}
	a.head = h
	a.held, a.holds, a.heldIn, a.heldTx = nil, nil, nil, nil
	if len(keep) > 0 {
		_ = a.enqueue(keep) // as in releaseTo: the refusal is sticky and comes back on the next write
	}
}

// after is the suffix of cs numbered after seq.
func after(cs []domain.Chunk, seq int64) []domain.Chunk {
	for i, c := range cs {
		if c.Seq > seq {
			return cs[i:]
		}
	}
	return nil
}
