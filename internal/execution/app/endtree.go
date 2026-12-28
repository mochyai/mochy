package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// EndTree is the one way an execution ends: exec ends under
// lease with o and result, in u, and so does every live foreground
// descendant, in the same Tx. An execution already ended or not found is a
// no-op. When this process holds exec's attempt open under lease it ends
// that attempt (EndIn), flushing its uncut chunks first; otherwise it
// writes a GenStart when lease's gen has none and seals under lease. data
// are Data chunks written right before the Seal.
func (s *Service) EndTree(ctx context.Context, u Unit, exec kernel.ExecID, lease kernel.LeaseRef, o domain.Outcome, result domain.ResultRef, data ...[]byte) error {
	if a, ok := s.Live(lease); ok && a.exec == exec {
		return s.EndIn(ctx, u, a, o, result, data...)
	}
	e, v, err := u.Executions().Get(ctx, exec)
	if errors.Is(err, ErrNotFound) || err == nil && e.IsEnded() {
		return nil
	}
	if err != nil {
		return err
	}
	if !e.Streamed() {
		return s.endQuestion(ctx, u, e, v, o, result)
	}
	return s.sealUnder(ctx, u, e, v, lease, o, result, data, true)
}

// endQuestion ends a question with o and result by the version CAS of its
// Save; it has no stream, no lease and no children.
func (s *Service) endQuestion(ctx context.Context, u Unit, e *domain.Execution, v Version, o domain.Outcome, result domain.ResultRef) error {
	ev, err := e.End(domain.StreamHead{}, kernel.LeaseRef{}, o, result, s.d.Clock.Now())
	if err != nil {
		return err
	}
	return s.finishIn(ctx, u, e, v, kernel.LeaseRef{}, ev, false)
}

// EndIn is EndTree for the attempt a: its cut chunks and the Seal commit
// with End, then the subtree ends.
// After commit the attempt is closed.
func (s *Service) EndIn(ctx context.Context, u Unit, a *Attempt, o domain.Outcome, result domain.ResultRef, data ...[]byte) error {
	return s.endAttempt(ctx, u, a, o, result, data, true)
}

// endAttempt ends a's execution; tree walks its foreground subtree after.
// An execution already ended in u is a no-op, whatever became of a:
// Abandon may have closed it earlier in u, under the same lease (work's
// AttemptEnd hook runs before its Terminal hook), or another Tx's end
// did, whose OnCommit may have stopped a after the caller found it.
// Otherwise a stopped attempt fails with why it stopped.
func (s *Service) endAttempt(ctx context.Context, u Unit, a *Attempt, o domain.Outcome, result domain.ResultRef, data [][]byte, tree bool) error {
	if e, _, err := u.Executions().Get(ctx, a.exec); err != nil || e.IsEnded() {
		if err == nil {
			u.OnCommit(func() { a.stop(ErrAttemptClosed) })
		}
		return err
	}
	head, err := s.cutAttempt(ctx, u, a, true)
	if err != nil {
		a.mu.Lock()
		if a.closingTx == u.Tx() {
			a.closingTx = nil
		}
		a.mu.Unlock()
		return err
	}
	e, v, err := u.Executions().Get(ctx, a.exec)
	if err == nil {
		err = s.closeIn(ctx, u, e, v, head, a.lease, o, result, data, tree)
	}
	if err != nil {
		a.mu.Lock()
		if a.closingTx == u.Tx() {
			a.closingTx = nil
		}
		a.mu.Unlock()
		return err
	}
	u.OnCommit(func() { a.stop(ErrAttemptClosed) })
	return nil
}

// sealUnder closes e under lease when no attempt of this process writes
// it: a gen is opened at round 0 when lease's gen never wrote a GenStart,
// then the stream is sealed with o.
func (s *Service) sealUnder(ctx context.Context, u Unit, e *domain.Execution, v Version, lease kernel.LeaseRef, o domain.Outcome, result domain.ResultRef, data [][]byte, tree bool) error {
	h, err := u.Stream().Head(ctx, e.ID())
	if err != nil {
		return err
	}
	if !h.HasGenStart(lease.Gen) {
		g, err := domain.BeginAttempt(e, h, lease, 0)
		if err != nil {
			return err
		}
		cs := []domain.Chunk{g}
		if err := u.Stream().Append(ctx, e.ID(), h.Tail, lease, cs); err != nil {
			return err
		}
		h = h.Advance(cs)
	}
	return s.closeIn(ctx, u, e, v, h, lease, o, result, data, tree)
}

// closeIn writes data, seals the stream with o and ends e, all in u. h is
// the durable head in u.
func (s *Service) closeIn(ctx context.Context, u Unit, e *domain.Execution, v Version, h domain.StreamHead, lease kernel.LeaseRef, o domain.Outcome, result domain.ResultRef, data [][]byte, tree bool) error {
	var cs []domain.Chunk
	end := h
	if len(data) > 0 {
		ds, err := domain.Emit(end, e.FenceKey(), lease, end.Round, data)
		if err != nil {
			return err
		}
		cs, end = append(cs, ds...), end.Advance(ds)
	}
	seal, err := domain.Seal(end, e.FenceKey(), lease, o)
	if err != nil {
		return err
	}
	cs, end = append(cs, seal), end.Apply(seal)
	if err := u.Stream().Append(ctx, e.ID(), h.Tail, lease, cs); err != nil {
		return err
	}
	ev, err := e.End(end, lease, o, result, s.d.Clock.Now())
	if err != nil {
		return err
	}
	return s.finishIn(ctx, u, e, v, lease, ev, tree)
}

// finishIn saves an execution that just ended: a ToNone result is
// delivered in the same Tx, with tree its live foreground subtree ends
// (endBelow), and an exec-key lease without a work item is released (a
// work item's lease is work's to release).
func (s *Service) finishIn(ctx context.Context, u Unit, e *domain.Execution, v Version, lease kernel.LeaseRef, ev domain.ExecutionEnded, tree bool) error {
	parent, _, err := parentOf(ctx, u, e)
	if err != nil {
		return err
	}
	evs := []domain.Event{ev}
	if domain.DeliveryRoute(e, parent) == domain.ToNone {
		d, err := e.ClaimDelivery(parent, domain.ToNone)
		if err != nil {
			return err
		}
		evs = append(evs, d)
	}
	if err := u.Executions().Save(ctx, e, v, evs...); err != nil {
		return err
	}
	if tree {
		if err := s.endBelow(ctx, u, e.ID()); err != nil {
			return err
		}
	}
	if e.Streamed() && e.UsesExecKey() && e.Work() == "" {
		return s.d.Leases.Release(u.Tx(), lease)
	}
	return nil
}

// endBelow ends, in u, the live foreground descendants of root, which just
// ended, read in one query. One without a work item is driven by its
// parent's attempt and ends here interrupted, under that attempt's lease
// when this process holds it, else under the exec key taken in u
// (ErrLeaseHeld fails the Tx, and work retries it). A question ends
// interrupted by its CAS. One with a work item
// takes the stop path: stopping, its item voided when it never started
// (its Terminal hook ends it in u) and woken otherwise, so its holder ends
// it and its own subtree. The walk goes on only below what it ended.
func (s *Service) endBelow(ctx context.Context, u Unit, root kernel.ExecID) error {
	nodes, err := u.Executions().ForegroundTree(ctx, root)
	if err != nil {
		return err
	}
	ended := map[kernel.ExecID]bool{root: true}
	for _, n := range nodes {
		e := n.Exec
		if !ended[e.Parent()] || e.IsEnded() {
			continue
		}
		switch {
		case !e.Streamed():
			err = s.endQuestion(ctx, u, e, n.Version, domain.InterruptedOutcome("run ended"), domain.ResultRef{})
		case e.Work() != "":
			err = s.cancelOne(ctx, u, e, n.Version, domain.ParentCascade)
		default:
			var done bool
			if done, err = s.interrupt(ctx, u, e, n.Version); err == nil {
				ended[e.ID()] = done
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// interrupt ends e, an execution without a work item whose parent ended,
// and reports whether it did. An attempt this process holds for it is
// ended under its lease (one already stopped, or sealed earlier in u, is
// left as it is); otherwise the exec key is acquired in u and e is sealed
// under it, which releases it in the same Tx.
func (s *Service) interrupt(ctx context.Context, u Unit, e *domain.Execution, v Version) (bool, error) {
	if a, ok := s.reg.byExec(e.ID()); ok {
		gone, err := endedIn(ctx, u, a)
		if err != nil || gone {
			return false, err
		}
		err = s.endAttempt(ctx, u, a, domain.InterruptedOutcome("parent ended"), domain.ResultRef{}, nil, false)
		return err == nil, err
	}
	lease, err := s.acquire(u, e.FenceKey())
	if err != nil {
		return false, err
	}
	err = s.sealUnder(ctx, u, e, v, lease, domain.InterruptedOutcome("run ended"), domain.ResultRef{}, nil, false)
	return err == nil, err
}

// endedIn reports whether c can no longer be ended: it stopped, or u
// already holds its Seal. Only c's lease writes at c's gen, so a Seal there
// is c's own end earlier in u, whose stop waits for the commit.
func endedIn(ctx context.Context, u Unit, c *Attempt) (bool, error) {
	if c.Err() != nil {
		return true, nil
	}
	h, err := u.Stream().Head(ctx, c.exec)
	if err != nil {
		return false, err
	}
	return h.Sealed && h.Gen == c.lease.Gen, nil
}
