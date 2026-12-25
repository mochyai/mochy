// Package worker registers Memory v2 work kinds (maintain, post_run, cleanup,
// reset) along with Release 1 legacy drain handlers (generate, stage1,
// consolidate) so in-flight legacy items hand off to memory_cursors without loss.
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
	postRunSpec = workdomain.KindSpec{MaxAttempts: 3, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
	refreshSpec = workdomain.KindSpec{MaxAttempts: 3, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
	cleanupSpec = workdomain.KindSpec{MaxAttempts: 3, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
	resetSpec = workdomain.KindSpec{MaxAttempts: 3, Timeout: 10 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
	legacyDrainSpec = workdomain.KindSpec{MaxAttempts: 2, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
)

// Kinds returns Memory v2 work registrations plus Release 1 legacy drain kinds.
func Kinds(svc *app.Service) []workapp.KindReg {
	return []workapp.KindReg{
		{Name: app.KindMaintain, Spec: maintainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.Maintain)},
		{Name: app.KindPostRun, Spec: postRunSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.PostRun)},
		{Name: app.KindRefresh, Spec: refreshSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.Refresh)},
		{Name: app.KindCleanup, Spec: cleanupSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.Cleanup)},
		{Name: app.KindReset, Spec: resetSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.ResetItem)},
		// Legacy v1 kinds drained cleanly into memory_cursors on upgrade.
		{Name: app.KindGenerate, Spec: legacyDrainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainLegacy)},
		{Name: app.KindStage1, Spec: legacyDrainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainLegacy)},
		{Name: app.KindConsolidate, Spec: legacyDrainSpec, MaxConcurrent: workapp.Unbounded, Handler: workapp.HandlerFunc(svc.DrainLegacy)},
	}
}

// Terminal returns memory's work terminal hooks.
func Terminal(svc *app.Service) map[workdomain.KindName]func(context.Context, store.Tx, workdomain.Item, workdomain.ItemTerminated, kernel.LeaseRef) error {
	deadBackoff := func(ctx context.Context, tx store.Tx, it workdomain.Item, ev workdomain.ItemTerminated, _ kernel.LeaseRef) error {
		if ev.State != workdomain.Dead {
			return nil
		}
		return svc.WorkDead(ctx, tx, ev.Kind, it.Payload())
	}
	return map[workdomain.KindName]func(context.Context, store.Tx, workdomain.Item, workdomain.ItemTerminated, kernel.LeaseRef) error{
		app.KindReset: func(ctx context.Context, tx store.Tx, it workdomain.Item, _ workdomain.ItemTerminated, _ kernel.LeaseRef) error {
			return svc.ResetEnded(ctx, tx, it.Payload())
		},
		app.KindMaintain: deadBackoff,
		app.KindRefresh:  deadBackoff,
	}
}
