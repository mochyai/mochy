package app_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
)

// Port of old internal/data/channel_positions_test.go: the owner's own
// channels with the deployment's among them.

// positionsEnv has alice's channels a, b, c, created in that order.
func positionsEnv(t *testing.T, e *compatEnv) kernel.OwnerID {
	t.Helper()
	o := newOwner()
	for _, k := range []string{"a", "b", "c"} {
		createChannel(t, e, o, k, server)
	}
	return o
}

func order(t *testing.T, e *compatEnv, o kernel.OwnerID) []string {
	t.Helper()
	got, err := e.settings.ChannelOrder(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Each id takes its index in the list.
func TestReorderPlacesChannels(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		o := positionsEnv(t, e)
		for _, ids := range [][]string{{"b", "a", "c"}, {"c", "b", "a"}, {"a", "b", "c"}} {
			if err := e.settings.ReorderChannels(t.Context(), o, ids); err != nil {
				t.Fatal(err)
			}
			if got := order(t, e, o); !slices.Equal(got, ids) {
				t.Fatalf("order = %v, want %v", got, ids)
			}
		}
		if bob := order(t, e, newOwner()); len(bob) != 0 {
			t.Fatalf("bob %v", bob)
		}
	})
}

// An unknown id and a list missing one of the owner's channels are refused
// and change nothing; the check and the write are one transaction.
func TestReorderRejectsUnknownAndIncompleteLists(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		o := positionsEnv(t, e)
		if err := e.settings.ReorderChannels(t.Context(), o, []string{"c", "a", "b"}); err != nil {
			t.Fatal(err)
		}
		for _, ids := range [][]string{{"a", "managed:other", "b", "c"}, {"a", "b", "c", "d"}, {"c", "b"}} {
			if err := e.settings.ReorderChannels(t.Context(), o, ids); !errors.Is(err, app.ErrInvalid) {
				t.Fatalf("%v: err %v", ids, err)
			}
		}
		if got := order(t, e, o); !slices.Equal(got, []string{"c", "a", "b"}) {
			t.Fatalf("order changed: %v", got)
		}
	})
}

// A channel added after the user placed the others goes after them.
func TestCreatedChannelGoesAfterPlaced(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		o := positionsEnv(t, e)
		if err := e.settings.ReorderChannels(t.Context(), o, []string{"c", "b", "a"}); err != nil {
			t.Fatal(err)
		}
		createChannel(t, e, o, "d", server)
		if got := order(t, e, o); !slices.Equal(got, []string{"c", "b", "a", "d"}) {
			t.Fatalf("order = %v", got)
		}
	})
}

// Resetting the channels forgets the owner's positions, the deployment
// channel's included (old ResetRow); other owners keep theirs.
func TestResetForgetsChannelPositions(t *testing.T) {
	t.Parallel()
	runCompat(t, defaultsCfg(), func(t *testing.T, e *compatEnv) {
		ctx := t.Context()
		alice, bob := positionsEnv(t, e), positionsEnv(t, e)
		for _, o := range []kernel.OwnerID{alice, bob} {
			if err := e.settings.ReorderChannels(ctx, o, []string{"c", "managed:aihubmix", "a", "b"}); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.settings.ResetChannels(ctx, alice); err != nil {
			t.Fatal(err)
		}
		if got := order(t, e, alice); len(got) != 0 {
			t.Fatalf("alice %v", got)
		}
		if got := order(t, e, bob); !slices.Equal(got, []string{"c", "managed:aihubmix", "a", "b"}) {
			t.Fatalf("bob %v", got)
		}
	})
}

// The global order decides resolution for a model without its own
// priority.
func TestGlobalOrderResolves(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), positionsEnv(t, e)
		m, _ := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: domain.OwnerScope(o), Key: "m", Name: "m"})
		for _, k := range []string{"a", "b", "c"} {
			ch, _ := e.settings.ChannelByKey(ctx, o, k)
			m = bind(t, e, o, m, ch.ID, "up-"+k)
		}
		if err := e.settings.ReorderChannels(ctx, o, []string{"c", "a", "b"}); err != nil {
			t.Fatal(err)
		}
		p, err := e.router.Preview(ctx, o, m.ID, "", "")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, h := range p.Hops {
			got = append(got, h.Key)
		}
		if !slices.Equal(got, []string{"c", "a", "b"}) {
			t.Fatalf("hops = %v", got)
		}
	})
}

type searchEchoChats struct{}

func (searchEchoChats) New(_ context.Context, _ domain.Format, cfg app.ModelConfig, _ http.RoundTripper) (llm.ToolCallingChatModel, error) {
	return searchEchoModel{origin: cfg.Origin, search: cfg.Search != nil}, nil
}

func (searchEchoChats) Slot(domain.Format, egress.Location) (egress.AuthSlot, http.Header) {
	return egress.AuthSlot{Header: "Authorization", Prefix: "Bearer "}, nil
}

type searchEchoModel struct {
	origin string
	search bool
}

func (m searchEchoModel) Generate(context.Context, []*llm.Message, ...llm.ModelOption) (*llm.Message, error) {
	msg := &llm.Message{
		Role:         llm.Assistant,
		Content:      m.origin,
		ResponseMeta: &llm.ResponseMeta{Usage: &llm.TokenUsage{PromptTokens: 1, CompletionTokens: 1}},
	}
	if m.search {
		msg.Extra = map[string]any{
			app.SearchFoundExtra: app.SearchFound{
				Hits: []domain.SearchHit{{Title: m.origin, URL: "https://example.test/" + m.origin}},
			},
		}
	}
	return msg, nil
}

func (searchEchoModel) Stream(context.Context, []*llm.Message, ...llm.ModelOption) (*llm.StreamReader[*llm.Message], error) {
	return nil, errors.New("not implemented")
}

func (m searchEchoModel) WithTools([]*llm.ToolInfo) (llm.ToolCallingChatModel, error) { return m, nil }

// A model's custom priority applies uniformly across Preview, Bind, and
// Search, even when a deployment channel is placed first in global order.
func TestPerModelPriorityOverridesGlobalSystemChannelForPreviewBindAndSearch(t *testing.T) {
	t.Parallel()
	cfg := deployCfg{
		system: []app.SystemChannel{{
			ID:      "sys",
			Name:    "System",
			Format:  domain.FormatGoogle,
			BaseURL: "https://sys.example",
			Key:     kernel.NewSecret("sk-sys-1234"),
			Models:  []app.SystemListing{{Model: "m", Upstream: "sys-m"}},
		}},
	}
	runCompat(t, cfg, func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)

		createSearchChannel := func(key string) app.ChannelView {
			v, err := e.channels.Create(ctx, app.CreateChannelInput{
				Scope:     scope,
				Name:      "ch " + key,
				BaseURL:   "https://" + key + ".example",
				Format:    domain.FormatGoogle,
				Location:  server,
				ClientKey: key,
				Key:       app.Key{Plain: kernel.NewSecret("sk-" + key + "-9999")},
			})
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		chA := createSearchChannel("a")
		chB := createSearchChannel("b")

		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "m", Name: "M"})
		if err != nil {
			t.Fatal(err)
		}
		m = bind(t, e, o, m, chA.ID, "up-a")
		m = bind(t, e, o, m, chB.ID, "up-b")

		// Place the deployment channel first in global order.
		if err := e.settings.ReorderChannels(ctx, o, []string{"managed:sys", "a", "b"}); err != nil {
			t.Fatal(err)
		}

		routes := modelsql.NewRoutes(e.db)
		router := app.NewRouter(routes, routes, readySender{e.machines}, searchEchoChats{},
			app.NewCredentials(e.sealer, nil, e.system, e.sealer), nil,
			app.UsageLog{Begin: e.usage, Finish: discardFinish{}}, false,
			app.WithSystem(e.system), app.WithClock(wallclock.Clock{}),
			app.WithBackoff(func(int) time.Duration { return 0 }))

		checkAll := func(step string, wantHops []string, wantOrigin string) {
			t.Helper()
			p, err := router.Preview(ctx, o, m.ID, "", "")
			if err != nil {
				t.Fatalf("%s Preview: %v", step, err)
			}
			var gotHops []string
			for _, h := range p.Hops {
				gotHops = append(gotHops, h.Key)
			}
			if !slices.Equal(gotHops, wantHops) {
				t.Fatalf("%s Preview hops = %v, want %v", step, gotHops, wantHops)
			}

			bound, err := router.Bind(ctx, app.CallSpec{
				Owner: o, Model: m.ID, Run: kernel.RunID("run-" + step), Root: kernel.RunID("run-" + step),
				Lease: kernel.LeaseRef{Key: "lease-" + step, Gen: 1},
			})
			if err != nil {
				t.Fatalf("%s Bind: %v", step, err)
			}
			defer bound.Release()
			reply, err := bound.Model.Generate(ctx, []*llm.Message{{Role: llm.User, Content: "hi"}})
			if err != nil {
				t.Fatalf("%s Bind.Generate: %v", step, err)
			}
			if reply.Content != wantOrigin {
				t.Fatalf("%s Bind origin = %q, want %q", step, reply.Content, wantOrigin)
			}

			hits, err := router.Search(ctx, app.SearchCall{
				Owner: o, Model: m.ID, Run: kernel.RunID("srun-" + step), Root: kernel.RunID("srun-" + step),
				Lease: kernel.LeaseRef{Key: "slease-" + step, Gen: 1},
			}, app.SearchQuery{Text: "query"})
			if err != nil {
				t.Fatalf("%s Search: %v", step, err)
			}
			if len(hits) != 1 || hits[0].Title != wantOrigin {
				t.Fatalf("%s Search hits = %+v, want origin %q", step, hits, wantOrigin)
			}
		}

		// 1. Priority off: global order puts managed:sys first.
		checkAll("global", []string{"managed:sys", "a", "b"}, "managed:sys/sys-m")

		// 2. Priority on: b first, managed:sys second (referenced by catalog key "m"), a third.
		enabled := true
		prioOrder := []domain.BindingRef{
			{Channel: chB.ID, Upstream: "up-b"},
			{Channel: "managed:sys", Upstream: "m"},
			{Channel: chA.ID, Upstream: "up-a"},
		}
		m, err = e.catalog.UpdateModel(ctx, app.UpdateModelInput{
			Scope:           scope,
			ID:              m.ID,
			Version:         m.Version,
			PriorityEnabled: &enabled,
			PriorityOrder:   &prioOrder,
		})
		if err != nil {
			t.Fatal(err)
		}
		checkAll("priority-on", []string{"b", "managed:sys", "a"}, string(chB.ID)+"/up-b")

		// 3. Priority off again: reverts to global order (managed:sys first).
		disabled := false
		m, err = e.catalog.UpdateModel(ctx, app.UpdateModelInput{
			Scope:           scope,
			ID:              m.ID,
			Version:         m.Version,
			PriorityEnabled: &disabled,
		})
		if err != nil {
			t.Fatal(err)
		}
		checkAll("priority-off", []string{"managed:sys", "a", "b"}, "managed:sys/sys-m")
	})
}
