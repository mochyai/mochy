package app_test

import (
	"fmt"
	"testing"
	"time"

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
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// An upstream on a priced, credited deployment channel that reports a
// token count no model can have is still served and never moves the owner's
// balance: usage refuses the report, so the product of count and price
// cannot wrap into a credit. No stored record carries the count. The next
// call, with a sane report, is charged exactly its cost. Real Router, usage
// and store; the fake upstream is the channel.
// 钉待定行为：MODEL-OVERFLOW-BOUND（上限由接手者裁定，待负责人确认；
// 拒绝后记录留作 open，由 attempt 结束时标 interrupted，不记 Known=false 的 completed）。
func TestHostileTokenCountNeverMovesTheBalance(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{modelsql.Migrations(), usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		hostile := &fakeoai.Usage{PromptTokens: 1 << 62, CompletionTokens: 1, TotalTokens: 1<<62 + 1}
		sane := &fakeoai.Usage{PromptTokens: 100, CompletionTokens: 10, TotalTokens: 110}
		reply := func(u *fakeoai.Usage) fakeoai.Reply { r := fakeoai.Text("served"); r.Usage = u; return r }
		up := fakeoai.New(t, reply(hostile), reply(sane))

		const grant = 5.0 // credits; 2 and 8 credits per million tokens in and out
		system, err := app.NewSystemChannels([]app.SystemChannel{{ID: "ds", Name: "official", Format: domain.FormatOpenAI,
			BaseURL: up.URL(), Key: kernel.NewSecret("sk-ds"), Grant: &[]float64{grant}[0],
			Models: []app.SystemListing{{Model: "chat", Upstream: "up", Price: app.Price{Input: 2, Output: 8}}}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e := newCompatEnv(t, db, noDefaults())
		owner := newOwner()
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: domain.OwnerScope(owner), Key: "chat", Name: "Chat"})
		if err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		clock := logicalclock.New(at)
		router := e.realRouter(t, modelsql.NewRoutes(db), app.UsageLog{Begin: usageapp.NewBegin(db, usagedata.Bind, clock), Finish: usageapp.NewFinish(db, usagedata.Bind, clock)},
			app.NewCredentials(e.sealer, nil, system, e.sealer), app.WithClock(clock), app.WithSystem(system))

		balance := func() int64 {
			t.Helper()
			b, err := usageapp.NewBalance(db, usagedata.Bind).Do(ctx, owner, "managed:ds", usagedomain.ToMicro(grant))
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		call := func(n int) {
			t.Helper()
			branch := kernel.BranchID(fmt.Sprintf("branch-%d", n))
			bound, err := router.Bind(ctx, app.CallSpec{Owner: owner, Branch: branch, Run: "run", Root: "run", Purpose: "chat",
				Model: m.ID, Lease: storetest.TakeOver(t, db, kernel.WriterKey(branch), true)})
			if err != nil {
				t.Fatal(err)
			}
			if got := generateWithFailover(t, ctx, bound); got != "served" {
				t.Fatalf("call %d reply %q", n, got)
			}
			bound.Release()
		}

		call(1)
		if got, want := balance(), usagedomain.ToMicro(grant); got != want {
			t.Fatalf("balance after the hostile report = %d, want the grant %d", got, want)
		}
		rows, _, err := usagedata.New(db).Requests(ctx, owner, usageapp.Filter{From: at.Add(-time.Hour), To: at.Add(time.Hour)}, usageapp.Cursor{}, 10)
		if err != nil || len(rows) != 1 {
			t.Fatalf("rows %+v, %v", rows, err)
		}
		if u := rows[0].Usage; u.Input > usagedomain.MaxTokens || u.Output > usagedomain.MaxTokens {
			t.Fatalf("record carries the hostile count: %+v", rows[0])
		}

		call(2)
		want := usagedomain.ToMicro(grant) - (100*usagedomain.ToMicro(2)+10*usagedomain.ToMicro(8)+usagedomain.MicroCredits-1)/usagedomain.MicroCredits
		if got := balance(); got != want {
			t.Fatalf("balance after a sane report = %d, want %d", got, want)
		}
	})
}
