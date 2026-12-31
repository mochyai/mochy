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

type flushResult struct {
	ended bool
	err   error
}

type pendingFrame struct {
	ctx  context.Context
	conn Conn
	f    domain.Frame
	done chan flushResult
}

// ReceiveFrame handles one body frame from conn, the connection of
// (f.From, f.Epoch) as the entry authenticated it. A Local body with a
// waiter in this process goes to memory while this process still holds the
// machine's connection at f.Epoch; anything else is stored before the Ack.
// Contiguous frames going to the DB body log are coalesced per call while the
// first frame (Seq == 1) and terminal frames (End != nil) flush immediately;
// daemon Acks are sent strictly after commit confirmation. When the holder
// lease is lost nothing is stored or acked, and the daemon resends to the new
// holder. A gap returns domain.ErrBodyGap unacked, and an oversized chunk
// returns domain.ErrBodyTooLarge unacked. A call row that changed under the
// frame (a cancel, a settle), in memory or stored, is read again once and the
// frame judged against it; closing the connection for that would make the
// daemon redial for a frame this process can store.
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
			_, err := s.flushBatch(ctx, conn, []pendingFrame{{ctx: ctx, conn: conn, f: f}})
			return err
		}
		if err := co.Submit(pendingFrame{ctx: ctx, conn: conn, f: f}, true); err != nil {
			if errors.Is(err, relayapp.ErrCoalescerClosed) || errors.Is(err, domain.ErrBodyGap) {
				if cerr := co.Close(); cerr != nil && !errors.Is(cerr, domain.ErrBodyGap) {
					slog.WarnContext(ctx, "machine: close body coalescer after gap", "machine_id", f.From, "call_id", f.CallID, "err", cerr)
				}
				_, ferr := s.flushBatch(ctx, conn, []pendingFrame{{ctx: ctx, conn: conn, f: f}})
				return ferr
			}
			if cerr := co.Close(); cerr != nil && !errors.Is(cerr, err) {
				return errors.Join(err, cerr)
			}
			return err
		}
		return co.Close()
	}
	if !s.heldHere(f.From, f.Epoch) {
		if co, existed := s.conns.takeCoalescer(key); existed {
			if err := co.Close(); err != nil {
				return err
			}
		}
		_, err := s.flushBatch(ctx, conn, []pendingFrame{{ctx: ctx, conn: conn, f: f}})
		return err
	}
	if f.Seq == 1 {
		if old, existed := s.conns.takeCoalescer(key); existed {
			if err := old.Close(); err != nil {
				return err
			}
		}
		co := s.newLogCoalescer(key)
		s.conns.setCoalescer(key, co, len(f.Data) == 0)
		return s.submitImmediate(ctx, conn, key, co, f)
	}
	co, created, seq1Empty := s.conns.getOrCreateCoalescer(key, func() *relayapp.Coalescer[pendingFrame] {
		return s.newLogCoalescer(key)
	})
	if created || (f.Seq == 2 && seq1Empty) {
		return s.submitImmediate(ctx, conn, key, co, f)
	}
	if err := co.Submit(pendingFrame{ctx: ctx, conn: conn, f: f}, false); err != nil {
		s.dropCoalescer(key, co)
		if errors.Is(err, relayapp.ErrCoalescerClosed) || errors.Is(err, domain.ErrBodyGap) {
			_, ferr := s.flushBatch(ctx, conn, []pendingFrame{{ctx: ctx, conn: conn, f: f}})
			return ferr
		}
		return err
	}
	return nil
}

func (s *Service) submitImmediate(ctx context.Context, conn Conn, key coalescerKey, co *relayapp.Coalescer[pendingFrame], f domain.Frame) error {
	done := make(chan flushResult, 1)
	if err := co.Submit(pendingFrame{ctx: ctx, conn: conn, f: f, done: done}, true); err != nil {
		s.dropCoalescer(key, co)
		if errors.Is(err, relayapp.ErrCoalescerClosed) || errors.Is(err, domain.ErrBodyGap) {
			_, ferr := s.flushBatch(ctx, conn, []pendingFrame{{ctx: ctx, conn: conn, f: f}})
			return ferr
		}
		return err
	}
	res := <-done
	if res.err != nil || res.ended {
		s.dropCoalescer(key, co)
	}
	return res.err
}

func (s *Service) dropCoalescer(key coalescerKey, co *relayapp.Coalescer[pendingFrame]) {
	s.conns.deleteCoalescerIf(key, co)
	if err := co.Close(); err != nil && !errors.Is(err, ErrLeaseLost) && !errors.Is(err, domain.ErrBodyGap) && !errors.Is(err, domain.ErrBodyTooLarge) {
		slog.Warn("machine: close body coalescer", "machine_id", key.machine, "call_id", key.callID, "err", err)
	}
}

func (s *Service) newLogCoalescer(key coalescerKey) *relayapp.Coalescer[pendingFrame] {
	return relayapp.NewCoalescer(
		s.clock,
		logCoalesceWindow,
		logCoalesceMaxItems,
		logCoalesceMaxBytes,
		func(pf pendingFrame) int64 { return int64(len(pf.f.Data)) },
		func(batch []pendingFrame) error {
			last := batch[len(batch)-1]
			ended, err := s.flushBatch(last.ctx, last.conn, batch)
			res := flushResult{ended: ended, err: err}
			for _, item := range batch {
				if item.done != nil {
					item.done <- res
				}
			}
			return err
		},
	)
}

// flushBatch classifies and stores a contiguous batch of frames for one
// (machine, epoch, callID) in a single transaction, and sends the daemon Ack
// strictly after commit confirmation.
func (s *Service) flushBatch(ctx context.Context, conn Conn, batch []pendingFrame) (ended bool, err error) {
	first := batch[0].f
	maxSeq := first.Seq
	for _, item := range batch[1:] {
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
		ackSeq, hasAck, drop, callerLost, ended = 0, false, false, false, false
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
		var (
			toAppend     []domain.BodyChunk
			endedInBatch bool
		)
		for _, item := range batch {
			f := item.f
			if endedInBatch {
				recordAck(f.Seq)
				continue
			}
			var v domain.Verdict
			if len(toAppend) == 0 {
				v = domain.Classify(c, head, false, f)
			} else {
				next := domain.DaemonSeq(base, head+kernel.Seq(len(toAppend))) + 1
				switch {
				case f.Seq < next:
					v = domain.Verdict{Kind: domain.VerdictDupAck}
				case f.Seq > next:
					v = domain.Verdict{Kind: domain.VerdictGap}
				default:
					v = domain.Verdict{Kind: domain.VerdictAppend, Base: base}
				}
			}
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
				recordAck(f.Seq)
				if f.End != nil {
					endedInBatch = true
				}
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
		return false, err
	}
	if hasAck {
		err = conn.Ack(ctx, first.CallID, ackSeq, drop)
	}
	if callerLost {
		err = errors.Join(err, conn.SendCancel(ctx, first.CallID))
	}
	return ended, err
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
