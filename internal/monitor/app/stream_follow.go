package app

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/domain"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// streamRead is one read of a stream's output.
type streamRead struct {
	ch  execenv.Chunk
	err error
}

// follower is one attempt following a stream: the row as it last
// committed, the output read past its cursor, and when that goes out.
// The pace and the bucket run on the clock as it is, not on the
// millisecond times the row keeps, so a wait they ask for is never cut a
// fraction short.
type follower struct {
	s      *Service
	lease  kernel.LeaseRef
	m      domain.Monitor
	pend   *domain.Pending
	pace   domain.Pace
	bucket domain.Bucket
	// delivered: this attempt committed a delivery.
	delivered bool
	// recheck and stop are when the attempt reads its row again and when
	// it ends for the next claim.
	recheck, stop time.Time
}

// follow starts m's command in w and follows its output until the
// attempt ends: the command exits, the row ends or moves, the item is
// yielded or lost, or the attempt's hour is up. The reads run on a
// goroutine of their own, so the polls of the last notice, the bucket's
// waits and the row's recheck do not cut a long poll short.
func (s *Service) follow(ctx context.Context, in workapp.AttemptInput, m domain.Monitor, w execenv.World) workdomain.Outcome {
	// Incarnation check BEFORE Start: if a sandbox stream monitor's container
	// was recreated (handle changed, /tmp cleared), end the stale stream cleanly
	// as EndExited (lost) instead of spawning a fresh process and skipping its
	// initial output via stale StreamOffset. If world_incarnation was still
	// empty (lazy start / pre-incarnation row), persist the concrete container
	// handle cleanly so subsequent resumes detect container recreation.
	if m.Machine == "" {
		if curHandle := w.Ref().Handle; curHandle != "" {
			if m.ContainerHandle != "" && curHandle != m.ContainerHandle {
				step := m.Deliver(domain.NewPending(m.StreamOffset).Batch(1, true), &domain.StreamExit{}, s.now())
				_, out, err := s.commitStream(ctx, in.Lease, m, step, true)
				if err != nil {
					return workapp.Fail(err, nil)
				}
				return *out
			}
			if m.ContainerHandle == "" {
				if err := s.pinIncarnation(ctx, in.Lease, m.ID, curHandle); err != nil {
					return workapp.Fail(err, nil)
				}
				m.ContainerHandle = curHandle
			}
		}
	}
	key, p := domain.StreamKey(m.ID), w.Process()
	switch _, err := s.start(ctx, p, key, execenv.Cmd{Script: m.Command, Keep: domain.StreamKeep}); {
	case err == nil:
	case ctx.Err() != nil:
		return workapp.Fail(context.Cause(ctx), nil)
	case errors.Is(err, execenv.ErrOffline):
		return s.offline()
	case errors.Is(err, execenv.ErrNotFound):
		return s.endStream(ctx, in.Lease, m, domain.EndEnvironmentGone)
	default:
		return workapp.Fail(err, nil)
	}
	// If the world only resolved its concrete container handle lazily on Start,
	// persist world_incarnation now.
	if m.Machine == "" && m.ContainerHandle == "" {
		if curHandle := w.Ref().Handle; curHandle != "" {
			if err := s.pinIncarnation(ctx, in.Lease, m.ID, curHandle); err != nil {
				return workapp.Fail(err, nil)
			}
			m.ContainerHandle = curHandle
		}
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	reads := make(chan streamRead)
	go s.readStream(rctx, p, key, m.StreamOffset, reads)
	now := s.d.Clock.Now()
	f := &follower{s: s, lease: in.Lease, m: m, pend: domain.NewPending(m.StreamOffset), bucket: domain.NewBucket(now),
		recheck: now.Add(domain.StreamRecheck), stop: now.Add(domain.StreamAttempt)}
	for {
		now := s.d.Clock.Now()
		at := f.next(now)
		if !at.After(now) {
			// Due already: acted on before any read, so a flood of output
			// never holds back a delivery, the recheck, the expiry or the
			// attempt's end.
			if out, done := f.due(ctx); done {
				return out
			}
			continue
		}
		timer := s.d.Clock.NewTimer(at.Sub(now))
		select {
		case r := <-reads:
			timer.Stop()
			if out, done := f.read(ctx, r); done {
				return out
			}
		case <-timer.C():
			if out, done := f.due(ctx); done {
				return out
			}
		case <-in.Yield:
			timer.Stop()
			return workdomain.Outcome{Kind: workdomain.OutcomeYielded}
		case <-ctx.Done():
			timer.Stop()
			return workapp.Fail(context.Cause(ctx), nil)
		}
	}
}

// readStream reads key's output from off on and hands each read to out,
// until a read ends the stream or ctx ends. A world out of reach for a
// moment is read again from the same offset, logged once per streak. A
// panic in the world's code is handed on as a failed read.
func (s *Service) readStream(ctx context.Context, p execenv.Process, key execenv.StartKey, off int64, out chan<- streamRead) {
	defer func() {
		if r := recover(); r != nil {
			s.d.Log.ErrorContext(ctx, "monitor: a stream's read panicked", "key", key, "panic", r, "stack", string(debug.Stack()))
			select {
			case out <- streamRead{err: fmt.Errorf("monitor: read %s: panic: %v", key, r)}:
			case <-ctx.Done():
			}
		}
	}()
	unreachable := false
	for {
		ch, err := p.Read(ctx, key, off, readChunk)
		if err != nil && ctx.Err() == nil && errors.Is(err, execenv.ErrUnavailable) && !errors.Is(err, execenv.ErrOffline) {
			if !unreachable {
				s.d.Log.InfoContext(ctx, "monitor: a stream's world is out of reach; reading again", "key", key, "err", err)
				unreachable = true
			}
			if kernel.Pause(ctx, s.d.Clock, toolsdomain.WorldRetry) != nil {
				return
			}
			continue
		}
		unreachable = false
		select {
		case out <- streamRead{ch: ch, err: err}:
		case <-ctx.Done():
			return
		}
		if err != nil || ch.Exit != nil {
			return
		}
		off = ch.Next
	}
}

// next is when the attempt acts next at now: the earliest of its end, the
// row's recheck, the expiry, and the pace's next step, a delivery waiting
// for the bucket's next line.
func (f *follower) next(now time.Time) time.Time {
	at := f.stop
	if f.recheck.Before(at) {
		at = f.recheck
	}
	if !f.m.ExpiresAt.IsZero() && f.m.ExpiresAt.Before(at) {
		at = f.m.ExpiresAt
	}
	due, poll := f.pace.Due()
	if due.IsZero() {
		return at
	}
	if wait := now.Add(f.bucket.Wait(now)); !poll && wait.After(due) {
		due = wait
	}
	if due.Before(at) {
		return due
	}
	return at
}

// read takes one read of the output; done ends the attempt with out.
func (f *follower) read(ctx context.Context, r streamRead) (out workdomain.Outcome, done bool) {
	switch {
	case r.err == nil:
	case ctx.Err() != nil:
		return workapp.Fail(context.Cause(ctx), nil), true
	case errors.Is(r.err, execenv.ErrOffline):
		// What was read and not delivered is read again from the cursor.
		return f.s.offline(), true
	case errors.Is(r.err, execenv.ErrNotFound):
		return f.recordGone(ctx), true
	default:
		return workapp.Fail(r.err, nil), true
	}
	f.pend.Add(r.ch.Data, r.ch.Next-int64(len(r.ch.Data)))
	if e := r.ch.Exit; e != nil {
		return f.finish(ctx, exitOf(*e)), true
	}
	if f.pend.Waiting() {
		f.pace.Arrived(f.s.d.Clock.Now())
	} else {
		f.pace.Idle()
	}
	return workdomain.Outcome{}, false
}

// recordGone ends the attempt on a process record that is gone: with its
// world, which ends the stream environment_gone, or alone, which ends it
// exited without a code, the process lost.
func (f *follower) recordGone(ctx context.Context) workdomain.Outcome {
	switch gone, err := f.s.targetGone(ctx, f.m); {
	case errors.Is(err, execenv.ErrOffline):
		return f.s.offline()
	case err != nil:
		return workapp.Fail(err, nil)
	case gone:
		return f.s.endStream(ctx, f.lease, f.m, domain.EndEnvironmentGone)
	}
	return f.finish(ctx, domain.StreamExit{})
}

// exitOf is how a stream's command ended: its code, -1 for a signal, and
// none when the process was lost or never ran.
func exitOf(e execenv.Exit) domain.StreamExit {
	if e.Lost || e.Aborted {
		return domain.StreamExit{}
	}
	code := e.Code
	return domain.StreamExit{Code: &code}
}

// due acts on what is due now: the attempt's end, the expiry, the row's
// recheck, then the pace's poll or delivery.
func (f *follower) due(ctx context.Context) (workdomain.Outcome, bool) {
	now := f.s.d.Clock.Now()
	switch {
	case !now.Before(f.stop):
		// A fresh claim follows on from the cursor with its failures
		// counted from zero.
		next := f.s.now()
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &next}, true
	case expired(f.m, f.s.now()):
		return f.s.endStream(ctx, f.lease, f.m, domain.EndExpired), true
	case !now.Before(f.recheck):
		if out, done := f.checkRow(ctx); done {
			return out, true
		}
		f.recheck = now.Add(domain.StreamRecheck)
	}
	due, poll := f.pace.Due()
	switch {
	case due.IsZero() || now.Before(due):
		return workdomain.Outcome{}, false
	case poll:
		f.pace.Polled(f.unclaimed(ctx), now)
		if at, _ := f.pace.Due(); now.Before(at) {
			return workdomain.Outcome{}, false
		}
	}
	return f.deliver(ctx)
}

// checkRow reads the row, whether the branch was deleted and whether the
// world is gone, all without a lock: a stop ends the attempt for the
// claim that closes, a delete or a gone world ends the monitor. A world
// out of reach is left to the reads.
func (f *follower) checkRow(ctx context.Context) (workdomain.Outcome, bool) {
	m, err := f.s.get(ctx, f.m.ID)
	switch {
	case err != nil:
		return workapp.Fail(err, nil), true
	case !m.Active() || m.StreamOffset != f.m.StreamOffset:
		now := f.s.now()
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &now}, true
	}
	switch gone, err := f.s.branchGone(ctx, m); {
	case err != nil:
		return workapp.Fail(err, nil), true
	case gone:
		return f.s.endStream(ctx, f.lease, f.m, domain.EndBranchDeleted), true
	}
	switch gone, err := f.s.targetGone(ctx, m); {
	case gone:
		return f.s.endStream(ctx, f.lease, f.m, domain.EndEnvironmentGone), true
	case err != nil && ctx.Err() == nil:
		f.s.d.Log.InfoContext(ctx, "monitor: open a stream's world again", "monitor", m.ID, "err", err)
	}
	return workdomain.Outcome{}, false
}

// unclaimed reports whether the last notice may still wait in the inbox:
// the one the row's cursor names, whichever attempt sent it, and none at
// a cursor no delivery moved to. A failed read is taken as still waiting
// and asked again at the next poll.
func (f *follower) unclaimed(ctx context.Context) bool {
	key := inboxdomain.IdempotencyKey(f.m.StreamNoticeKey())
	ok, err := f.s.d.Inbox.Unclaimed(ctx, f.m.Owner, key)
	if err != nil {
		f.s.d.Log.WarnContext(ctx, "monitor: read whether a stream's notice was claimed", "monitor", f.m.ID, "err", err)
		return true
	}
	return ok
}

// deliver sends the waiting lines, as many as the bucket allows, the
// newest first; it waits for the bucket when it has no line to give.
func (f *follower) deliver(ctx context.Context) (workdomain.Outcome, bool) {
	n := f.bucket.Lines(f.s.d.Clock.Now())
	if n == 0 {
		return workdomain.Outcome{}, false
	}
	return f.commit(ctx, f.pend.Batch(n, false), nil)
}

// finish is the stream's last delivery: what is left, the line being read
// included, with how the command ended. With lines to carry it waits for
// the bucket's next line, but for no claim; an expiry that comes meanwhile
// ends the stream quietly, as it would have a moment before.
func (f *follower) finish(ctx context.Context, exit domain.StreamExit) workdomain.Outcome {
	if f.pend.Batch(1, true).Lines() > 0 {
		if wait := f.bucket.Wait(f.s.d.Clock.Now()); wait > 0 {
			if err := kernel.Pause(ctx, f.s.d.Clock, wait); err != nil {
				return workapp.Fail(context.Cause(ctx), nil)
			}
		}
	}
	if expired(f.m, f.s.now()) {
		return f.s.endStream(ctx, f.lease, f.m, domain.EndExpired)
	}
	out, _ := f.commit(ctx, f.pend.Batch(f.bucket.Lines(f.s.d.Clock.Now()), true), &exit)
	return out
}

// commit delivers b, with exit the stream's last delivery; done ends the
// attempt with out.
func (f *follower) commit(ctx context.Context, b domain.Batch, exit *domain.StreamExit) (workdomain.Outcome, bool) {
	row, out, err := f.s.commitStream(ctx, f.lease, f.m, f.m.Deliver(b, exit, f.s.now()), !f.delivered)
	switch {
	case err != nil:
		return workapp.Fail(err, nil), true
	case out != nil:
		return *out, true
	}
	f.m, f.delivered = row, true
	f.bucket.Take(b.Lines(), f.s.d.Clock.Now())
	f.pend.Delivered(b)
	f.pace.Idle()
	return workdomain.Outcome{}, false
}
