package app

import (
	"context"
	"errors"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Stream follows the stream monitor in.Payload names for one attempt: it
// starts the monitor's command under domain.StreamKey (a no-op once it
// runs) in the world pinned at its creation, and reads the output from
// the row's cursor. Lines go out at the pace of domain.Pace, cut by the
// line bucket; each delivery commits in a Tx fenced by the attempt's
// lease, by a CAS on the cursor, so a holder that lost the item commits
// nothing and the one after it reads on from the committed cursor. The
// command's exit is the last delivery, which ends the monitor exited.
//
// An ended monitor is closed in two claims: the first stops its process
// and keeps its output a day for MonitorOutput, the second lets it go and
// marks the row closed.
func (s *Service) Stream(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	m, err := s.get(ctx, domain.ID(in.Payload))
	if err != nil {
		return workapp.Fail(err, nil)
	}
	now := s.now()
	switch {
	case !m.Active():
		return s.closeStream(ctx, in.Lease, m, now)
	case yielded(in.Yield):
		return workdomain.Outcome{Kind: workdomain.OutcomeYielded}
	case expired(m, now):
		return s.endStream(ctx, in.Lease, m, domain.EndExpired)
	}
	switch gone, err := s.branchGone(ctx, m); {
	case err != nil:
		return workapp.Fail(err, nil)
	case gone:
		return s.endStream(ctx, in.Lease, m, domain.EndBranchDeleted)
	}
	w, err := s.d.Targets.OpenTarget(ctx, m.Branch, target(m))
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return workapp.Fail(context.Cause(ctx), nil)
	case errors.Is(err, envapp.ErrTargetGone):
		return s.endStream(ctx, in.Lease, m, domain.EndEnvironmentGone)
	case errors.Is(err, execenv.ErrOffline), errors.Is(err, envapp.ErrSandboxLocked):
		return s.offline()
	default:
		return workapp.Fail(err, nil)
	}
	return s.follow(ctx, in, m, w)
}

// expired reports whether m was given an expiry and it has come.
func expired(m domain.Monitor, now time.Time) bool {
	return !m.ExpiresAt.IsZero() && !now.Before(m.ExpiresAt)
}

// offline ends an attempt whose machine is offline: the command runs on
// and its output waits, so the item comes back later without spending a
// retry.
func (s *Service) offline() workdomain.Outcome {
	next := s.now().Add(machinedomain.OfflineRetry)
	return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &next}
}

// get reads the monitor id on a snapshot of its own.
func (s *Service) get(ctx context.Context, id domain.ID) (domain.Monitor, error) {
	var m domain.Monitor
	err := s.read(ctx, func(r Reads) (err error) {
		m, err = r.Get(id)
		return err
	})
	return m, err
}

// pinIncarnation persists an empty world_incarnation on an active sandbox
// stream monitor inside a lease-fenced transaction (idempotent and rollback-safe).
func (s *Service) pinIncarnation(ctx context.Context, lease kernel.LeaseRef, id domain.ID, handle string) error {
	if handle == "" {
		return nil
	}
	return s.d.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		if err := s.d.DB.Leases().Check(tx, lease); err != nil {
			return err
		}
		_, err := s.d.Bind(tx).BackfillWorldID(id, "", handle)
		return err
	}, store.Fenced(lease))
}

// endStream ends m for reason in one commit, without reading its output:
// a world that is gone tells the model, a delete or the expiry does not.
func (s *Service) endStream(ctx context.Context, lease kernel.LeaseRef, m domain.Monitor, reason domain.EndReason) workdomain.Outcome {
	_, out, err := s.commitStream(ctx, lease, m, m.EndStream(reason, s.now()), false)
	if err != nil {
		return workapp.Fail(err, nil)
	}
	return *out
}

// commitStream commits step, which moves the stream m on, by the commit
// every monitor makes: its notice is keyed by the row it leaves, and a
// delete of the branch ends m instead. first marks an attempt's first
// delivery, which clears the failures before it.
func (s *Service) commitStream(ctx context.Context, lease kernel.LeaseRef, m domain.Monitor, step domain.Step, first bool) (domain.Monitor, *workdomain.Outcome, error) {
	return s.commit(ctx, lease, m, change{step: step, gone: m.EndStream(domain.EndBranchDeleted, s.now()),
		key: step.Row.StreamNoticeKey(), progress: first})
}

// targetGone reports whether m's world can never run again, by the rule
// that opens it for a claim.
func (s *Service) targetGone(ctx context.Context, m domain.Monitor) (bool, error) {
	_, err := s.d.Targets.OpenTarget(ctx, m.Branch, target(m))
	if errors.Is(err, envapp.ErrTargetGone) {
		return true, nil
	}
	return false, err
}

// closeStream closes the ended stream m in two claims. Until it leaves
// the list a day after its end, its process is stopped but its record and
// output stay, so MonitorOutput reads what its notices point at and a
// holder's late Start starts nothing; the item comes back then. After,
// the record is released, then killed again, which leaves a fence no late
// Start gets past, and only then is the row closed. A stop that fails
// fails the attempt, retried with backoff; the Dead hook lets the process
// go if it never succeeds.
func (s *Service) closeStream(ctx context.Context, lease kernel.LeaseRef, m domain.Monitor, now time.Time) workdomain.Outcome {
	release := m.ReleaseAt()
	first := now.Before(release)
	if err := s.stopStream(ctx, m, !first); err != nil {
		return workapp.Fail(err, nil)
	}
	// Process stop succeeded: release monitor_stream hold so the 24h output
	// retention window stays sleepable while preserving output until release.
	s.releaseHold(ctx, m)
	if first {
		return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &release}
	}
	return s.markClosed(ctx, lease, m.ID)
}

// stopStream kills m's process, after releasing its record with release.
// Cleanup uses NoWake so sleeping sandboxes defer record release without
// waking; on a live world it stops/releases the process directly.
func (s *Service) stopStream(ctx context.Context, m domain.Monitor, release bool) error {
	key := domain.StreamKey(m.ID)
	return s.letGo(ctx, m, true, []execenv.StartKey{key}, func(w execenv.World) error {
		if release {
			if err := s.release(ctx, w, key); err != nil {
				return err
			}
		}
		if err := s.kill(ctx, w.Process(), key); !errors.Is(err, execenv.ErrDeferred) {
			return err
		}
		return nil
	})
}
