package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/domain"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
)

const (
	logCoalesceWindow   = 15 * time.Millisecond
	logCoalesceMaxItems = 64
	logCoalesceMaxBytes = int64(64 << 10)
)

type coalescerKey struct {
	machine kernel.MachineID
	epoch   domain.Epoch
	callID  domain.CallID
}

type pendingFrame struct {
	conn   Conn
	f      domain.Frame
	gapErr *error
}

// ReceiveFrame handles one body frame from conn, the connection of
// (f.From, f.Epoch) as the entry authenticated it. A Local body with a
// waiter in this process goes to memory while this process still holds the
// machine's connection at f.Epoch; anything else is stored before the Ack.
// Contiguous frames going to the DB body log are coalesced per call while the
// first two non-empty frames (e.g. RelayHead and first body chunk), Seq 1, and
// terminal frames (End != nil) flush immediately; daemon Acks are sent
// strictly after commit confirmation. When the holder lease is lost nothing is
// stored or acked, and the daemon resends to the new holder. A gap returns
// domain.ErrBodyGap unacked, and an oversized chunk returns
// domain.ErrBodyTooLarge unacked. A call row that changed under the frame (a
// cancel, a settle), in memory or stored, is read again once and the frame
// judged against it; closing the connection for that would make the daemon
// redial for a frame this process can store.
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
	return s.receiveLogFrame(ctx, conn, f)
}

func (s *Service) receiveLogFrame(ctx context.Context, conn Conn, f domain.Frame) error {
	key := coalescerKey{machine: f.From, epoch: f.Epoch, callID: f.CallID}
	if f.End != nil {
		co, existed := s.conns.takeCoalescer(key)
		if !existed {
			_, _, err := s.flushBatch(ctx, conn, []pendingFrame{{conn: conn, f: f}})
			return err
		}
		var gapErr error
		err := co.SubmitAndWait(pendingFrame{conn: conn, f: f, gapErr: &gapErr})
		cerr := co.Close()
		if err != nil {
			if errors.Is(err, relayapp.ErrCoalescerClosed) {
				_, _, ferr := s.flushBatch(ctx, conn, []pendingFrame{{conn: conn, f: f}})
				return ferr
			}
			return err
		}
		if gapErr != nil {
			return gapErr
		}
		return cerr
	}

	held, _, holding := s.conns.heldCtx(f.From, f.Epoch)
	if !holding || held.Err() != nil {
		if co, existed := s.conns.takeCoalescer(key); existed {
			if err := co.Close(); err != nil {
				return err
			}
		}
		_, _, err := s.flushBatch(ctx, conn, []pendingFrame{{conn: conn, f: f}})
		return err
	}

	if f.Seq == 1 {
		if old, existed := s.conns.takeCoalescer(key); existed {
			if err := old.Close(); err != nil {
				return err
			}
		}
	}

	entry, created := s.conns.getOrCreateCoalescer(key, func(e *coalescerEntry) *relayapp.Coalescer[pendingFrame] {
		return s.newLogCoalescer(key, held, e)
	})
	if created || f.Seq == 1 || entry.nonEmptyFlushed.Load() < 2 {
		var gapErr error
		err := entry.co.SubmitAndWait(pendingFrame{conn: conn, f: f, gapErr: &gapErr})
		if err != nil {
			s.dropCoalescer(key, entry.co)
			if errors.Is(err, relayapp.ErrCoalescerClosed) {
				_, _, ferr := s.flushBatch(ctx, conn, []pendingFrame{{conn: conn, f: f}})
				return ferr
			}
			return err
		}
		return gapErr
	}
	if err := entry.co.Submit(pendingFrame{conn: conn, f: f}, false); err != nil {
		s.dropCoalescer(key, entry.co)
		if errors.Is(err, relayapp.ErrCoalescerClosed) {
			_, _, ferr := s.flushBatch(ctx, conn, []pendingFrame{{conn: conn, f: f}})
			return ferr
		}
		return err
	}
	return nil
}

func (s *Service) dropCoalescer(key coalescerKey, co *relayapp.Coalescer[pendingFrame]) {
	s.conns.deleteCoalescerIf(key, co)
	closeCoalescer(key, co)
}

func closeCoalescer(key coalescerKey, co *relayapp.Coalescer[pendingFrame]) {
	if err := co.Close(); err != nil && !errors.Is(err, ErrLeaseLost) && !errors.Is(err, domain.ErrBodyTooLarge) {
		slog.Warn("machine: close body coalescer", "machine_id", key.machine, "call_id", key.callID, "err", err)
	}
}

func (s *Service) newLogCoalescer(key coalescerKey, held context.Context, entry *coalescerEntry) *relayapp.Coalescer[pendingFrame] {
	var co *relayapp.Coalescer[pendingFrame]
	co = relayapp.NewCoalescer(
		s.clock,
		logCoalesceWindow,
		logCoalesceMaxItems,
		logCoalesceMaxBytes,
		func(pf pendingFrame) int64 { return int64(len(pf.f.Data)) },
		func(batch []pendingFrame) error {
			last := batch[len(batch)-1]
			ended, nonEmpty, err := s.flushBatch(held, last.conn, batch)
			if err != nil && held.Err() != nil {
				err = ErrLeaseLost
			}
			if errors.Is(err, domain.ErrBodyGap) {
				// Recoverable gap: report to any waiting submitter without
				// Acking and keep the coalescer alive for the daemon's resend.
				for _, item := range batch {
					if item.gapErr != nil {
						*item.gapErr = err
					}
				}
				return nil
			}
			if err != nil {
				s.conns.deleteCoalescerIf(key, co)
				if !errors.Is(err, ErrLeaseLost) && held.Err() == nil {
					s.failAsyncCoalesce(held, key, last.conn, err)
				}
				return err
			}
			if nonEmpty > 0 {
				entry.nonEmptyFlushed.Add(int32(nonEmpty))
			}
			if ended && s.conns.deleteCoalescerIf(key, co) {
				go closeCoalescer(key, co)
			}
			return nil
		},
	)
	return co
}

// failAsyncCoalesce settles a call and cancels the daemon when a background
// coalesced write fails permanently (not lease loss, not a recoverable gap),
// so waiting callers wake up promptly instead of hanging until deadline.
func (s *Service) failAsyncCoalesce(held context.Context, key coalescerKey, conn Conn, cause error) {
	dctx, done := relayapp.DetachedContext(held, s.clock, cancelTimeout)
	defer done()
	if err := s.doJudging(dctx, func(tx Tx) error {
		c, ver, err := tx.GetCall(dctx, key.callID)
		if errors.Is(err, ErrNotFound) || (err == nil && c.Ended()) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.CheckLease(leaseRef(key.machine, key.epoch)); err != nil {
			return err
		}
		if _, err := c.Report(key.machine, key.epoch, domain.OpFailed(cause.Error()), s.clock.Now()); err != nil {
			if errors.Is(err, domain.ErrCallClosed) {
				return nil
			}
			return err
		}
		tx.Emit(CallTopic(c.ID()))
		return tx.SaveCall(c, ver)
	}); err != nil && !errors.Is(err, ErrLeaseLost) {
		slog.Warn("machine: fail call after coalesced write error", "machine_id", key.machine, "call_id", key.callID, "err", err)
	}
	if err := conn.SendCancel(dctx, key.callID); err != nil {
		slog.Warn("machine: cancel call after coalesced write error", "machine_id", key.machine, "call_id", key.callID, "err", err)
	}
}

// flushBatch classifies and stores a contiguous batch of frames for one
// (machine, epoch, callID) in a single transaction, and sends the daemon Ack
// strictly after commit confirmation.
func (s *Service) flushBatch(ctx context.Context, conn Conn, batch []pendingFrame) (ended bool, nonEmptyAppended int, err error) {
	first := batch[0].f
	frames := make([]domain.Frame, len(batch))
	maxSeq := first.Seq
	for i, item := range batch {
		frames[i] = item.f
		if item.f.Seq > maxSeq {
			maxSeq = item.f.Seq
		}
	}
	var (
		ackSeq     kernel.Seq
		hasAck     bool
		drop       bool
		callerLost bool
	)
	recordAck := func(seq kernel.Seq) {
		if !hasAck || seq > ackSeq {
			ackSeq, hasAck = seq, true
		}
	}
	judge := func(tx Tx) error {
		ackSeq, hasAck, drop, callerLost, ended, nonEmptyAppended = 0, false, false, false, false, 0
		c, ver, err := tx.GetCall(ctx, first.CallID)
		if errors.Is(err, ErrNotFound) {
			ackSeq, hasAck, drop, ended = maxSeq, true, true, true
			return nil
		}
		if err != nil {
			return err
		}
		// Only the call's own machine finds its caller gone: a frame naming
		// another machine's call is dropped below, and the cancel would go
		// out on the sender's connection, not the call's.
		if caller, ok := c.Caller(); ok && !c.Ended() && first.From == c.MachineID() {
			alive, err := tx.CheckCaller(caller)
			if err != nil {
				return err
			}
			if !alive {
				c.AbortCallerLost(s.clock.Now())
				callerLost, drop, ended = true, true, true
				ackSeq, hasAck = maxSeq, true
				tx.Emit(CallTopic(c.ID()))
				return tx.SaveCall(c, ver)
			}
		}
		head := c.BodyHead()
		base := c.BaseOffset()
		verdicts := domain.ClassifyBatch(c, head, frames)
		var toAppend []domain.BodyChunk
		for i, v := range verdicts {
			f := frames[i]
			switch v.Kind {
			case domain.VerdictGap:
				return domain.ErrBodyGap
			case domain.VerdictDrop:
				ackSeq, hasAck, drop, ended = maxSeq, true, true, true
				return nil
			case domain.VerdictIgnoreAck:
				recordAck(f.Seq)
				ended = true
				if c.Ended() && c.Outcome() == domain.Cancelled(domain.CancelCallerLost) {
					drop = true
				}
			case domain.VerdictDupAck:
				recordAck(f.Seq)
			case domain.VerdictAppend:
				if len(toAppend) == 0 {
					base = v.Base
					if err := c.Rebase(base, head); err != nil {
						return err
					}
				}
				logSeq, ok := domain.LogSeq(base, f.Seq)
				if !ok {
					return domain.ErrBodyGap
				}
				toAppend = append(toAppend, domain.BodyChunk{Seq: logSeq, Data: f.Data, End: f.End})
				if len(f.Data) > 0 {
					nonEmptyAppended++
				}
				recordAck(f.Seq)
			}
		}
		if len(toAppend) == 0 {
			return nil
		}
		if err := s.storeChunks(tx, c, ver, first.From, first.Epoch, head, toAppend); err != nil {
			return err
		}
		ended = c.Ended() || c.BodyEnded()
		return nil
	}
	if err := s.doJudging(ctx, judge); err != nil {
		return false, 0, err
	}
	if hasAck {
		err = conn.Ack(ctx, first.CallID, ackSeq, drop)
	}
	if callerLost {
		err = errors.Join(err, conn.SendCancel(ctx, first.CallID))
	}
	return ended, nonEmptyAppended, err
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

// storeChunks appends chunks at their log seqs under the holder lease of the
// connection's epoch, and reports the outcome when the batch ends the body.
func (s *Service) storeChunks(tx Tx, c *domain.Call, ver int64, from kernel.MachineID, epoch domain.Epoch, head kernel.Seq, chunks []domain.BodyChunk) error {
	stored, err := domain.AppendChunks(c, head, chunks)
	if err != nil {
		return err
	}
	if err := tx.AppendChunks(c.ID(), head, leaseRef(from, epoch), stored); err != nil {
		return err
	}
	if o, ended := domain.Fold(stored); ended {
		if _, err := c.Report(from, epoch, o, s.clock.Now()); err != nil && !errors.Is(err, domain.ErrCallClosed) {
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
				alive, err := tx.CheckCaller(caller)
				if err != nil {
					return err
				}
				if !alive {
					c.AbortCallerLost(s.clock.Now())
					tx.Emit(CallTopic(c.ID()))
					return tx.SaveCall(c, ver)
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
