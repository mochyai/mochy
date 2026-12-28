package app_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/model/domain"
)

// main-910e189#10: a model without declared capabilities stores no ladder
// and offers its family's, by its catalog id, with no default (unset sends
// nothing); one of no family offers none (#11).
func TestUndeclaredThinkingFollowsFamily(t *testing.T) {
	t.Parallel()
	runCompat(t, deployWith(nil, nil), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		for _, c := range []struct {
			key    string
			levels []kernel.ThinkingLevel
		}{
			{"gpt-6-luna", []kernel.ThinkingLevel{"off", "low", "medium", "high", "xhigh", "max"}},
			{"kimi-k3.1-pro", []kernel.ThinkingLevel{"low", "high", "max"}},
			{"qwen4-max", []kernel.ThinkingLevel{"off", "high"}},
		} {
			v, err := e.settings.ModelByKey(ctx, o, c.key)
			got := domain.EmbeddedModelBundle().EffectiveThinking(v.Key, v.Caps.Thinking)
			if err != nil || !v.Caps.Thinking.FollowsFamily() || !slices.Equal(got.Levels, c.levels) || got.Default != "" {
				t.Errorf("builtin %s: %+v %v", c.key, v.Caps.Thinking, err)
			}
		}
		for _, c := range []struct {
			key    string
			levels []kernel.ThinkingLevel
		}{
			{"deepseek-ai/deepseek-v4-pro", []kernel.ThinkingLevel{"off", "low", "high", "max"}},
			{"ernie-5", nil},
		} {
			v, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: c.key, Name: c.key})
			if err != nil || !v.Caps.Thinking.FollowsFamily() || !slices.Equal(domain.EmbeddedModelBundle().EffectiveThinking(c.key, v.Caps.Thinking).Levels, c.levels) {
				t.Errorf("created %s: %+v %v", c.key, v.Caps.Thinking, err)
			}
		}
	})
}

// main-910e189#20: a reset puts a default model's levels back to its
// family's and keeps a routed model of the user's as it was.
func TestResetRestoresFamilyThinking(t *testing.T) {
	t.Parallel()
	runCompat(t, deployWith(nil, nil), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		own := createChannel(t, e, o, "mine", server)
		luna, err := e.settings.ModelByKey(ctx, o, "gpt-6-luna")
		if err != nil {
			t.Fatal(err)
		}
		lunaLadder := domain.ThinkingSupport{Levels: []kernel.ThinkingLevel{"low", "max"}, Default: "low"}
		if _, err := e.catalog.UpdateModel(ctx, app.UpdateModelInput{Scope: scope, ID: luna.ID, Version: luna.Version,
			Thinking: &lunaLadder}); err != nil {
			t.Fatal(err)
		}
		mine, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "mine", Name: "mine"})
		if err != nil {
			t.Fatal(err)
		}
		mineLadder := domain.ThinkingSupport{Levels: []kernel.ThinkingLevel{"off", "high"}, Default: "off"}
		if mine, err = e.catalog.UpdateModel(ctx, app.UpdateModelInput{Scope: scope, ID: mine.ID, Version: mine.Version,
			Thinking: &mineLadder}); err != nil {
			t.Fatal(err)
		}
		bind(t, e, o, mine, own.ID, "m")
		if err := e.settings.ResetCatalog(ctx, o); err != nil {
			t.Fatal(err)
		}
		luna, _ = e.settings.ModelByKey(ctx, o, "gpt-6-luna")
		if !luna.Caps.Thinking.FollowsFamily() {
			t.Errorf("luna after reset %+v", luna.Caps.Thinking)
		}
		got, err := e.settings.ModelByKey(ctx, o, "mine")
		if err != nil || !slices.Equal(got.Caps.Thinking.Levels, mineLadder.Levels) {
			t.Errorf("mine after reset %+v %v", got.Caps.Thinking, err)
		}
	})
}

// Setting a ladder changes only the ladder stored: capabilities the model's
// key reads as from the registry are shown, never written back, so later
// registry corrections still reach the model.
func TestLadderUpdateKeepsStoredCapabilities(t *testing.T) {
	t.Parallel()
	runCompat(t, deployWith(nil, nil), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		if _, err := e.settings.ModelByKey(ctx, o, "gemini-nano-banana-3"); err != nil {
			t.Fatal(err)
		}
		// A row that declares no modalities, as rows stored before they existed.
		before, err := domain.NewCatalogModel("mdl_banana", scope, "banana", domain.Capabilities{Limits: domain.Limits{ContextWindow: 10, MaxOutput: 1}})
		if err == nil {
			err = before.SetClientKey("google/gemini-nano-banana-2.1")
		}
		repo := modelsql.NewCatalog(e.db)
		if err == nil {
			err = repo.Save(ctx, before)
		}
		if err != nil {
			t.Fatal(err)
		}
		v, err := e.settings.ModelByKey(ctx, o, "google/gemini-nano-banana-2.1")
		if err != nil {
			t.Fatal(err)
		}
		ladder := domain.ThinkingSupport{Levels: []kernel.ThinkingLevel{"low", "high"}}
		v, err = e.catalog.UpdateModel(ctx, app.UpdateModelInput{Scope: scope, ID: v.ID, Version: v.Version, Thinking: &ladder})
		if err != nil || !v.Caps.OutputsImage() || !slices.Equal(v.Caps.Thinking.Levels, ladder.Levels) {
			t.Fatalf("updated view %+v %v; want the registry's image output and the new ladder", v.Caps, err)
		}
		after, err := repo.Get(ctx, scope, v.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := before.Capabilities()
		want.Thinking = ladder
		if got := after.Capabilities(); !reflect.DeepEqual(got, want) {
			t.Fatalf("stored caps %+v; want %+v", got, want)
		}
	})
}
