package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// FinishInput ends one request; Failure nil means it completed.
type FinishInput struct {
	RequestID domain.RequestID
	Usage     domain.TokenUsage
	Failure   *Failure
}

// Finish records how a request ended and charges it to the owner's
// balance on its channel in the same Tx. It passes no fence, so a late
// Finish still upgrades an Interrupted record and is charged: the
// upstream was paid.
type Finish struct {
	tx    Transactor
	bind  Binder
	clock kernel.Clock
}

func NewFinish(t Transactor, b Binder, c kernel.Clock) *Finish {
	return &Finish{tx: t, bind: b, clock: c}
}

// finishRetries bounds transient conflict retries on Finish (matching model's
// beginUsage retry budget).
const finishRetries = 3

// Do errors: domain.ErrNotBegun, domain.ErrFinishConflict,
// domain.ErrInvalidUsage, or a storage error. Replaying the same Finish is
// a no-op. Transient conflicts (store.ErrRetryable, store.ErrVersionConflict)
// are retried up to finishRetries times.
func (f *Finish) Do(ctx context.Context, in FinishInput) error {
	fin := domain.Finish{Outcome: outcomeOf(in.Failure), Usage: in.Usage}
	at := f.clock.Now()
	var err error
	for try := 1; try <= finishRetries; try++ {
		err = inTx(ctx, f.tx, f.bind, func(ctx context.Context, r Repos) error {
			rec, ver, err := r.Records().Get(ctx, in.RequestID)
			if err != nil {
				return err
			}
			if rec == nil {
				return domain.ErrNotBegun
			}
			t, err := update(ctx, r.Records(), rec, ver, func(rec *domain.UsageRecord) (domain.Change, bool, error) {
				return rec.Finish(fin, at)
			})
			if err != nil || t == nil {
				return err
			}
			if err := r.Rollups().Apply(ctx, domain.RollupDeltas(*t)); err != nil {
				return err
			}
			if c := t.Charge(); c != 0 {
				return r.Balances().Charge(ctx, t.Attribution.Owner, t.Attribution.ChargeChannel(), c)
			}
			return nil
		})
		if err == nil || ctx.Err() != nil || (!errors.Is(err, store.ErrRetryable) && !errors.Is(err, store.ErrVersionConflict)) {
			return err
		}
	}
	return err
}

func outcomeOf(f *Failure) domain.Outcome {
	switch {
	case f == nil:
		return domain.OutcomeCompleted
	case f.Cancelled:
		return domain.OutcomeCancelled
	}
	return domain.OutcomeFailed
}

// update applies step to rec and saves it at ver. On a version conflict it
// rereads once in the same Tx and lets step decide again. It returns the
// saved change's transition, nil when nothing changed.
func update(ctx context.Context, rs Records, rec *domain.UsageRecord, ver int64,
	step func(*domain.UsageRecord) (domain.Change, bool, error)) (*domain.Transition, error) {
	for retried := false; ; retried = true {
		ch, changed, err := step(rec)
		if err != nil || !changed {
			return nil, err
		}
		err = rs.Save(ctx, rec, ver)
		if err == nil {
			return &ch.Transition, nil
		}
		if retried || !errors.Is(err, store.ErrVersionConflict) {
			return nil, err
		}
		id := rec.ID()
		if rec, ver, err = rs.Get(ctx, id); err != nil {
			return nil, err
		}
		if rec == nil {
			return nil, domain.ErrNotBegun
		}
	}
}
