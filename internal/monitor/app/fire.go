package app

import (
	"context"
	"errors"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Fire runs one tick of the monitor in.Payload names: the tick due at its
// next_at, whose key (domain.TickKey) is the check's StartKey and the
// notice's idempotency key, the same for every retry and takeover of it.
//
// An ended monitor is closed: its process records are let go, then the
// row is marked closed in the Tx that ends its item; a release that fails
// fails the attempt, retried with backoff. A claim before
// next_at (a wake, an early takeover) waits for it. A
// deleted branch, or user conversation, ends the monitor without running
// the check. Otherwise the check runs outside any Tx, and its verdict, the
// row's progress, the tick's one notice and the item's next due commit in
// one Tx fenced by the attempt's lease. Only a commit this attempt saw
// succeed releases the tick's process record. A check left running by a
// Yield or the attempt's end is read again by the attempt that takes over.
func (s *Service) Fire(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	m, err := s.get(ctx, domain.ID(in.Payload))
	if err != nil {
		return workapp.Fail(err, nil)
	}
	switch now := s.now(); {
	case !m.Active():
		if err := s.close(ctx, m); err != nil {
			return workapp.Fail(err, nil)
		}
		return s.markClosed(ctx, in.Lease, m.ID)
	case now.Before(m.NextAt):
		next := m.NextAt
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &next}
	case yielded(in.Yield):
		return workdomain.Outcome{Kind: workdomain.OutcomeYielded}
	}
	tick := execenv.StartKey(domain.TickKey(m.ID, m.NextAt))
	o, w, err := s.conclude(ctx, m, tick, in.Yield)
	switch {
	case errors.Is(err, errYielded):
		return workdomain.Outcome{Kind: workdomain.OutcomeYielded}
	case err != nil:
		return workapp.Fail(err, nil)
	}
	now := s.now()
	_, out, err := s.commit(ctx, in.Lease, m, change{step: m.Advance(o, now),
		gone: m.Advance(domain.Outcome{Verdict: domain.BranchDeleted, Started: o.Started}, now),
		key:  string(tick), ends: true})
	if err != nil {
		// No release: after ErrLeaseLost the attempt that took the item
		// over may be reading this same key. A commit that landed before
		// the error is cleaned up through last_tick_at by the next tick or
		// the close.
		return workapp.Fail(err, nil)
	}
	if o.Started {
		if err := s.release(ctx, w, tick); err != nil {
			s.d.Log.WarnContext(ctx, "monitor: release a check's process", "key", tick, "err", err)
		}
	}
	return *out
}

// conclude is the tick's verdict, and the world its check ran in when it
// started one. Its error is the attempt ending before a verdict.
func (s *Service) conclude(ctx context.Context, m domain.Monitor, tick execenv.StartKey, yield <-chan struct{}) (domain.Outcome, execenv.World, error) {
	if why := m.Unreadable(); why != "" {
		s.d.Log.WarnContext(ctx, "monitor: ends failed: "+why, "monitor", m.ID)
		return domain.Outcome{Verdict: domain.Unreadable, Error: why}, nil, nil
	}
	gone, err := s.branchGone(ctx, m)
	switch {
	case err != nil:
		return domain.Outcome{}, nil, err
	case gone:
		return domain.Outcome{Verdict: domain.BranchDeleted}, nil, nil
	case !m.HasCommand():
		return domain.Outcome{Verdict: domain.NoCommand}, nil, nil
	}
	w, err := s.d.Targets.OpenTarget(ctx, m.Branch, target(m))
	var c domain.Check
	switch {
	case err == nil:
		if !m.LastTickAt.IsZero() {
			// The last committed tick left this record when its release
			// failed or never ran: a crash, or a commit whose answer was
			// lost.
			last := execenv.StartKey(domain.TickKey(m.ID, m.LastTickAt))
			if err := s.release(ctx, w, last); err != nil {
				s.d.Log.WarnContext(ctx, "monitor: release a check's process", "key", last, "err", err)
			}
		}
		if c, err = s.runCheck(ctx, w, tick, m.Command, yield); err != nil {
			return domain.Outcome{}, nil, err
		}
	case ctx.Err() != nil:
		return domain.Outcome{}, nil, context.Cause(ctx)
	case errors.Is(err, envapp.ErrTargetGone):
		c.Gone = true
	case errors.Is(err, execenv.ErrOffline), errors.Is(err, envapp.ErrSandboxLocked):
		c.Offline = true
	default:
		// Out of reach for now, a sandbox daemon say; the next tick opens
		// it again.
		s.d.Log.InfoContext(ctx, "monitor: open a check's world", "monitor", m.ID, "err", err)
		c.Fault = domain.Unreachable
	}
	return domain.Classify(c, m.LastEventHash), w, nil
}

// branchGone reports whether the monitor's branch, or the user's
// conversation above it, was deleted; one read for a plain branch.
func (s *Service) branchGone(ctx context.Context, m domain.Monitor) (bool, error) {
	for _, b := range branches(m) {
		st, err := s.d.Conv.Status(ctx, b)
		switch {
		case errors.Is(err, convdomain.ErrBranchDeleted):
			return true, nil
		case err != nil:
			return false, err
		case st.Deleted:
			return true, nil
		}
	}
	return false, nil
}

// branches are the branch the monitor wakes and, for a sub-agent's, the
// user's conversation above it: child first, the order a sub-agent's run
// end locks them in.
func branches(m domain.Monitor) []kernel.BranchID {
	if m.RootBranch == m.Branch {
		return []kernel.BranchID{m.Branch}
	}
	return []kernel.BranchID{m.Branch, m.RootBranch}
}

// change is one commit of a monitor's progress: step, or gone in its
// place when step carries a notice and the branch was deleted, with key
// naming step's notice. ends: the commit ends the attempt whatever the
// row, as a tick's does; a stream's attempt goes on while the row stays
// active. progress: the commit also clears the item's failures.
type change struct {
	step, gone domain.Step
	key        string
	ends       bool
	progress   bool
}

// commit writes c in one Tx fenced by lease, and returns the row as
// committed and, when not nil, the end of the attempt. First, when c's
// step carries a notice, the branch and a sub-agent's user conversation
// are read under lock, so a delete either came first and c.gone commits
// instead, or waits for this commit and finds the notice like any other.
// Then the lease is checked: a holder that let it go writes nothing,
// whether or not another took the item yet. Then the row moves by a CAS
// from m, which takes the row lock a stop takes; when a stop, or the
// commit being redone, came first, nothing else is written and the
// attempt ends due now, so the next claim reads the row again. Then the
// notice under c.key, and a TaskChanged when the panel sees a change. A
// row that ended ends the attempt due now, for the claim that closes it.
func (s *Service) commit(ctx context.Context, lease kernel.LeaseRef, m domain.Monitor, c change) (domain.Monitor, *workdomain.Outcome, error) {
	now := s.now()
	var row domain.Monitor
	var out *workdomain.Outcome
	err := s.inTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		row, out = domain.Monitor{}, nil
		step, err := s.deliverable(ctx, l, m, c)
		if err != nil {
			return err
		}
		if err := s.d.DB.Leases().Check(tx, lease); err != nil {
			return err
		}
		moved, err := s.d.Bind(tx).Advance(step.Row, m)
		if err != nil {
			return err
		}
		if !moved {
			out = &workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &now, Recorded: true}
			return s.d.Work.EndTx(ctx, tx, lease, *out)
		}
		if n := step.Notice; n != nil {
			if err := s.d.Notify.NotifyIn(ctx, l, runapp.BranchNotice{Owner: m.Owner, Branch: m.Branch,
				Key: inboxdomain.IdempotencyKey(c.key), Content: inboxdomain.MonitorContent(*n)}); err != nil {
				return err
			}
		}
		if step.Visible {
			l.Add(actdomain.TaskChanged{Branch: m.RootBranch})
		}
		row = step.Row
		if !row.Active() && (row.Source() != domain.SourceStream || row.EndReason == domain.EndEnvironmentGone) {
			if err := s.releaseHoldIn(tx, row); err != nil {
				return err
			}
		}
		if row.Active() && !c.ends {
			if c.progress {
				return s.d.Work.ProgressTx(ctx, tx, lease)
			}
			return nil
		}
		due := step.Due(now)
		out = &workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &due, Recorded: true}
		return s.d.Work.EndTx(ctx, tx, lease, *out)
	}, store.FencedRelease(lease))
	if err != nil {
		return domain.Monitor{}, nil, err
	}
	return row, out, nil
}

// deliverable is c's step, or c.gone when the step carries a notice and
// the branch, or a sub-agent's user conversation, was deleted; read in
// the commit Tx, where they stay locked until it commits.
func (s *Service) deliverable(ctx context.Context, l *actapp.Listing, m domain.Monitor, c change) (domain.Step, error) {
	if c.step.Notice == nil {
		return c.step, nil
	}
	conv := s.d.Conv.Bind(l.Tx(), convapp.Listed{List: l, Clock: s.d.Clock})
	for _, b := range branches(m) {
		gone, err := convapp.BranchGoneIn(ctx, conv, b)
		if err != nil {
			return domain.Step{}, err
		}
		if gone {
			return c.gone, nil
		}
	}
	return c.step, nil
}

// markClosed marks the monitor id closed and ends its item, in one Tx
// fenced by lease: a row is purged only once closed, so it never goes
// while its item may still claim it, and the item never ends with the row
// left open for good. A lost lease writes nothing; the attempt that took
// the item over closes again, and the releases are idempotent.
func (s *Service) markClosed(ctx context.Context, lease kernel.LeaseRef, id domain.ID) workdomain.Outcome {
	out := workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Recorded: true}
	err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		repo := s.d.Bind(tx)
		if s.d.WorldHolds != nil {
			m, gerr := repo.Get(id)
			if gerr != nil && !errors.Is(gerr, store.ErrNotFound) {
				return gerr
			}
			if gerr == nil {
				if err := s.releaseHoldIn(tx, m); err != nil {
					return err
				}
			}
		}
		if err := repo.MarkClosed(id); err != nil {
			return err
		}
		return s.d.Work.EndTx(ctx, tx, lease, out)
	}, store.FencedRelease(lease))
	if err != nil {
		return workapp.Fail(err, nil)
	}
	return out
}

// close lets go of an ended monitor's process records: the tick it last
// committed and its next_at tick, which a stop, or the item going Dead,
// may have cut off while its check ran. Both releases are idempotent and
// use NoWake so sleeping sandboxes defer cleanup rather than waking; the
// error is what kept either from being done.
func (s *Service) close(ctx context.Context, m domain.Monitor) error {
	if !m.HasCommand() {
		return nil
	}
	keys := []execenv.StartKey{execenv.StartKey(domain.TickKey(m.ID, m.NextAt))}
	if !m.LastTickAt.IsZero() && !m.LastTickAt.Equal(m.NextAt) {
		keys = append(keys, execenv.StartKey(domain.TickKey(m.ID, m.LastTickAt)))
	}
	return s.letGo(ctx, m, true, keys, func(w execenv.World) error {
		var errs []error
		for _, k := range keys {
			errs = append(errs, s.release(ctx, w, k))
		}
		return errors.Join(errs...)
	})
}

// letGo lets go of m's process records under keys: act runs on m's world
// when it opens. A machine that is offline or unmounted, or a sleeping sandbox
// when noWake is true, keeps a release of each key for its provider via
// Deferrer without waking the sandbox. A sandbox that is gone holds nothing,
// nor does a revoked machine.
func (s *Service) letGo(ctx context.Context, m domain.Monitor, noWake bool, keys []execenv.StartKey, act func(w execenv.World) error) error {
	t := target(m)
	t.NoWake = noWake
	w, err := s.d.Targets.OpenTarget(ctx, m.Branch, t)
	switch {
	case err == nil:
		if err = act(w); !errors.Is(err, execenv.ErrOffline) {
			return err
		}
	case errors.Is(err, envapp.ErrTargetGone) && m.Machine == "":
		return nil
	case !errors.Is(err, envapp.ErrTargetGone) && !errors.Is(err, execenv.ErrOffline) && !errors.Is(err, envdomain.ErrWorldSleeping):
		return err
	}
	if s.d.Deferrer == nil {
		return nil
	}
	var errs []error
	for _, k := range keys {
		if err := s.d.Deferrer.DeferRelease(ctx, m.World, k); err != nil && !errors.Is(err, execenv.ErrNotFound) && !errors.Is(err, execenv.ErrUnsupported) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Terminated is the Terminal hook of the monitor id's work item, in the
// Tx that ends the item without a close: Dead, after its retry budget, or
// Cancelled, by a stop's void of an item that never started. Dead ends
// an active monitor as failed and releases its durable sandbox hold inside
// the same Tx (so a crash before stopDead completes never leaks the hold).
// Even if a stop already ended it, a command may still be running and no
// further claim will release it, so stopDead best-effort releases its
// processes after commit. Either way the row is closed in tx.
func (s *Service) Terminated(ctx context.Context, tx store.Tx, id domain.ID, dead bool) error {
	repo := s.d.Bind(tx)
	if dead {
		m, ended, err := repo.End(id, domain.EndFailed, s.now())
		if err != nil {
			return err
		}
		if ended {
			l := s.d.Activity.Begin(tx)
			l.Add(actdomain.TaskChanged{Branch: m.RootBranch})
			if err := l.Flush(ctx); err != nil {
				return err
			}
		}
		if err := s.releaseHoldIn(tx, m); err != nil {
			return err
		}
		if m.HasCommand() {
			tx.OnCommit(func() { s.stopDead(m) })
		}
	} else if s.d.WorldHolds != nil {
		m, err := repo.Get(id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil {
			if err := s.releaseHoldIn(tx, m); err != nil {
				return err
			}
		}
	}
	return repo.MarkClosed(id)
}

// stopDead runs after commit. Opening the world needs its own transaction,
// which the hook's transaction context would refuse. Release and Kill keep
// their own timeouts. The sandbox hold was already released inside Terminated's
// transaction.
func (s *Service) stopDead(m domain.Monitor) {
	ctx, cancel := kernel.ClockTimeout(context.Background(), s.d.Clock, toolsdomain.ReleaseTimeout)
	defer cancel()
	var err error
	if m.Source() == domain.SourceStream {
		err = s.stopStream(ctx, m, true)
	} else {
		err = s.close(ctx, m)
	}
	if err != nil {
		s.d.Log.WarnContext(ctx, "monitor: release a dead monitor's processes", "monitor", m.ID, "err", err)
	}
}

// target is where m's command was pinned at its creation.
func target(m domain.Monitor) envapp.CallTarget {
	return envapp.CallTarget{Ref: m.World, Machine: m.Machine, WorldKey: m.WorldKey, WorldID: m.WorldID}
}
