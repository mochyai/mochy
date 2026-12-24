package app_test

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// An unlinked id serves neither its deleted model nor another model whose
// id matches the upstream. Linked bindings still route normally.
func TestUnlinkedBindingsDoNotRoute(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		ch, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: "p", BaseURL: "https://p.example",
			Format: domain.FormatOpenAI, Location: server, Key: app.Key{Plain: kernel.NewSecret("sk-p-1234")},
			Formats: []domain.Format{domain.FormatOpenAI, domain.FormatAnthropic}})
		if err != nil {
			t.Fatal(err)
		}
		models := map[string]app.ModelView{}
		for _, key := range []string{"gone", "same-id", "kept"} {
			if models[key], err = e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: key, Name: key}); err != nil {
				t.Fatal(err)
			}
		}
		anthropic, _ := domain.NewFormatSet([]domain.Format{domain.FormatAnthropic})
		for key, up := range map[string]string{"gone": "gone", "kept": "kept-api"} {
			m := models[key]
			if models[key], err = e.catalog.BindUpstream(ctx, scope, m.ID, m.Version,
				domain.ModelBinding{Channel: ch.ID, Upstream: up, Formats: anthropic}); err != nil {
				t.Fatal(err)
			}
		}
		if ch, err = e.channels.AddUnlinked(ctx, scope, ch.ID, ch.Version, domain.UnlinkedBinding{Upstream: "same-id"}); err != nil {
			t.Fatal(err)
		}
		gone := models["gone"]
		if err := e.catalog.Delete(ctx, scope, gone.ID, gone.Version); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"gone", "same-id"} {
			if _, err := e.router.Preview(ctx, o, models[key].ID, "", ""); err == nil {
				t.Errorf("%s resolved through an unlinked id", key)
			}
		}
		if p, err := e.router.Preview(ctx, o, models["kept"].ID, "", ""); err != nil || len(p.Hops) != 1 || p.Hops[0].Upstream != "kept-api" {
			t.Fatalf("kept preview %+v %v", p, err)
		}
	})
}

// Binding formats must be a subset of the channel's supported formats across
// linked and unlinked writes, including after the channel narrows its formats.
func TestBindingFormatSubsetEnforced(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		ch, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: "p", BaseURL: "https://p.example",
			Format: domain.FormatOpenAI, Location: server, Key: app.Key{Plain: kernel.NewSecret("sk-p-1234")},
			Formats: []domain.Format{domain.FormatOpenAI, domain.FormatAnthropic}})
		if err != nil {
			t.Fatal(err)
		}
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "m", Name: "m"})
		if err != nil {
			t.Fatal(err)
		}
		google, _ := domain.NewFormatSet([]domain.Format{domain.FormatGoogle})
		if _, err := e.catalog.BindUpstream(ctx, scope, m.ID, m.Version,
			domain.ModelBinding{Channel: ch.ID, Upstream: "m", Formats: google}); !errors.Is(err, domain.ErrBindingFormatsNotSubset) {
			t.Fatalf("BindUpstream non-subset = %v, want ErrBindingFormatsNotSubset", err)
		}
		if _, err := e.channels.AddUnlinked(ctx, scope, ch.ID, ch.Version,
			domain.UnlinkedBinding{Upstream: "u", Formats: google}); !errors.Is(err, domain.ErrBindingFormatsNotSubset) {
			t.Fatalf("AddUnlinked non-subset = %v, want ErrBindingFormatsNotSubset", err)
		}

		openai, _ := domain.NewFormatSet([]domain.Format{domain.FormatOpenAI})
		if m, err = e.catalog.BindUpstream(ctx, scope, m.ID, m.Version,
			domain.ModelBinding{Channel: ch.ID, Upstream: "m", Formats: openai}); err != nil {
			t.Fatal(err)
		}
		if ch, err = e.channels.AddUnlinked(ctx, scope, ch.ID, ch.Version,
			domain.UnlinkedBinding{Upstream: "u", Formats: openai}); err != nil {
			t.Fatal(err)
		}

		// Narrow channel to [openai]; setting [anthropic] on linked or unlinked must fail.
		if ch, err = e.channels.Update(ctx, app.UpdateChannelInput{Scope: scope, ID: ch.ID, Version: ch.Version,
			Formats: []domain.Format{domain.FormatOpenAI}}); err != nil {
			t.Fatal(err)
		}
		m, _ = e.settings.ModelByKey(ctx, o, "m")
		if _, err := e.catalog.SetBindingFormats(ctx, scope, m.ID, m.Version,
			domain.BindingRef{Channel: ch.ID, Upstream: "m"}, []domain.Format{domain.FormatAnthropic}); !errors.Is(err, domain.ErrBindingFormatsNotSubset) {
			t.Fatalf("SetBindingFormats after narrow = %v, want ErrBindingFormatsNotSubset", err)
		}
		anthropic, _ := domain.NewFormatSet([]domain.Format{domain.FormatAnthropic})
		if _, err := e.channels.SetUnlinkedFormats(ctx, scope, ch.ID, ch.Version,
			"u", anthropic); !errors.Is(err, domain.ErrBindingFormatsNotSubset) {
			t.Fatalf("SetUnlinkedFormats after narrow = %v, want ErrBindingFormatsNotSubset", err)
		}
	})
}
