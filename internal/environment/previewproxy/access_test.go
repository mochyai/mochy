package previewproxy

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type liveGrant struct {
	app.PreviewsStore
	grant domain.PreviewGrant
}

func (s liveGrant) Get(context.Context, string) (domain.PreviewGrant, error) { return s.grant, nil }

func TestPreviewRechecksLiveAccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := logicalclock.New(time.Unix(1800000000, 0))
		allowed := true
		checks := 0
		plan := app.SandboxPlan{Provider: "sandbox", Gate: func(_ context.Context, _ store.Snapshot, owner kernel.OwnerID) (bool, error) {
			checks++
			return owner == "alice" && allowed, nil
		}}
		lc := app.NewLifecycle(app.LifecycleConfig{Plan: plan, Clock: clock})
		watch := func(kind domain.TargetKind) context.Context {
			grant := domain.PreviewGrant{Owner: "alice", ID: "p", TargetKind: kind, ExpiresAt: clock.Now().Add(time.Hour)}
			svc := app.NewPreviews(app.PreviewsConfig{Store: liveGrant{grant: grant}, Clock: clock, Lifecycle: lc})
			h := &Handler{clock: clock, previews: svc, log: slog.New(slog.DiscardHandler)}
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			go h.watchLongLived(ctx, cancel, grant, cookieClaims{})
			return ctx
		}
		cloud, local := watch(domain.TargetSandbox), watch(domain.TargetLocalHost)
		synctest.Wait()
		for i := 1; i <= 2; i++ {
			clock.AdvanceTo(clock.Now().Add(sessionPollEvery))
			synctest.Wait()
			if (cloud.Err() == nil) != allowed || local.Err() != nil || checks != i {
				t.Fatalf("allowed=%v, cloud=%v, local=%v, checks=%d", allowed, cloud.Err(), local.Err(), checks)
			}
			allowed = false
		}
	})
}
