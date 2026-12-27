// Package worker is the clientexec work entry: Kinds registers clientexec.sweep,
// which purges expired browser executor leases and aged cross-replica relay calls,
// and JoinSweep queues it.
package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// SweepKind is the periodic clientexec purge job kind.
const SweepKind workdomain.KindName = "clientexec.sweep"

// SweepEvery spaces the sweeps.
const SweepEvery = time.Minute

const sweepKey = "clientexec.sweep"

var sweepSpec = workdomain.KindSpec{
	MaxAttempts: 3,
	Timeout:     time.Minute,
	Retention:   time.Minute,
	Backoff:     workdomain.BackoffPolicy{Base: time.Second, Cap: 10 * time.Second},
}

// Kinds returns the clientexec.sweep work registration.
func Kinds(purge func(context.Context) error, clock kernel.Clock) []workapp.KindReg {
	return []workapp.KindReg{{
		Name:          SweepKind,
		Spec:          sweepSpec,
		MaxConcurrent: 1,
		Handler: workapp.HandlerFunc(func(ctx context.Context, _ workapp.AttemptInput) workdomain.Outcome {
			if err := purge(ctx); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "clientexec: sweep failed; retrying at the next one", "err", err)
			}
			next := clock.Now().Add(SweepEvery)
			return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &next}
		}),
	}}
}

// Enqueuer is the work.Queue command JoinSweep calls.
type Enqueuer interface {
	EnqueueTx(ctx context.Context, tx store.Tx, req workapp.EnqueueReq) (workdomain.ItemID, bool, error)
}

// JoinSweep queues clientexec.sweep in tx, due now, keeping any item already queued.
func JoinSweep(ctx context.Context, tx store.Tx, w Enqueuer) error {
	_, _, err := w.EnqueueTx(ctx, tx, workapp.EnqueueReq{Kind: SweepKind, Key: sweepKey, Payload: []byte(sweepKey)})
	return err
}
