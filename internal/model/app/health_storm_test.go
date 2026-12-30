package app_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// healthWrites records the result of every health write. The router only
// logs a write that failed, so without this a failed write would leave the
// test green.
type healthWrites struct {
	app.RouteRepo
	mu           sync.Mutex
	failed, done int
	errs         []error
}

func (h *healthWrites) note(counter *int, err error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	*counter++
	if err != nil {
		h.errs = append(h.errs, err)
	}
	return err
}

func (h *healthWrites) MarkFailed(ctx context.Context, scope domain.Scope, key string, at time.Time) error {
	err := h.RouteRepo.MarkFailed(ctx, scope, key, at)
	return h.note(&h.failed, err)
}

func (h *healthWrites) MarkServed(ctx context.Context, scope domain.Scope, key string, at time.Time) error {
	err := h.RouteRepo.MarkServed(ctx, scope, key, at)
	return h.note(&h.done, err)
}

// counts are the writes so far and the errors they returned.
func (h *healthWrites) counts() (failed, served int, errs []error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failed, h.done, append([]error(nil), h.errs...)
}

// Fifty concurrent calls on ten branches of one owner, with the first channel
// failing, leave one shared health row for that channel at the failure time.
// Every health write returns without an error on either engine (the router
// would only log one); a later call that is served through the channel clears
// the row.
func TestConcurrentCallsShareHealth(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, owner := t.Context(), newOwner()
		scope := domain.OwnerScope(owner)
		var healthy atomic.Bool
		a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			body := `{"choices":[{"message":{"role":"assistant","content":"healed"},"finish_reason":"stop"}]}`
			if !healthy.Load() {
				w.WriteHeader(503)
				body = `{"error":{"message":"busy"}}`
			}
			if _, err := fmt.Fprint(w, body); err != nil {
				t.Error(err)
			}
		}))
		defer a.Close()
		b := fakeoai.New(t, fakeoai.Times(50, fakeoai.Text("ok"))...)
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "chat", Name: "Chat"})
		if err != nil {
			t.Fatal(err)
		}
		var channels []domain.ChannelID
		for i, url := range []string{a.URL, b.URL()} {
			ch, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: fmt.Sprint(i), BaseURL: url, Format: domain.FormatOpenAI, Location: server, Key: app.Key{Plain: kernel.NewSecret("sk-fixture")}})
			if err != nil {
				t.Fatal(err)
			}
			channels = append(channels, ch.ID)
			m = bind(t, e, owner, m, ch.ID, "chat")
		}
		at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		clock := logicalclock.New(at)
		routes := modelsql.NewRoutes(e.db)
		writes := &healthWrites{RouteRepo: routes}
		router := e.realRouter(t, writes, app.UsageLog{Begin: e.usage, Finish: discardFinish{}}, app.NewCredentials(e.sealer, nil, nil, e.sealer), app.WithClock(clock))
		var specs []app.CallSpec
		for i := range 10 {
			branch := kernel.BranchID(fmt.Sprintf("branch-%d", i))
			run := kernel.RunID(fmt.Sprintf("run-%d", i))
			specs = append(specs, app.CallSpec{Owner: owner, Branch: branch, Run: run, Root: run, Model: m.ID, Purpose: "chat", Lease: storetest.TakeOver(t, e.db, kernel.WriterKey(branch), true)})
		}
		var wg sync.WaitGroup
		failures := make(chan error, 50)
		for i := range 50 {
			wg.Go(func() {
				bound, err := router.Bind(ctx, specs[i%10])
				if err != nil {
					failures <- err
					return
				}
				defer bound.Release()
				reply, err := failoverChain(ctx, bound)
				if err == nil && reply != "ok" {
					err = fmt.Errorf("reply %q", reply)
				}
				if err != nil {
					failures <- err
				}
			})
		}
		wg.Wait()
		close(failures)
		for err := range failures {
			t.Error(err)
		}
		if t.Failed() {
			return
		}
		// A call that binds after its branch saved the route starts on the
		// served channel, so how many calls record the failure varies; each
		// branch's first one must.
		if failed, _, errs := writes.counts(); failed < len(specs) || len(errs) != 0 {
			t.Fatalf("health writes: %d for %d branches, errors %v", failed, len(specs), errs)
		}
		state, err := routes.Load(ctx, owner, m.ID, specs[0].Branch)
		if err != nil {
			t.Fatal(err)
		}
		key := string(channels[0]) + "|chat"
		if len(state.Failures) != 1 || !state.Failures[domain.HealthEntry{Scope: scope, Key: key}].Equal(at) {
			t.Fatalf("shared health=%+v", state.Failures)
		}
		if len(b.Requests()) != 50 {
			t.Fatalf("served requests=%d", len(b.Requests()))
		}
		healthy.Store(true)
		clock.AdvanceTo(at.Add(domain.DefaultRoutingPolicy().StickyTTL))
		spec := specs[0]
		spec.Run = "healing"
		spec.Root = spec.Run
		bound, err := router.Bind(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		defer bound.Release()
		if got := generateWithFailover(t, ctx, bound); got != "healed" {
			t.Fatalf("healed reply=%q", got)
		}
		state, err = routes.Load(ctx, owner, m.ID, spec.Branch)
		if err != nil || len(state.Failures) != 0 {
			t.Fatalf("healed state=%+v err=%v", state, err)
		}
		if _, served, errs := writes.counts(); served != 1 || len(errs) != 0 {
			t.Fatalf("served writes: %d, errors %v", served, errs)
		}
	})
}
