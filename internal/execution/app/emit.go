package app

import (
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Emit numbers payloads as round's Data chunks and hands them to the
// batcher, then to the LiveHub. It does not wait for the flush. A lost
// lease or a stale gen, now or at a later flush, stops the attempt and its
// children. ErrNoGenStart (the gen's GenStart is not committed) returns
// as is and writes nothing.
func (s *Service) Emit(a *Attempt, round int, payloads [][]byte) error {
	if len(payloads) == 0 {
		return nil
	}
	return a.write(false, nil, func(h domain.StreamHead) ([]domain.Chunk, error) {
		return domain.Emit(h, a.fence, a.lease, round, payloads)
	})
}

// write numbers chunks under the attempt lock, queues them, and only then
// advances the head and publishes them live: a refused write leaves no gap
// in the numbering and shows readers nothing. A held write, and any write
// while chunks are held, joins a.held instead: the stream stays in order
// and the cut that writes them shows them on commit. When hold comes with a
// Tx distinct from a.heldTx, the earlier rolled-back Tx's holds are dropped
// first.
func (a *Attempt) write(hold bool, tx store.Tx, number func(domain.StreamHead) ([]domain.Chunk, error)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return a.err
	}
	if a.isClosingLocked() {
		return ErrAttemptClosed
	}
	if hold && tx != nil && a.heldTx != nil && a.heldTx != tx {
		a.dropHolds()
	}
	cs, err := number(a.head)
	if err != nil {
		return a.fail(err)
	}
	if len(cs) == 0 {
		return nil
	}
	if hold || len(a.held) > 0 {
		if len(a.held) == 0 {
			a.heldBase = a.head
		}
		if hold {
			if tx != nil {
				a.heldTx = tx
			}
			for _, c := range cs {
				a.holds = append(a.holds, c.Seq)
			}
		}
		a.held = append(a.held, cs...)
	} else if err := a.enqueue(cs); err != nil {
		return err
	}
	a.head = a.head.Advance(cs)
	return nil
}

// enqueue hands cs to the batcher and publishes them live, unless the
// batcher refuses them at once (it answers at once only with an error).
// Once the batcher wrote them, the LiveHub learns they are durable (watch).
// Caller holds a.mu.
func (a *Attempt) enqueue(cs []domain.Chunk) error {
	res := a.s.d.Batcher.Write(a.exec, a.lease, cs)
	select {
	case err := <-res:
		if err != nil {
			return a.fail(err)
		}
	default:
	}
	a.s.hub.Publish(a.exec, cs)
	a.pending = pendingWrite{res: res, seq: cs[len(cs)-1].Seq}
	if !a.watching {
		a.watching = true
		go a.watch()
	}
	return nil
}

// fail classifies a write error under a.mu: a fence loss stops the attempt
// asynchronously (stop takes the lock), anything else returns as is.
func (a *Attempt) fail(err error) error {
	if lostLease(err) {
		go a.stop(fmt.Errorf("%w: %w", ErrLeaseLost, err))
	}
	return err
}

// pendingWrite is the latest write the batcher has not answered.
type pendingWrite struct {
	res <-chan error
	seq int64
}

// watch is the attempt's one watcher of its unanswered writes. It waits
// only on the latest: the batcher writes a stream's queue in seq order and
// a stream it loses fails every write after, so the latest answer stands
// for the earlier ones, whose buffered answers are left unread. Written,
// the LiveHub may drop the chunks up to it past its window; a fence loss
// stops the attempt.
func (a *Attempt) watch() {
	for {
		a.mu.Lock()
		p := a.pending
		a.pending = pendingWrite{}
		if p.res == nil {
			a.watching = false
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
		switch err := <-p.res; {
		case err == nil:
			a.s.hub.Durable(a.exec, p.seq)
		case lostLease(err):
			a.stop(fmt.Errorf("%w: %w", ErrLeaseLost, err))
		}
	}
}

func lostLease(err error) bool {
	return errors.Is(err, store.ErrLeaseLost) || errors.Is(err, domain.ErrStaleGen) ||
		errors.Is(err, domain.ErrFenceMismatch)
}
