package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Attempts holds the run.attempt job (RunAttempt), the delegations it
// admits and the give-up path (FailAbandonedRun).
type Attempts struct {
	runs       RunStore
	branches   BranchReader
	config     ConfigResolver
	models     ImageModels
	drive      Drive
	drain      <-chan struct{}
	stores     Stores
	branchesIn func(store.Tx) BranchReader
	stops      RootStops
	clock      kernel.Clock
	access     *actapp.BranchAccess
}

type AttemptsDeps struct {
	Runs     RunStore
	Branches BranchReader
	Config   ConfigResolver
	// Models is the catalog an attempt reads its model's facts from when
	// the run's config froze none (drivenBy).
	Models ImageModels
	// Drive is loop.Driver's Drive; Drain closes when the process starts
	// draining, and the attempt then yields at its next boundary.
	Drive Drive
	Drain <-chan struct{}
	// Stores are what the attempt's delegations and run end commit on;
	// BranchesIn reads the conversation in a Tx work opened (the give-up
	// hook).
	Stores     Stores
	BranchesIn func(store.Tx) BranchReader
	Stops      RootStops
	Clock      kernel.Clock
	Access     *actapp.BranchAccess
}

func NewAttempts(d AttemptsDeps) *Attempts {
	return &Attempts{runs: d.Runs, branches: d.Branches, config: d.Config, models: d.Models, drive: d.Drive, drain: d.Drain,
		stores: d.Stores, branchesIn: d.BranchesIn, stops: d.Stops, clock: d.Clock, access: d.Access}
}

// Attempt is one claim of a run.attempt item. Lease is the claimed
// WriterKey(branch) lease, WaitGen the item's wait generation at claim
// time, Owner the run's owner from the payload. Canceled is what
// RunAttempt read on the root execution row at the attempt's start: it is
// stopping (D-r4-2).
type Attempt struct {
	Run      kernel.RunID
	Owner    kernel.OwnerID
	Exec     kernel.ExecID
	Lease    kernel.LeaseRef
	WaitGen  int64
	Canceled bool
}

type AttemptResultKind string

const (
	// ResultDone: the run has ended; work.End finishes the item.
	ResultDone AttemptResultKind = "done"
	// ResultWait: the run parked; the item sleeps past WaitGen.
	ResultWait AttemptResultKind = "wait"
	// ResultRetry: the attempt yielded; the item runs again.
	ResultRetry AttemptResultKind = "retry"
	// ResultLost: another attempt holds the lease; this one stops writing.
	ResultLost AttemptResultKind = "lost"
)

// AttemptResult is how an attempt ended. Ended is set when this attempt
// already ended its work item with EndTx in its own committed Tx. Next, on
// a Wait, is when the earliest foreground child it waits on is due for the
// background, zero when it waits on none.
type AttemptResult struct {
	Kind    AttemptResultKind
	Ended   bool
	WaitGen int64
	Next    time.Time
}

// RunAttempt runs one attempt of a run. Errors other than a lost lease are
// returned for work to retry.
func (u *Attempts) RunAttempt(ctx context.Context, a Attempt) (AttemptResult, error) {
	res, err := u.runAttempt(ctx, a)
	if errors.Is(err, store.ErrLeaseLost) {
		return AttemptResult{Kind: ResultLost}, nil
	}
	return res, err
}

// runAttempt reads the run once, after Watch: a stop committed after the
// read cancels ctx, one committed before it is read on the root row. A
// stop that cuts the drive short ends the run stopped whatever error the
// cut left: the attempt knows it was stopped with or without the record.
func (u *Attempts) runAttempt(ctx context.Context, a Attempt) (AttemptResult, error) {
	ctx, release := u.stops.Watch(ctx, kernel.ExecOf(a.Run), a.Owner)
	defer release()
	// Attach lazy run-hold spec: pure non-sandbox turns incur zero world-hold
	// SQL; the first sandbox world opened in this attempt acquires a run hold
	// and registers its WithoutCancel release callback here.
	var (
		holdMu       sync.Mutex
		holdReleases = map[string]func(){}
	)
	defer func() {
		holdMu.Lock()
		rels := maps.Clone(holdReleases)
		holdMu.Unlock()
		for _, rel := range rels {
			rel()
		}
	}()
	ctx = envapp.WithRunHold(ctx, envapp.RunHoldSpec{
		HoldKey:   "run:" + string(a.Run),
		AttemptID: fmt.Sprintf("%s:%d", a.Run, a.Lease.Gen),
		OnAcquire: func(worldID string, rel func()) {
			holdMu.Lock()
			if _, exists := holdReleases[worldID]; !exists {
				holdReleases[worldID] = rel
			}
			holdMu.Unlock()
		},
	})
	r, err := u.runs.Get(ctx, a.Run)
	if err != nil {
		return AttemptResult{}, err
	}
	ctx = obs.WithOwner(obs.WithTree(ctx, string(r.Tree)), string(r.Owner))
	switch domain.PlanAttempt(r) {
	case domain.AttemptDone:
		return AttemptResult{Kind: ResultDone}, nil
	case domain.AttemptEndStopped:
		a.Canceled = true
		return u.endRun(ctx, u.scope(), r, a.Lease, ending{outcome: domain.Stopped()}, true)
	}
	res, err := u.driveRun(ctx, r, a)
	if err != nil && errors.Is(context.Cause(ctx), execdomain.ErrStopped) {
		// A stop reaches ctx before its record commits, so whatever Tx the
		// attempt had open fails with an error of the engine's making. The
		// stop wins over it, as it does inside the loop.
		return u.endRun(ctx, u.scope(), r, a.Lease, ending{outcome: domain.Stopped()}, true)
	}
	return res, err
}

// driveRun first moves the foreground children past their window to the
// background, so the loop settles their calls with the auto-background
// receipt; then it drives.
func (u *Attempts) driveRun(ctx context.Context, r domain.Record, a Attempt) (AttemptResult, error) {
	now := u.clock.Now()
	next := r.BackgroundAt()
	var auto []kernel.ExecID
	if !next.IsZero() && !now.Before(next) {
		var err error
		if auto, next, err = u.stores.backgroundDue(ctx, r, a.Lease, now); err != nil {
			return AttemptResult{}, err
		}
	}
	in, err := u.driveIn(ctx, r, a.Lease, a.Canceled, auto)
	if err != nil {
		return AttemptResult{}, err
	}
	dr, err := u.drive(ctx, in)
	if err != nil {
		return AttemptResult{}, err
	}
	fin, err := finish(dr, a.Canceled)
	if err != nil {
		return AttemptResult{}, err
	}
	switch fin.kind {
	case finishRetry:
		return AttemptResult{Kind: ResultRetry}, nil
	case finishEnd:
		return u.endRun(ctx, u.scope(), r, a.Lease, fin.end, a.Canceled)
	}
	return u.park(ctx, r, a, fin.delegations, next)
}

// park admits every delegation the loop deferred in one Tx, so a parked
// run always has the child runs it waits for; the item then sleeps past
// WaitGen, until next at the latest: the earliest deadline of the children
// already waited on, or of those just admitted. A parent stopping by then
// admits none: its stop woke the item, whose next attempt ends the run
// stopped. The run itself stores nothing: the loop folds what it waits for
// from history.
func (u *Attempts) park(ctx context.Context, r domain.Record, a Attempt, calls []DelegationCall, next time.Time) (AttemptResult, error) {
	fgAt, err := u.admitChildren(ctx, r, a.Lease, calls)
	if err != nil {
		return AttemptResult{}, err
	}
	if !fgAt.IsZero() && (next.IsZero() || fgAt.Before(next)) {
		next = fgAt
	}
	return AttemptResult{Kind: ResultWait, WaitGen: a.WaitGen, Next: next}, nil
}
