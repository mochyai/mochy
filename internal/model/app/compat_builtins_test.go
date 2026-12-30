package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/app/control"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
)

// deployWith is defaultsCfg's deployment channel, as "deploy", with the
// providers and catalog the old merge gives for configured.
func deployWith(providers []app.DefaultProvider, catalog []app.DefaultModel) deployCfg {
	cfg := defaultsCfg()
	cfg.system[0].ID, cfg.system[0].Name = "deploy", "Deploy"
	cfg.defaults.Providers = control.DefaultProviders(providers)
	cfg.defaults.Catalog = append(control.DefaultCatalog(catalog), cfg.defaults.Catalog...)
	return cfg
}

type providerRow struct {
	key, name, url  string
	formats         []domain.Format
	enabled, hasKey bool
}

func providerRows(t *testing.T, e *compatEnv, o kernel.OwnerID, keys []string) []providerRow {
	t.Helper()
	var out []providerRow
	for _, k := range keys {
		v, err := e.settings.ChannelByKey(t.Context(), o, k)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		out = append(out, providerRow{v.Key, v.Name, v.BaseURL, v.Formats, v.State == domain.StateEnabled, v.HasKey})
	}
	return out
}

// Port of TestDefaultProviders (main #161): with none configured an owner
// starts with no channels of their own, the deployment's being no copy of
// theirs, and a reset leaves none; a created one is the owner's first.
func TestBuiltinProviders(t *testing.T) {
	t.Parallel()
	if got := control.DefaultProviders(nil); len(got) != 0 {
		t.Fatalf("unconfigured defaults = %+v, want none", got)
	}
	runCompat(t, deployWith(nil, nil), func(t *testing.T, e *compatEnv) {
		o := newOwner()
		for _, step := range []string{"first read", "after reset"} {
			if got := order(t, e, o); len(got) != 0 || count(t, e.db, "model_channels", o) != 0 {
				t.Fatalf("%s: order %v", step, got)
			}
			if err := e.settings.ResetChannels(t.Context(), o); err != nil {
				t.Fatal(err)
			}
		}
		createChannel(t, e, o, "mine", server)
		if got := order(t, e, o); !slices.Equal(got, []string{"mine"}) {
			t.Fatalf("after create: %v", got)
		}
	})
}

// Configured providers seed every owner, in their order, each disabled
// and without a key; one with a deployment channel's configuration id is
// an ordinary provider, the channel's id being managed:deploy (old
// provider ids).
func TestConfiguredProviders(t *testing.T) {
	t.Parallel()
	conf := []app.DefaultProvider{
		{ID: "zeta", Name: "Zeta", BaseURL: "https://zeta.example/v1", Formats: []domain.Format{domain.FormatAnthropic}},
		{ID: "deploy", Name: "Clash", BaseURL: "https://clash.example/v1", Formats: []domain.Format{domain.FormatOpenAI}},
		{ID: "alpha", Name: "Alpha", BaseURL: "https://alpha.example/v1", Formats: []domain.Format{domain.FormatNewAPI}},
	}
	runCompat(t, deployWith(conf, nil), func(t *testing.T, e *compatEnv) {
		o := newOwner()
		if got := order(t, e, o); !slices.Equal(got, []string{"zeta", "deploy", "alpha"}) {
			t.Fatalf("order %v", got)
		}
		want := []providerRow{
			{"zeta", "Zeta", "https://zeta.example/v1", []domain.Format{"anthropic"}, false, false},
			{"deploy", "Clash", "https://clash.example/v1", []domain.Format{"openai"}, false, false},
			{"alpha", "Alpha", "https://alpha.example/v1", []domain.Format{"newapi"}, false, false},
		}
		if rows := providerRows(t, e, o, []string{"zeta", "deploy", "alpha"}); !equalRows(rows, want) {
			t.Fatalf("providers %+v", rows)
		}
	})
}

// Without configured models the built-in catalog, with its descriptions,
// is the default; configured models replace it and keep theirs.
func TestDefaultCatalogDescriptions(t *testing.T) {
	t.Parallel()
	builtin := control.DefaultCatalog(nil)
	cases := []struct {
		name       string
		conf       []app.DefaultModel
		first, see string
		n          int
	}{
		{"builtin", nil, builtin[0].ID, builtin[0].Description, len(builtin) + 2},
		{"configured", []app.DefaultModel{{ID: "own", Name: "Own", Description: "mine"}}, "own", "mine", 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runCompat(t, deployWith(nil, c.conf), func(t *testing.T, e *compatEnv) {
				o := newOwner()
				keys := listKeys(t, e, o)
				if len(keys) != c.n || keys[0] != c.first {
					t.Fatalf("catalog %v", keys)
				}
				for _, step := range []string{"first read", "after reset"} {
					v, err := e.settings.ModelByKey(t.Context(), o, c.first)
					if err != nil || v.Description != c.see {
						t.Fatalf("%s: %q %v", step, v.Description, err)
					}
					if err := e.settings.ResetCatalog(t.Context(), o); err != nil {
						t.Fatal(err)
					}
				}
			})
		})
	}
}

func equalRows(a, b []providerRow) bool {
	return slices.EqualFunc(a, b, func(x, y providerRow) bool {
		return x.key == y.key && x.name == y.name && x.url == y.url && slices.Equal(x.formats, y.formats) &&
			x.enabled == y.enabled && x.hasKey == y.hasKey
	})
}

// Presets are the deployment's catalog in order, else the built-in one;
// an owner's own model is not among them (old TestModelHandlerPresets).
func TestPresets(t *testing.T) {
	t.Parallel()
	builtin := control.DefaultCatalog(nil)
	own := []app.DefaultModel{{ID: "z-model", Name: "Z"}, {ID: "gpt-6-luna", Name: "Luna"}}
	cases := []struct {
		name string
		cfg  app.DeploymentDefaults
		want []app.DefaultModel
	}{
		{"builtin", app.DeploymentDefaults{Catalog: builtin}, builtin},
		{"configured", app.DeploymentDefaults{Catalog: own}, own},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runCompat(t, deployCfg{defaults: c.cfg}, func(t *testing.T, e *compatEnv) {
				o := newOwner()
				if _, err := e.catalog.CreateModel(t.Context(), app.CreateModelInput{Scope: domain.OwnerScope(o), Key: "mine", Name: "Mine"}); err != nil {
					t.Fatal(err)
				}
				got := e.catalog.Presets()
				if !slices.EqualFunc(got, c.want, func(a, b app.DefaultModel) bool {
					return a.ID == b.ID && a.Name == b.Name && a.Description == b.Description && a.ContextWindow == b.ContextWindow
				}) {
					t.Fatalf("presets %v, want %v", got, c.want)
				}
			})
		})
	}
	without := app.NewCatalog(nil, nil, nil)
	if got := without.Presets(); len(got) != len(builtin) || got[0].ID != builtin[0].ID {
		t.Fatalf("presets without defaults: %v", got)
	}
}

func TestBuiltinModelPresets(t *testing.T) {
	t.Parallel()
	store := domain.NewBundleStore()
	if err := store.Apply([]byte(`{
		"version": 1,
		"catalog": [
			{"id": "txt-one", "name": "Text One", "description": "text model", "context_window": 200000, "sweet_spot": 120000},
			{"id": "img-one", "name": "Image One", "description": "image model", "context_window": 0}
		],
		"image_specs": {
			"img-one": {"modalities": {"in": ["text"], "out": ["image"]}, "supports_tools": false, "max_n": 1}
		}
	}`)); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	presets := app.NewCatalog(nil, nil, nil, app.WithBundleStore(store)).Presets()
	if len(presets) != 2 {
		t.Fatalf("presets = %+v, want 2 entries", presets)
	}
	txt, img := presets[0], presets[1]
	if txt.ID != "txt-one" || txt.Name != "Text One" || txt.Description != "text model" ||
		txt.ContextWindow != 200_000 || txt.SweetSpot != 120_000 || txt.Caps.OutputsImage() || !txt.Caps.ToolsSupported() {
		t.Errorf("text preset = %+v", txt)
	}
	if img.ID != "img-one" || img.Name != "Image One" || img.Description != "image model" ||
		img.ContextWindow != 0 || img.SweetSpot != 0 || !img.Caps.IsPureImage() || img.Caps.ToolsSupported() {
		t.Errorf("image preset = %+v", img)
	}
}

type fakeRefresher struct {
	fn func(ctx context.Context)
}

func (f fakeRefresher) Refresh(ctx context.Context) { f.fn(ctx) }

func TestDynamicBuiltinRefreshOnReset(t *testing.T) {
	t.Parallel()
	bundles := domain.NewBundleStore()
	refreshed := false
	dep := app.NewDeployment("", nil, nil, []app.SystemChannel{{
		ID: "c", Name: "C", BaseURL: "https://example.com", Format: domain.FormatOpenAI,
		Models: []app.SystemListing{{Model: "chan-only"}},
	}})
	ref := fakeRefresher{fn: func(context.Context) {
		refreshed = true
		if err := bundles.Apply([]byte(`{
			"version": 1,
			"catalog": [{"id": "fresh-model", "name": "Fresh Model", "description": "Live", "context_window": 256000}]
		}`)); err != nil {
			t.Errorf("bundles.Apply: %v", err)
		}
	}}
	runCompat(t, deployCfg{defaults: dep.Defaults, system: dep.Channels}, func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		defs := app.NewDefaults(dep.Defaults, modelsql.NewSettings(e.db), app.WithBundleStore(bundles))
		cat := app.NewCatalog(modelsql.NewCatalog(e.db), modelsql.NewChannels(e.db), modelsql.NewRoutes(e.db),
			app.WithDefaults(defs), app.WithBundleStore(bundles))
		settings := app.NewSettings(modelsql.NewSettings(e.db), app.WithDefaults(defs), app.WithBundleRefresher(ref), app.WithBundleStore(bundles))
		if err := settings.ResetCatalog(ctx, o); err != nil {
			t.Fatalf("ResetCatalog: %v", err)
		}
		if !refreshed {
			t.Fatal("ResetCatalog did not invoke BundleRefresher")
		}
		got, err := cat.List(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].Key != "fresh-model" || got[1].Key != "chan-only" {
			t.Fatalf("catalog after dynamic reset = %+v", got)
		}
		presets := cat.Presets()
		if len(presets) != 2 || presets[0].ID != "fresh-model" || presets[1].ID != "chan-only" {
			t.Fatalf("presets after dynamic reset = %+v", presets)
		}
	})
}

// A deployment with no catalog or providers configured starts every owner
// on the built-in catalog and no providers; a model only a deployment
// channel serves joins the catalog under its id as an official model,
// once however many listings name it, while a model the catalog has stays
// the user's.
func TestNewDeployment(t *testing.T) {
	t.Parallel()
	builtin := control.DefaultCatalog(nil)
	existing := builtin[0].ID
	ch := app.SystemChannel{ID: "c", Models: []app.SystemListing{{Model: existing}, {Model: "only-here"},
		{Model: "only-here", Upstream: "up-2"}}}
	d := app.NewDeployment(existing, nil, nil, []app.SystemChannel{ch})
	if d.Defaults.DefaultModel != existing || len(d.Defaults.Providers) != 0 || len(d.Channels) != 1 {
		t.Fatalf("deployment %+v", d)
	}
	if got := d.Defaults.EffectiveCatalog(domain.EmbeddedModelBundle()); len(got) != len(builtin)+1 || got[len(got)-1].ID != "only-here" || got[len(got)-1].Name != "only-here" {
		t.Fatalf("catalog %+v", got)
	}
	if !slices.Equal(d.OfficialModels, []string{"only-here"}) {
		t.Fatalf("official %v", d.OfficialModels)
	}
	own := app.NewDeployment("", []app.DefaultModel{{ID: "a", Name: "A"}},
		[]app.DefaultProvider{{ID: "p"}}, []app.SystemChannel{{ID: "c", Models: []app.SystemListing{{Model: "a"}}}})
	if len(own.Defaults.Catalog) != 1 || own.OfficialModels != nil || len(own.Defaults.Providers) != 1 {
		t.Fatalf("configured deployment %+v", own)
	}
}

// A configured provider format may use the old frontend's name of the
// responses format; every other name is the stored one, and an unknown
// one is refused.
func TestParseConfigFormat(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]domain.Format{"openai-response": domain.FormatOpenAIResponses,
		"openairesponses": domain.FormatOpenAIResponses, "openrouter": domain.FormatOpenRouter} {
		if got, err := app.ParseConfigFormat(in); err != nil || got != want {
			t.Errorf("ParseConfigFormat(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := app.ParseConfigFormat("soap"); !errors.Is(err, domain.ErrInvalidFormat) {
		t.Errorf("unknown format: %v", err)
	}
}
