package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/domain"
)

// ReceiveFrame handles one body frame from conn, the connection of
// (f.From, f.Epoch) as the entry authenticated it. A Local body with a
// waiter in this process goes to memory while this process still holds the
// machine's connection at f.Epoch; anything else is stored before the Ack.
// When the holder lease is lost nothing is stored or acked, and the daemon
// resends to the new holder. A gap returns domain.ErrBodyGap unacked, and an
// oversized chunk returns domain.ErrBodyTooLarge unacked. A call row that
// changed under the frame (a cancel, a settle), in memory or stored, is read
// again once and the frame judged against it; closing the connection for that
// would make the daemon redial for a frame this process can store.
func (s *Service) ReceiveFrame(ctx context.Context, conn Conn, f domain.Frame) error {
	if w, ok := s.conns.waiter(f.CallID); ok && w.machine == f.From && f.Epoch >= w.epoch {
		held, _, holding := s.conns.heldCtx(f.From, f.Epoch)
		if holding && held.Err() == nil {
			handled, drop, err := s.deliver(ctx, w, f)
			if err != nil {
				return err
			}
			if handled {
				return conn.Ack(ctx, f.CallID, f.Seq, drop)
			}
		} else if w.ephemeral {
			// Ephemeral calls have no DB row; reject unacked when the holder
			// connection is no longer held here.
			return ErrLeaseLost
		}
	}
	var (
		verdict    domain.Verdict
		callerLost bool
	)
	judge := func(tx Tx) error {
		verdict, callerLost = domain.Verdict{}, false
		c, ver, err := tx.GetCall(ctx, f.CallID)
		if errors.Is(err, ErrNotFound) {
			verdict = domain.Verdict{Kind: domain.VerdictDrop}
			return nil
		}
		if err != nil {
			return err
		}
		// Only the call's own machine finds its caller gone: a frame naming
		// another machine's call is dropped below, and the cancel would go
		// out on the sender's connection, not the call's.
		if caller, ok := c.Caller(); ok && !c.Ended() && f.From == c.MachineID() {
			if err := tx.CheckLease(caller); errors.Is(err, ErrLeaseLost) {
				c.AbortCallerLost(s.clock.Now())
				callerLost, verdict = true, domain.Verdict{Kind: domain.VerdictDrop}
				tx.Emit(CallTopic(c.ID()))
				return tx.SaveCall(c, ver)
			} else if err != nil {
				return err
			}
		}
		verdict = domain.Classify(c, c.BodyHead(), false, f)
		if verdict.Kind != domain.VerdictAppend {
			return nil
		}
		return s.store(ctx, tx, c, ver, f, verdict.Base)
	}
	err := s.doJudging(ctx, judge)
	if err != nil {
		return err
	}
	switch verdict.Kind {
	case domain.VerdictGap:
		return domain.ErrBodyGap
	case domain.VerdictDrop:
		err = conn.Ack(ctx, f.CallID, f.Seq, true)
	default:
		err = conn.Ack(ctx, f.CallID, f.Seq, false)
	}
	if callerLost {
		err = errors.Join(err, conn.SendCancel(ctx, f.CallID))
	}
	return err
}

// doJudging runs fn, and once more when the call row it saved changed under
// it (a report, a cancel, a settle): fn reads the row again, so the frame or
// the deadline is judged against the row as it is.
func (s *Service) doJudging(ctx context.Context, fn func(tx Tx) error) error {
	err := s.do(ctx, fn)
	if errors.Is(err, ErrConflict) {
		err = s.do(ctx, fn)
	}
	return err
}

// store appends f at its log seq under the holder lease of the connection's
// epoch, and reports the outcome when f ends the body.
func (s *Service) store(ctx context.Context, tx Tx, c *domain.Call, ver int64, f domain.Frame, base kernel.Seq) error {
	head := c.BodyHead()
	if err := c.Rebase(base, head); err != nil {
		return err
	}
	logSeq, ok := domain.LogSeq(base, f.Seq)
	if !ok {
		return domain.ErrBodyGap
	}
	stored, err := domain.AppendChunks(c, head, []domain.BodyChunk{{Seq: logSeq, Data: f.Data, End: f.End}})
	if err != nil {
		return err
	}
	if err := tx.AppendChunks(c.ID(), head, leaseRef(f.From, f.Epoch), stored); err != nil {
		return err
	}
	if o, ended := domain.Fold(stored); ended {
		if _, err := c.Report(f.From, f.Epoch, o, s.clock.Now()); err != nil && !errors.Is(err, domain.ErrCallClosed) {
			return err
		}
	}
	tx.Emit(CallTopic(c.ID()))
	return tx.SaveCall(c, ver)
}

// deliver hands f to the memory waiter. The End frame is delivered before
// its Report commits, so a refused delivery still reaches the log.
func (s *Service) deliver(ctx context.Context, w *waiter, f domain.Frame) (handled, drop bool, err error) {
	status, out, err := w.deliver(domain.BodyChunk{Seq: f.Seq, Data: f.Data, End: f.End})
	if err != nil {
		return false, false, err
	}
	switch status {
	case deliverSpill:
		return false, false, nil
	case deliverDup:
		return true, false, nil
	}
	truncated := status == deliverTruncated
	if w.ephemeral || out.End == nil {
		return true, truncated, nil
	}
	endOutcome := *out.End
	err = s.doJudging(ctx, func(tx Tx) error {
		c, ver, err := tx.GetCall(ctx, f.CallID)
		if err != nil {
			return err
		}
		if !c.Ended() {
			if err := tx.CheckLease(leaseRef(f.From, f.Epoch)); err != nil {
				return err
			}
			if caller, ok := c.Caller(); ok {
				if err := tx.CheckLease(caller); errors.Is(err, ErrLeaseLost) {
					c.AbortCallerLost(s.clock.Now())
					tx.Emit(CallTopic(c.ID()))
					return tx.SaveCall(c, ver)
				} else if err != nil {
					return err
				}
			}
		}
		if _, err := c.Report(f.From, f.Epoch, endOutcome, s.clock.Now()); err != nil {
			if errors.Is(err, domain.ErrCallClosed) {
				return nil // already settled; the waiter has its End
			}
			return err
		}
		tx.Emit(CallTopic(c.ID()))
		return tx.SaveCall(c, ver)
	})
	return true, truncated, err
}
