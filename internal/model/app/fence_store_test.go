package app_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
)

// An attempt whose holder was taken over while it waited is fenced: its next
// retry fails with a lost lease before anything is sent and leaves the route
// and the health rows as they were, and the new holder's call goes through
// and takes the route.
func TestStaleGenerationAttemptFencedEndToEnd(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{modelsql.Migrations(), usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx, owner := t.Context(), newOwner()
		e := newCompatEnv(t, db, noDefaults())
		up := fakeoai.New(t, fakeoai.Fail(503, "busy"), fakeoai.Text("fresh"))
		scope := domain.OwnerScope(owner)
		channel, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: "channel", BaseURL: up.URL(), Format: domain.FormatOpenAI, Location: server, Key: app.Key{Plain: kernel.NewSecret("sk-fixture")}})
		if err != nil {
			t.Fatal(err)
		}
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "chat", Name: "Chat"})
		if err != nil {
			t.Fatal(err)
		}
		m = bind(t, e, owner, m, channel.ID, "chat")
		clock := logicalclock.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
		routes := modelsql.NewRoutes(db)
		router := e.realRouter(t, routes, app.UsageLog{Begin: usageapp.NewBegin(db, usagedata.Bind, clock), Finish: usageapp.NewFinish(db, usagedata.Bind, clock)},
			app.NewCredentials(e.sealer, nil, nil, e.sealer), app.WithClock(clock))
		key := kernel.WriterKey("branch")
		spec := app.CallSpec{Owner: owner, Branch: "branch", Run: "old", Root: "old", Model: m.ID, Purpose: "chat", Lease: storetest.TakeOver(t, db, key, true)}
		old, err := router.Bind(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		defer old.Release()
		_, err = old.Model.Generate(ctx, []*schema.Message{schema.UserMessage("hi")})
		if !old.Failover.ShouldFailover(ctx, nil, err) {
			t.Fatalf("first failure=%v", err)
		}
		next, _, err := old.Failover.GetFailoverModel(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		before, err := routes.Load(ctx, owner, m.ID, spec.Branch)
		if err != nil {
			t.Fatal(err)
		}
		spec.Lease = storetest.TakeOver(t, db, key, false)
		if _, err := next.Generate(ctx, []*schema.Message{schema.UserMessage("hi")}); !errors.Is(err, store.ErrLeaseLost) {
			t.Fatalf("stale attempt=%v", err)
		}
		after, err := routes.Load(ctx, owner, m.ID, spec.Branch)
		if err != nil || !reflect.DeepEqual(after.Route, before.Route) || !reflect.DeepEqual(after.Failures, before.Failures) || len(up.Requests()) != 1 {
			t.Fatalf("stale attempt changed route/health or sent: before=%+v after=%+v requests=%d err=%v", before, after, len(up.Requests()), err)
		}
		spec.Run, spec.Root = "fresh", "fresh"
		fresh, err := router.Bind(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		defer fresh.Release()
		if got := generateWithFailover(t, ctx, fresh); got != "fresh" {
			t.Fatalf("new holder=%q", got)
		}
		after, err = routes.Load(ctx, owner, m.ID, spec.Branch)
		if err != nil || after.Route == nil || after.Route.Run != "fresh" || len(up.Requests()) != 2 {
			t.Fatalf("new holder route=%+v requests=%d err=%v", after.Route, len(up.Requests()), err)
		}
	})
}
