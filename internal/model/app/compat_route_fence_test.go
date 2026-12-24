package app_test

import (
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// A branch's chain is written under the calling attempt's lease. An
// attempt that slept past its lease while a newer attempt on the branch
// took the writer key over still fails its call to the end, but its chain
// is refused: the row keeps the newer attempt's chain.
func TestStaleAttemptRouteWriteRefused(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		ch := createChannel(t, e, o, "cloud", server)
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: domain.OwnerScope(o), Key: "gpt-4", Name: "GPT"})
		if err != nil {
			t.Fatal(err)
		}
		m = bind(t, e, o, m, ch.ID, "gpt-4")
		branch := kernel.BranchID("br_" + string(o))
		key := kernel.WriterKey(branch)
		spec := func(run kernel.RunID, lease kernel.LeaseRef) app.CallSpec {
			return app.CallSpec{Owner: o, Branch: branch, Run: run, Root: run, Lease: lease, Admit: "k-" + string(run),
				Purpose: "chat", Model: m.ID}
		}

		// The old attempt holds the key, binds, then sleeps; its process
		// is taken for dead and run-2's attempt takes the key over.
		old := storetest.TakeOver(t, e.db, key, true)
		stale, err := e.router.Bind(ctx, spec("run-1", old))
		if err != nil {
			t.Fatal(err)
		}
		defer stale.Release()
		newer := storetest.TakeOver(t, e.db, key, false)
		fresh, err := e.router.Bind(ctx, spec("run-2", newer))
		if err != nil {
			t.Fatal(err)
		}
		defer fresh.Release()
		failChain(t, fresh)
		routes := modelsql.NewRoutes(e.db)
		want, _, err := routes.Route(ctx, o, branch)
		if err != nil || want == nil || want.Run != "run-2" {
			t.Fatalf("newer attempt's chain = %+v, %v; want run-2's", want, err)
		}

		// The old attempt wakes and fails its call to the end.
		failChain(t, stale)
		got, _, err := routes.Route(ctx, o, branch)
		if err != nil || got == nil || got.Run != want.Run || got.Admit != want.Admit {
			t.Fatalf("after the stale attempt the branch records %+v, %v; want run-2's %+v", got, err, want)
		}
	})
}

// failChain runs b's chain as eino's failover does until it stops: every
// client build fails, so the chain ends on its last channel.
func failChain(t *testing.T, b app.Bound) {
	t.Helper()
	ctx := t.Context()
	var model einomodel.BaseChatModel = b.Model
	for range 40 {
		if _, err := model.Generate(ctx, []*schema.Message{schema.UserMessage("hi")}); err == nil {
			t.Fatal("generate succeeded through a failing client factory")
		} else if !b.Failover.ShouldFailover(ctx, nil, err) {
			return
		}
		var err error
		if model, _, err = b.Failover.GetFailoverModel(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("the chain never stopped")
}
