package app_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func count(t *testing.T, db store.DB, table string, owner kernel.OwnerID) int64 {
	t.Helper()
	var n int64
	err := db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)

		return q.QueryRow(`SELECT count(*) FROM `+table+` WHERE owner = ?`, string(owner)).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func listKeys(t *testing.T, e *compatEnv, o kernel.OwnerID) []string {
	t.Helper()
	es, err := e.catalog.List(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, m := range es {
		out = append(out, m.Key)
	}
	return out
}

// The defaults are materialised once per owner, under 20 concurrent first
// reads of the catalog and the channels. The deployment's channel is not
// among them: no owner has a row of it, and the default models it serves
// carry no binding to it.
func TestLazyDefaultsOnce(t *testing.T) {
	t.Parallel()
	runCompat(t, defaultsCfg(), func(t *testing.T, e *compatEnv) {
		o := newOwner()
		var wg sync.WaitGroup
		errs := make(chan error, 20)
		for i := range 20 {
			wg.Go(func() {
				var err error
				if i%2 == 0 {
					_, err = e.catalog.List(t.Context(), o)
				} else {
					_, err = e.channels.List(t.Context(), domain.OwnerScope(o))
				}
				errs <- err
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		if c, m := count(t, e.db, "model_channels", o), count(t, e.db, "model_catalog", o); c != 0 || m != 2 {
			t.Fatalf("materialised %d channels and %d models, want 0 and 2", c, m)
		}
		if got := listKeys(t, e, o); !slices.Equal(got, []string{"gpt-4", "claude/sonnet"}) {
			t.Fatalf("catalog = %v", got)
		}
		if _, err := e.settings.ChannelByKey(t.Context(), o, "managed:aihubmix"); !errors.Is(err, app.ErrNotFound) {
			t.Fatalf("the deployment channel is an owner's row: %v", err)
		}
		mv, err := e.settings.ModelByKey(t.Context(), o, "claude/sonnet")
		if err != nil || len(mv.Bindings) != 0 {
			t.Fatalf("default model %+v %v", mv, err)
		}
		es, err := e.catalog.List(t.Context(), o)
		if err != nil || len(es) != 2 || !es[0].Available || !es[1].Available {
			t.Fatalf("listing %+v %v: a model the deployment serves is available", es, err)
		}
	})
}

// An empty model resolves to the deployment default model, which the
// deployment channel serves under its upstream id.
func TestDeploymentDefaultModel(t *testing.T) {
	t.Parallel()
	runCompat(t, defaultsCfg(), func(t *testing.T, e *compatEnv) {
		o := newOwner()
		p, err := e.router.Preview(t.Context(), o, "", "", "")
		if err != nil || len(p.Hops) != 1 || p.Hops[0].Upstream != "gpt-4" || p.Hops[0].Name != "AiHubMix" ||
			p.Hops[0].Key != "managed:aihubmix" {
			t.Fatalf("preview of empty model = %+v %v", p, err)
		}
		sonnet, _ := e.settings.ModelByKey(t.Context(), o, "claude/sonnet")
		if p, err := e.router.Preview(t.Context(), o, sonnet.ID, "", ""); err != nil || len(p.Hops) != 1 || p.Hops[0].Upstream != "claude-sonnet" {
			t.Fatalf("preview of a listed model = %+v %v", p, err)
		}
		gpt, _ := e.settings.ModelByKey(t.Context(), o, "gpt-4")
		if err := e.catalog.Delete(t.Context(), domain.OwnerScope(o), gpt.ID, gpt.Version); err != nil {
			t.Fatal(err)
		}
		if _, err := e.router.Preview(t.Context(), o, "", "", ""); !errors.Is(err, app.ErrNotFound) {
			t.Fatalf("deleted default model: %v", err)
		}
	})
}

// Model row 73: user A's reset and edits do not change user B's defaults.
func TestDefaultsArePerOwner(t *testing.T) {
	t.Parallel()
	cfg := defaultsCfg()
	cfg.defaults.Providers = []app.DefaultProvider{{ID: "aihubmix", Name: "AiHubMix", BaseURL: "https://aihubmix.example/v1",
		Formats: []domain.Format{domain.FormatOpenAI}}}
	runCompat(t, cfg, func(t *testing.T, e *compatEnv) {
		ctx := t.Context()
		a, b := newOwner(), newOwner()
		if err := e.settings.ResetChannels(ctx, a); err != nil {
			t.Fatal(err)
		}
		ch, _ := e.settings.ChannelByKey(ctx, a, "aihubmix")
		name := "mine"
		if _, err := e.channels.Update(ctx, app.UpdateChannelInput{Scope: domain.OwnerScope(a), ID: ch.ID,
			Version: ch.Version, Name: &name}); err != nil {
			t.Fatal(err)
		}
		if err := e.settings.ResetChannels(ctx, b); err != nil {
			t.Fatal(err)
		}
		got, err := e.settings.ChannelByKey(ctx, b, "aihubmix")
		if err != nil || got.Name != "AiHubMix" || got.ID == ch.ID {
			t.Fatalf("bob's default channel %+v %v", got, err)
		}
		if again, _ := e.settings.ChannelByKey(ctx, a, "aihubmix"); again.Name != "mine" {
			t.Fatalf("alice's channel changed: %+v", again)
		}
	})
}
