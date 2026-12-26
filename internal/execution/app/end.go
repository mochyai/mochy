package app

import (
	"context"
	"fmt"

	"github.com/mochyai/mochy/internal/execution/domain"
)

// CutRoundIn writes the attempt's unflushed chunks in u, so a round's
// chunks commit with its history. u's commit acknowledges them; a u that
// ends without commit gives them back for the next cut.
func (s *Service) CutRoundIn(ctx context.Context, u Unit, a *Attempt) error {
	_, err := s.cutAttempt(ctx, u, a, false)
	return err
}

// cutAttempt snapshots a's unflushed and held chunks under a.mu and writes
// them to u without holding a.mu across database I/O. When closing is true it
// marks a.closingTx under a.mu so concurrent writes cannot advance a.head
// between the cut and closeIn. It returns the head snapshot that was cut so
// endAttempt can seal immediately after.
// isClosingLocked reports whether an ending Tx is still in flight on a.
// Caller holds a.mu. If the recorded closingTx has already finished (rolled
// back without committing), it clears closingTx so writes and redos resume.
func (a *Attempt) isClosingLocked() bool {
	if a.closingTx == nil {
		return false
	}
	if done := a.closingTx.Done(); done != nil {
		select {
		case <-done:
			a.closingTx = nil
			return false
		default:
		}
	}
	return true
}

func (s *Service) cutAttempt(ctx context.Context, u Unit, a *Attempt, closing bool) (domain.StreamHead, error) {
	a.mu.Lock()
	if a.err != nil {
		err := a.err
		a.mu.Unlock()
		return domain.StreamHead{}, err
	}
	if a.heldTx != nil && a.heldTx != u.Tx() {
		a.dropHolds()
	}
	cs, expected, err := s.d.Batcher.Cut(u.Tx(), a.exec)
	if err != nil {
		a.mu.Unlock()
		return domain.StreamHead{}, err
	}
	if a.isClosingLocked() && a.closingTx != u.Tx() {
		a.mu.Unlock()
		return domain.StreamHead{}, ErrAttemptClosed
	}
	held := a.held
	if a.heldIn == u.Tx() {
		held = after(held, a.heldTo)
	}
	if len(cs) == 0 && len(held) > 0 {
		expected = held[0].Seq - 1
	}
	var toWrite []domain.Chunk
	if n := len(cs) + len(held); n > 0 {
		toWrite = make([]domain.Chunk, 0, n)
		toWrite = append(toWrite, cs...)
		toWrite = append(toWrite, held...)
	}
	if closing {
		a.closingTx = u.Tx()
	}
	head := a.head
	lease := a.lease
	a.mu.Unlock()

	if len(toWrite) > 0 {
		if err := u.Stream().Append(ctx, a.exec, expected, lease, toWrite); err != nil {
			return domain.StreamHead{}, err
		}
		if len(held) > 0 {
			a.mu.Lock()
			a.wroteHeld(u, held)
			a.mu.Unlock()
		}
		return head, nil
	}
	d, err := u.Stream().Head(ctx, a.exec)
	if err == nil && d.Tail < head.Tail {
		err = fmt.Errorf("%w: stream %s durable at %d, attempt at %d", ErrSeqConflict, a.exec, d.Tail, head.Tail)
	}
	return head, err
}

// End runs EndIn in its own Tx.
func (s *Service) End(ctx context.Context, a *Attempt, o domain.Outcome, result domain.ResultRef) error {
	return s.do(ctx, func(u Unit) error { return s.EndIn(ctx, u, a, o, result) })
}
