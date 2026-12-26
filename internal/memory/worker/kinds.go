// Package worker registers Memory's live work kinds (maintain, cleanup, mirror)
// along with rolling-upgrade drain handlers for historical work kinds so
// in-flight items from earlier binaries complete cleanly.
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
	maintainSpec = workdomain.KindSpec{MaxAttempts: 3, Timeout: 5 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: 5 * time.Second, Cap: time.Minute}}
	cleanupSpec = workdomain.KindSpec{MaxAttempts: 3, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
	mirrorSpec = workdomain.KindSpec{MaxAttempts: 5, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: 2 * time.Second, Cap: time.Minute}}
	drainSpec = workdomain.KindSpec{MaxAttempts: 2, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
)

// Kinds returns Memory's live work kinds plus rolling-upgrade drain handlers.
func Kinds(svc *app.Service) []workapp.KindReg {
	return []workapp.KindReg{
		{Name: app.KindMaintain, Spec: maintainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.Maintain)},
		{Name: app.KindCleanup, Spec: cleanupSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.Cleanup)},
		{Name: app.KindMirror, Spec: mirrorSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.Mirror)},
		// Rolling-upgrade drain handlers for historical work kinds.
		{Name: app.KindPostRun, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainPostRun)},
		{Name: app.KindRefresh, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainRefresh)},
		{Name: app.KindReset, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.ResetItem)},
		{Name: app.KindGenerate, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainLegacy)},
		{Name: app.KindStage1, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainLegacy)},
		{Name: app.KindConsolidate, Spec: drainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainLegacy)},
	}
}

// Terminal returns memory's work terminal hooks. KindMirror intentionally has
// NO terminal hook so mirror failures never acquire LockScope or spin retries.
func Terminal(svc *app.Service) map[workdomain.KindName]func(context.Context, store.Tx, workdomain.Item, workdomain.ItemTerminated, kernel.LeaseRef) error {
	return map[workdomain.KindName]func(context.Context, store.Tx, workdomain.Item, workdomain.ItemTerminated, kernel.LeaseRef) error{
		app.KindMaintain: func(ctx context.Context, tx store.Tx, it workdomain.Item, ev workdomain.ItemTerminated, _ kernel.LeaseRef) error {
			if ev.State != workdomain.Dead {
				return nil
			}
			return svc.WorkDead(ctx, tx, ev.Kind, it.Payload())
		},
		app.KindReset: func(ctx context.Context, tx store.Tx, it workdomain.Item, _ workdomain.ItemTerminated, _ kernel.LeaseRef) error {
			return svc.ResetEnded(ctx, tx, it.Payload())
		},
	}
}
