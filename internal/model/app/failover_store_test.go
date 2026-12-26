package app_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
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
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// A served channel remains selected until it fails. The next failure chain
// starts at the top, with shorter retries for recently failed channels while
// a healthy alternative remains. Usage records every HTTP attempt once.
func TestSixRoundsFailoverOverRealStore(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{modelsql.Migrations(), usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		e := newCompatEnv(t, db, noDefaults())
		owner := newOwner()
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: domain.OwnerScope(owner), Key: "chat", Name: "Chat"})
		if err != nil {
			t.Fatal(err)
		}
		success := func(key string) fakeoai.Reply {
			r := fakeoai.Text("served-" + key)
			r.Usage = &fakeoai.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}
			return r
		}
		a := append(fakeoai.Times(5, fakeoai.Fail(503, "busy")), success("a"))
		b := append([]fakeoai.Reply{success("b")}, fakeoai.Times(11, fakeoai.Fail(503, "busy"))...)
		c := append(fakeoai.Times(4, success("c")), fakeoai.Times(11, fakeoai.Fail(503, "busy"))...)
		ups := []*fakeoai.Server{fakeoai.New(t, a...), fakeoai.New(t, b...), fakeoai.New(t, c...)}
		var ids [3]domain.ChannelID
		for i, up := range ups {
			key := string(rune('a' + i))
			ch, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: domain.OwnerScope(owner),
				Name: key, ClientKey: key, BaseURL: up.URL(), Format: domain.FormatOpenAI,
				Location: server, Key: app.Key{Plain: kernel.NewSecret("sk-test-" + key)}})
			if err != nil {
				t.Fatal(err)
			}
			ids[i] = ch.ID
			m = bind(t, e, owner, m, ch.ID, "up-"+key)
		}
		at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		clock := logicalclock.New(at)
		routes, usage := modelsql.NewRoutes(db), usagedata.New(db)
		router := e.realRouter(t, routes, app.UsageLog{Begin: usageapp.NewBegin(db, usagedata.Bind, clock), Finish: usageapp.NewFinish(db, usagedata.Bind, clock)},
			app.NewCredentials(e.sealer, nil, nil, e.sealer), app.WithClock(clock))
		branch := kernel.BranchID("session")
		lease := storetest.TakeOver(t, db, kernel.WriterKey(branch), true)
		bound, err := router.Bind(ctx, app.CallSpec{Owner: owner, Branch: branch, Run: "run-session", Root: "run-session",
			Lease: lease, Admit: "session", Purpose: "chat", Model: m.ID})
		if err != nil {
			t.Fatal(err)
		}
		defer bound.Release()
		var totals, completed [3]int
		for round, step := range []struct {
			hits   [3]int
			served int
			failed []int
		}{
			{[3]int{3, 1, 0}, 1, []int{0}},
			{[3]int{2, 11, 1}, 2, []int{0, 1}},
			{[3]int{0, 0, 1}, 2, []int{0, 1}},
			{[3]int{0, 0, 1}, 2, []int{0, 1}},
			{[3]int{0, 0, 1}, 2, []int{0, 1}},
			{[3]int{1, 0, 11}, 0, []int{1, 2}},
		} {
			got := generateWithFailover(t, ctx, bound)
			if want := "served-" + string(rune('a'+step.served)); got != want {
				t.Fatalf("round %d reply %q, want %q", round+1, got, want)
			}
			for i, up := range ups {
				totals[i] += step.hits[i]
				if n := len(up.Requests()); n != totals[i] {
					t.Fatalf("round %d channel %d sent %d requests, want %d", round+1, i, n, totals[i])
				}
			}
			state, err := routes.Load(ctx, owner, m.ID, branch)
			if err != nil {
				t.Fatal(err)
			}
			if state.Route == nil || state.Route.Channel.ID != ids[step.served] || len(state.Route.Failed) != 0 {
				t.Fatalf("round %d route = %+v", round+1, state.Route)
			}
			if len(state.Failures) != len(step.failed) {
				t.Fatalf("round %d failures = %+v, want channels %v", round+1, state.Failures, step.failed)
			}
			for _, i := range step.failed {
				if _, ok := state.Failures[fmt.Sprintf("%s|up-%c", ids[i], 'a'+i)]; !ok {
					t.Fatalf("round %d lacks failed channel %d: %+v", round+1, i, state.Failures)
				}
			}
			rows, next, err := usage.Requests(ctx, owner, usageapp.Filter{From: at.Add(-time.Hour), To: at.Add(time.Hour)}, usageapp.Cursor{}, 100)
			if err != nil || next != (usageapp.Cursor{}) || len(rows) != totals[0]+totals[1]+totals[2] {
				t.Fatalf("round %d usage rows=%d cursor=%+v err=%v", round+1, len(rows), next, err)
			}
			counts := map[string]usagedomain.Counts{}
			tokens := map[string]usagedomain.Tokens{}
			for _, row := range rows {
				key := row.Attribution.ChannelID
				c, tok := counts[key], tokens[key]
				switch row.Status {
				case usagedomain.StatusCompleted:
					c.Completed++
					tok.Input += row.Usage.Input
					tok.Output += row.Usage.Output
				case usagedomain.StatusFailed:
					c.Failed++
				default:
					t.Fatalf("round %d unfinished usage: %+v", round+1, row)
				}
				counts[key], tokens[key] = c, tok
			}
			// Each request's row is its own channel's: a channel has one row
			// per request it received, completed only for the replies it served.
			completed[step.served]++
			for i := range ups {
				want := usagedomain.Counts{Completed: int64(completed[i]), Failed: int64(totals[i] - completed[i])}
				if got := counts[string(ids[i])]; got != want {
					t.Fatalf("round %d channel %d usage counts = %+v, want %+v", round+1, i, got, want)
				}
			}
			hours, err := usage.OwnerHourly(ctx, owner, at.Add(-time.Hour), at.Add(time.Hour))
			if err != nil || len(hours) != len(counts) {
				t.Fatalf("rollups=%+v err=%v, want %d channels", hours, err, len(counts))
			}
			var done, input, output int64
			for _, hour := range hours {
				if hour.Counts != counts[hour.ChannelID] || hour.Tokens != tokens[hour.ChannelID] {
					t.Fatalf("round %d rollup differs from records: %+v", round+1, hour)
				}
				done += hour.Counts.Completed
				input += hour.Tokens.Input
				output += hour.Tokens.Output
			}
			if done != int64(round+1) || input != done*3 || output != done*2 {
				t.Fatalf("round %d completed=%d tokens=%d/%d", round+1, done, input, output)
			}
		}
	})
}

func generateWithFailover(t *testing.T, ctx context.Context, b app.Bound) string {
	t.Helper()
	got, err := failoverChain(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// failoverChain drives one call the way the agent does: each failure asks
// the bound failover whether to go on and for the model to go on with. It
// returns an error instead of failing the test so goroutines can use it.
func failoverChain(ctx context.Context, b app.Bound) (string, error) {
	var model einomodel.BaseChatModel = b.Model
	for range 40 {
		msg, err := model.Generate(ctx, []*schema.Message{schema.UserMessage("next")})
		if err == nil {
			return msg.Content, nil
		}
		if !b.Failover.ShouldFailover(ctx, nil, err) {
			return "", err
		}
		if model, _, err = b.Failover.GetFailoverModel(ctx, nil); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("failover chain exhausted without a result")
}
