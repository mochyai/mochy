package app_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

type retrySignal struct {
	once  sync.Once
	ready chan<- struct{}
}

func (n *retrySignal) Retried(app.Retry)   { n.once.Do(func() { n.ready <- struct{}{} }) }
func (*retrySignal) Switched(app.Fallback) {}

// Two hundred switch-now requests, from this process and from a peer that
// reaches it through the shared hint bus, arrive while twenty calls wait out
// a backoff. Every call ends on the channel it was switched to and sends once
// to each channel, the goroutines are gone when the test binary ends (TestMain
// fails a leak), and the subscription still delivers a hint after the burst.
func TestSwitchNowStormNoLeak(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		owner := newOwner()
		scope := domain.OwnerScope(owner)
		ups := map[string]*fakeoai.Server{
			"a": fakeoai.New(t, fakeoai.Times(21, fakeoai.Fail(503, "busy"))...),
			"b": fakeoai.New(t, fakeoai.Times(21, fakeoai.Text("ok"))...),
		}
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "chat", Name: "Chat"})
		if err != nil {
			t.Fatal(err)
		}
		var chA domain.ChannelID
		for _, key := range []string{"a", "b"} {
			ch, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: key, ClientKey: key, BaseURL: ups[key].URL(), Format: domain.FormatOpenAI, Location: server, Key: app.Key{Plain: kernel.NewSecret("sk-fixture")}})
			if err != nil {
				t.Fatal(err)
			}
			if key == "a" {
				chA = ch.ID
			}
			m = bind(t, e, owner, m, ch.ID, "chat")
		}
		routes := modelsql.NewRoutes(e.db)
		newRouter := func() *app.Router {
			return e.realRouter(t, routes, app.UsageLog{Begin: e.usage, Finish: discardFinish{}},
				app.NewCredentials(e.sealer, nil, nil, e.sealer),
				app.WithRetryPolicy(domain.RetryPolicy{MaxRetries: domain.MaxRetries}),
				app.WithBackoff(func(int) time.Duration { return time.Hour }))
		}
		router, peer := newRouter(), newRouter()
		router.WatchSwitches(ctx)
		ready := make(chan struct{}, 21)
		done := make(chan error, 21)
		start := func(i int) kernel.BranchID {
			branch := kernel.BranchID(fmt.Sprintf("branch-%d", i))
			run := kernel.RunID(fmt.Sprintf("run-%d", i))
			if err := routes.SaveRoute(ctx, owner, branch, domain.RouteState{
				Model:   m.ID,
				Run:     "run-warm",
				Channel: domain.ChannelRef{ID: chA, Upstream: "chat", Key: "a", Name: "a"},
				WarmAt:  time.Now(),
			}, nil); err != nil {
				t.Fatal(err)
			}
			bound, err := router.Bind(ctx, app.CallSpec{Owner: owner, Branch: branch, Run: run, Root: run, Model: m.ID, Purpose: "chat",
				Lease: storetest.TakeOver(t, e.db, kernel.WriterKey(branch), true), Notices: &retrySignal{ready: ready}})
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				defer bound.Release()
				reply, err := failoverChain(ctx, bound)
				if err == nil && reply != "ok" {
					err = fmt.Errorf("reply %q", reply)
				}
				done <- err
			}()
			return branch
		}
		wait := func(ch <-chan struct{}) {
			t.Helper()
			select {
			case <-ch:
			case <-time.After(testkit.Patience):
				t.Fatal("call never entered backoff")
			}
		}
		finish := func() {
			t.Helper()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(testkit.Patience):
				t.Fatal("switch did not end backoff")
			}
		}
		branches := make([]kernel.BranchID, 20)
		for i := range branches {
			branches[i] = start(i)
		}
		for range branches {
			wait(ready)
		}
		var wg sync.WaitGroup
		failures := make(chan error, 200)
		for i := range 200 {
			wg.Go(func() {
				caller := router
				if i%2 == 1 {
					caller = peer
				}
				if err := caller.SwitchNow(ctx, owner, branches[i%20], m.ID, "a", "b"); err != nil {
					failures <- err
				}
			})
		}
		wg.Wait()
		close(failures)
		for err := range failures {
			t.Error(err)
		}
		for range branches {
			finish()
		}
		// The shared subscription still delivers after the burst and its stale hints.
		branch := start(20)
		wait(ready)
		if err := peer.SwitchNow(ctx, owner, branch, m.ID, "a", "b"); err != nil {
			t.Fatal(err)
		}
		finish()
		if a, b := len(ups["a"].Requests()), len(ups["b"].Requests()); a != 21 || b != 21 {
			t.Fatalf("requests=%d/%d, want one per channel per call", a, b)
		}
	})
}
