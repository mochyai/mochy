// Package worker registers Memory's work kinds (maintain, refresh, post_run,
// cleanup, reset_sweep) along with rolling-upgrade drain handlers for legacy
// work kinds so in-flight items from earlier binaries complete cleanly.
package worker

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const week = 7 * 24 * time.Hour

var (
	postRunSpec = workdomain.KindSpec{MaxAttempts: 5, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: 2 * time.Second, Cap: time.Minute}}
	refreshSpec = workdomain.KindSpec{MaxAttempts: 5, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: 2 * time.Second, Cap: time.Minute}}
	maintainSpec = workdomain.KindSpec{MaxAttempts: 3, Timeout: 5 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: 5 * time.Second, Cap: time.Minute}}
	cleanupSpec = workdomain.KindSpec{MaxAttempts: 3, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
	resetSweepSpec = workdomain.KindSpec{MaxAttempts: 5, Timeout: 5 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: 2 * time.Second, Cap: time.Minute}}
	drainSpec = workdomain.KindSpec{MaxAttempts: 2, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
)

// Kinds returns Memory's live work kinds plus rolling-upgrade drain handlers.
func Kinds(svc *app.Service) []workapp.KindReg {
	return []workapp.KindReg{
		{Name: app.KindPostRun, Spec: postRunSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.PostRun)},
		{Name: app.KindRefresh, Spec: refreshSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.Refresh)},
		{Name: app.KindMaintain, Spec: maintainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.Maintain)},
		{Name: app.KindCleanup, Spec: cleanupSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.Cleanup)},
		{Name: app.KindResetSweep, Spec: resetSweepSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.ResetSweep)},
		// Safe rolling-upgrade drain handler for pre-upgrade KindReset items
		// (preserves all files and logs a warning).
		{Name: app.KindReset, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.ResetItem)},
		{Name: app.KindGenerate, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainLegacy)},
		{Name: app.KindStage1, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainLegacy)},
		{Name: app.KindConsolidate, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainLegacy)},
	}
}

// Terminal returns memory's lock-free terminal hooks. None of these hooks ever
// acquire LockScope or touch memory_* tables.
func Terminal(svc *app.Service) map[workdomain.KindName]func(context.Context, store.Tx, workdomain.Item, workdomain.ItemTerminated, kernel.LeaseRef) error {
	return map[workdomain.KindName]func(context.Context, store.Tx, workdomain.Item, workdomain.ItemTerminated, kernel.LeaseRef) error{
		app.KindMaintain: func(ctx context.Context, tx store.Tx, it workdomain.Item, ev workdomain.ItemTerminated, _ kernel.LeaseRef) error {
			if ev.State != workdomain.Dead {
				return nil
			}
			return svc.WorkDead(ctx, tx, ev.Kind, it.Payload())
		},
		app.KindResetSweep: func(ctx context.Context, tx store.Tx, it workdomain.Item, ev workdomain.ItemTerminated, _ kernel.LeaseRef) error {
			if ev.State != workdomain.Dead {
				return nil
			}
			return svc.ResetSweepDead(ctx, tx, it.Payload())
		},
		app.KindReset: func(ctx context.Context, tx store.Tx, it workdomain.Item, _ workdomain.ItemTerminated, _ kernel.LeaseRef) error {
			return svc.ResetEnded(ctx, tx, it.Payload())
		},
	}
}
