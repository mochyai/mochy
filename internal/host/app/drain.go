package app

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Drain handles SIGTERM, SIGINT and desktop exit. Its grace and probe
// delay are the booted plan's Timings.
type Drain struct {
	proc     *ProcessHolder
	clk      kernel.Clock
	maxGrace atomic.Int64
}

func NewDrain(proc *ProcessHolder, clk kernel.Clock) *Drain {
	return &Drain{proc: proc, clk: clk}
}

// CapGrace lowers the drain grace used by Run when positive.
func (d *Drain) CapGrace(max time.Duration) {
	if max <= 0 {
		return
	}
	for {
		cur := d.maxGrace.Load()
		if cur > 0 && cur <= int64(max) {
			return
		}
		if d.maxGrace.CompareAndSwap(cur, int64(max)) {
			return
		}
	}
}

// Run drains once and returns the stop reason. A repeated call, or one
// made while booting, waits for the stop and returns the recorded reason
// with no error of its own. The error joins what releasing reported.
//
// The runtime's Drain and Close, the store's Retire and Close all run
// under the one deadline (release). At the deadline Run returns
// StopDeadline at once and leaves them running: the process exits as a
// crash does, and the liveness row's expiry hands the unfinished work to
// the next one.
func (d *Drain) Run(ctx context.Context) (domain.StopReason, error) {
	prev, tm, err := d.proc.beginDrain(d.clk.Now(), time.Duration(d.maxGrace.Load()))
	if err != nil || prev != domain.StateServing {
		return d.wait(ctx)
	}
	d.probeDelay(ctx, tm.DrainProbeDelay)
	rt, db, deadline := d.proc.handedOver()
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deadline.Sub(d.clk.Now()))
	defer cancel()
	released := make(chan error, 1)
	go func() { released <- release(dctx, rt, db) }()
	var errs []error
	reason := domain.StopDrained
	select {
	case err := <-released:
		errs = append(errs, err)
		if !d.clk.Now().Before(deadline) || errors.Is(err, context.DeadlineExceeded) {
			reason = domain.StopDeadline
		}
	case <-dctx.Done():
		reason = domain.StopDeadline
		errs = append(errs, fmt.Errorf("host: release past the drain deadline: %w", dctx.Err()))
	}
	errs = append(errs, d.proc.stop(reason))
	return reason, errors.Join(errs...)
}

// release is the shutdown order (D-r2-9): the runtime's Drain lets the
// running attempts reach a committed boundary and let go of their keys;
// Retire then marks the process's liveness row dead, so another process
// takes the keys left over at once; Close comes last. Retire first would
// fence the last commits and have them redone elsewhere. A Retire that
// cannot reach the database leaves the row to expire.
func release(ctx context.Context, rt Runtime, db store.DB) error {
	var errs []error
	if rt != nil {
		errs = append(errs, rt.Drain(ctx))
	}
	if db != nil {
		errs = append(errs, db.Process().Retire(ctx))
	}
	if rt != nil {
		errs = append(errs, rt.Close())
	}
	if db != nil {
		errs = append(errs, db.Close())
	}
	return errors.Join(errs...)
}

// probeDelay waits delay unless ctx ends first.
func (d *Drain) probeDelay(ctx context.Context, delay time.Duration) {
	t := d.clk.NewTimer(delay)
	defer t.Stop()
	select {
	case <-t.C():
	case <-ctx.Done():
	}
}

func (d *Drain) wait(ctx context.Context) (domain.StopReason, error) {
	select {
	case <-d.proc.Done():
		return d.proc.Reason(), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
