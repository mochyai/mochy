package domain

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

func TestModelBundleApplyAndValidation(t *testing.T) {
	t.Parallel()
	store := NewBundleStore()
	origCount := len(store.Current().BuiltinModels())
	if origCount == 0 {
		t.Fatal("embedded model bundle is empty")
	}

	// Invalid bundles are rejected and leave the store's active bundle unchanged.
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"bad json", `{`},
		{"bad version", `{"version":2,"catalog":[{"id":"a","name":"A"}]}`},
		{"empty catalog", `{"version":1,"catalog":[]}`},
		{"duplicate id", `{"version":1,"catalog":[{"id":"a","name":"A"},{"id":"a","name":"A2"}]}`},
		{"negative window", `{"version":1,"catalog":[{"id":"a","name":"A","context_window":-1}]}`},
		{"negative sweet_spot", `{"version":1,"catalog":[{"id":"a","name":"A","context_window":100000,"sweet_spot":-1}]}`},
		{"sweet_spot exceeds window", `{"version":1,"catalog":[{"id":"a","name":"A","context_window":100000,"sweet_spot":150000}]}`},
		{"bad regex", `{"version":1,"catalog":[{"id":"a","name":"A"}],"thinking_families":[{"name":"x","pattern":"[","official":["low"]}]}`},
		{"bad thinking level", `{"version":1,"catalog":[{"id":"a","name":"A"}],"thinking_families":[{"name":"x","pattern":"a","official":["bogus"]}]}`},
		{"bad image spec", `{"version":1,"catalog":[{"id":"a","name":"A"}],"image_specs":{"a":{"modalities":{"out":["image"]},"resolutions":["99K"]}}}`},
		{"instruction empty name", `{"version":1,"catalog":[{"id":"a","name":"A"}],"instruction_templates":[{"name":"","pattern":".","template":"x"}]}`},
		{"instruction empty pattern", `{"version":1,"catalog":[{"id":"a","name":"A"}],"instruction_templates":[{"name":"d","pattern":"","template":"x"}]}`},
		{"instruction empty template", `{"version":1,"catalog":[{"id":"a","name":"A"}],"instruction_templates":[{"name":"d","pattern":".","template":"  "}]}`},
		{"instruction bad regex", `{"version":1,"catalog":[{"id":"a","name":"A"}],"instruction_templates":[{"name":"d","pattern":"[","template":"x"}]}`},
	} {
		if err := store.Apply([]byte(tc.raw)); err == nil {
			t.Errorf("%s: want error, got nil", tc.name)
		}
		if len(store.Current().BuiltinModels()) != origCount {
			t.Fatalf("%s: active bundle mutated on error", tc.name)
		}
	}

	// Valid bundle atomically swaps catalog, thinking families, and image specs
	// without affecting the embedded bundle or any other BundleStore instance.
	other := NewBundleStore()
	next := `{
		"version": 1,
		"catalog": [
			{"id": "nova-1", "name": "Nova 1", "description": "Next gen", "context_window": 200000},
			{"id": "nova-img", "name": "Nova Img", "description": "Image model", "context_window": 0}
		],
		"thinking_families": [
			{"name": "nova", "pattern": "^nova-", "official": ["low", "high"]}
		],
		"image_specs": {
			"nova-img": {
				"modalities": {"in": ["text"], "out": ["image"]},
				"supports_tools": false,
				"aspect_ratios": ["1:1", "16:9"],
				"resolutions": ["1K", "2K"],
				"max_n": 2,
				"max_input_images": 0
			}
		}
	}`
	if err := store.Apply([]byte(next)); err != nil {
		t.Fatalf("Apply valid: %v", err)
	}

	cur := store.Current()
	models := cur.BuiltinModels()
	if len(models) != 2 || models[0].ID != "nova-1" || models[0].ContextWindow != 200000 {
		t.Fatalf("BuiltinModels() = %+v", models)
	}
	f, ok := cur.FamilyOf("nova-1")
	if !ok || f.Name != "nova" || !slices.Equal(f.Official(), []kernel.ThinkingLevel{kernel.ThinkingLow, kernel.ThinkingHigh}) {
		t.Fatalf("FamilyOf(nova-1) = %+v %v", f, ok)
	}
	eff := cur.EffectiveCapabilities("nova-img", Capabilities{})
	if !eff.IsPureImage() || eff.Image == nil || eff.Image.MaxN != 2 || eff.ToolsSupported() {
		t.Fatalf("EffectiveCapabilities(nova-img) = %+v", eff)
	}

	// Independent store and EmbeddedModelBundle remain untouched.
	if len(other.Current().BuiltinModels()) != origCount || len(EmbeddedModelBundle().BuiltinModels()) != origCount {
		t.Fatalf("updating one BundleStore affected another store or embedded bundle")
	}

	// A nil *BundleStore and zero ModelBundle safely read the embedded bundle.
	var nilStore *BundleStore
	if len(nilStore.Current().BuiltinModels()) != origCount {
		t.Fatalf("nil BundleStore did not fall back to embedded bundle")
	}
	var zeroBundle ModelBundle
	if len(zeroBundle.BuiltinModels()) != origCount {
		t.Fatalf("zero ModelBundle did not fall back to embedded bundle")
	}

	// Post-refresh invalid payloads must preserve the previously applied bundle
	// rather than reverting to the embedded bundle or partially mutating state.
	for _, bad := range []string{`{`, `{"version":1,"catalog":[]}`, `{"version":2,"catalog":[{"id":"x","name":"X"}]}`} {
		if err := store.Apply([]byte(bad)); err == nil {
			t.Fatalf("post-refresh Apply(%s) = nil, want error", bad)
		}
		cur := store.Current()
		if ms := cur.BuiltinModels(); len(ms) != 2 || ms[0].ID != "nova-1" || ms[1].ID != "nova-img" {
			t.Fatalf("post-refresh invalid Apply clobbered catalog: %+v", ms)
		}
		if f, ok := cur.FamilyOf("nova-1"); !ok || f.Name != "nova" {
			t.Fatalf("post-refresh invalid Apply clobbered family: %+v %v", f, ok)
		}
	}
}

func TestBundleStoreConcurrentIsolation(t *testing.T) {
	t.Parallel()
	s1 := NewBundleStore()
	s2 := NewBundleStore()
	p1 := []byte(`{"version":1,"catalog":[{"id":"stack-one","name":"Stack One","context_window":100000}]}`)
	p2 := []byte(`{"version":1,"catalog":[{"id":"stack-two","name":"Stack Two","context_window":200000}]}`)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				if err := s1.Apply(p1); err != nil {
					t.Errorf("s1.Apply: %v", err)
				}
				if got := s1.Current().BuiltinModels(); len(got) != 1 || got[0].ID != "stack-one" {
					t.Errorf("s1 got %+v", got)
				}
			}
		})
		wg.Go(func() {
			for range 20 {
				if err := s2.Apply(p2); err != nil {
					t.Errorf("s2.Apply: %v", err)
				}
				if got := s2.Current().BuiltinModels(); len(got) != 1 || got[0].ID != "stack-two" {
					t.Errorf("s2 got %+v", got)
				}
			}
		})
	}
	wg.Wait()
}

func TestBundleStoreAlternatingSnapshotConsistency(t *testing.T) {
	t.Parallel()
	store := NewBundleStore()
	bundleA := []byte(`{
		"version": 1,
		"catalog": [{"id": "alpha-1", "name": "Alpha", "context_window": 100000}],
		"thinking_families": [{"name": "alpha", "pattern": "^alpha-", "official": ["low"]}],
		"image_specs": {"alpha-1": {"modalities": {"in": ["text"], "out": ["image"]}, "max_n": 1}}
	}`)
	bundleB := []byte(`{
		"version": 1,
		"catalog": [{"id": "beta-1", "name": "Beta", "context_window": 200000}],
		"thinking_families": [{"name": "beta", "pattern": "^beta-", "official": ["high"]}],
		"image_specs": {"beta-1": {"modalities": {"in": ["text"], "out": ["image"]}, "max_n": 4}}
	}`)
	if err := store.Apply(bundleA); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 80 {
			p := bundleA
			if i%2 == 1 {
				p = bundleB
			}
			if err := store.Apply(p); err != nil {
				t.Errorf("Apply(%d): %v", i, err)
			}
		}
	})
	for range 4 {
		wg.Go(func() {
			for range 100 {
				snap := store.Current()
				ms := snap.BuiltinModels()
				if len(ms) != 1 {
					t.Errorf("unexpected catalog len %d", len(ms))
					return
				}
				switch ms[0].ID {
				case "alpha-1":
					f, ok := snap.FamilyOf("alpha-1")
					eff := snap.EffectiveCapabilities("alpha-1", Capabilities{})
					if !ok || f.Name != "alpha" || eff.Image == nil || eff.Image.MaxN != 1 {
						t.Errorf("mixed snapshot for alpha-1: family=%+v ok=%v eff=%+v", f, ok, eff)
						return
					}
				case "beta-1":
					f, ok := snap.FamilyOf("beta-1")
					eff := snap.EffectiveCapabilities("beta-1", Capabilities{})
					if !ok || f.Name != "beta" || eff.Image == nil || eff.Image.MaxN != 4 {
						t.Errorf("mixed snapshot for beta-1: family=%+v ok=%v eff=%+v", f, ok, eff)
						return
					}
				default:
					t.Errorf("unexpected model id %q", ms[0].ID)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestEmbeddedSweetSpotsAndInstructionTemplates(t *testing.T) {
	t.Parallel()
	b := EmbeddedModelBundle()
	builtins := b.BuiltinModels()
	if len(builtins) == 0 {
		t.Fatal("embedded bundle has no builtin models")
	}
	if _, ok := b.BuiltinModelByID("does-not-exist"); ok {
		t.Fatalf("BuiltinModelByID(unknown) = true, want false")
	}

	seen := make(map[string]bool, len(builtins))
	var sawText, sawPure, sawMulti int
	var sawGPT6, sawHaiku, sawClaudeFlagship, sawGeminiText int
	imageVendors := map[string]bool{
		"gemini-nano-banana-": false,
		"gpt-image-":          false,
		"minimax-":            false,
		"glm-image":           false,
		"doubao-seedream-":    false,
		"qwen-image-":         false,
	}
	var specializedID string
	for _, m := range builtins {
		if m.ID == "" || m.Name == "" || m.Description == "" {
			t.Errorf("builtin %+v has empty metadata", m)
		}
		if seen[m.ID] {
			t.Errorf("duplicate builtin id %q", m.ID)
		}
		seen[m.ID] = true
		got, ok := b.BuiltinModelByID(m.ID)
		if !ok || got != m {
			t.Errorf("BuiltinModelByID(%s) = %+v, %v; want %+v", m.ID, got, ok, m)
		}
		eff := b.EffectiveCapabilities(m.ID, Capabilities{Limits: Limits{ContextWindow: m.ContextWindow}})
		if eff.OutputsImage() {
			for prefix := range imageVendors {
				if strings.HasPrefix(m.ID, prefix) {
					imageVendors[prefix] = true
				}
			}
			if eff.IsPureImage() {
				sawPure++
				if m.SweetSpot != 0 {
					t.Errorf("pure-image builtin %s has non-zero sweet_spot %d", m.ID, m.SweetSpot)
				}
				continue
			}
			sawMulti++
		} else {
			sawText++
		}
		if m.ContextWindow > 0 {
			full := FullCompactionThreshold(m.ContextWindow, 0)
			if m.SweetSpot <= 0 || m.SweetSpot > full {
				t.Errorf("builtin %s sweet_spot %d out of range (0, %d]", m.ID, m.SweetSpot, full)
			}
		}
		// Independent family-level pricing-cliff and window invariants (version-agnostic).
		switch {
		case !eff.OutputsImage() && strings.HasPrefix(m.ID, "gpt-6"):
			sawGPT6++
			if m.ContextWindow != 1_050_000 || m.SweetSpot != 272_000 {
				t.Errorf("gpt-6 family %s = (window=%d, sweet=%d), want (1050000, 272000)", m.ID, m.ContextWindow, m.SweetSpot)
			}
		case strings.HasPrefix(m.ID, "claude-haiku-"):
			sawHaiku++
			if m.ContextWindow != 1_000_000 || m.SweetSpot != 96_000 {
				t.Errorf("claude-haiku family %s = (window=%d, sweet=%d), want (1000000, 96000)", m.ID, m.ContextWindow, m.SweetSpot)
			}
		case strings.HasPrefix(m.ID, "claude-opus-"), strings.HasPrefix(m.ID, "claude-sonnet-"), strings.HasPrefix(m.ID, "claude-fable-"):
			sawClaudeFlagship++
			if m.ContextWindow != 1_000_000 || m.SweetSpot != 400_000 {
				t.Errorf("claude flagship family %s = (window=%d, sweet=%d), want (1000000, 400000)", m.ID, m.ContextWindow, m.SweetSpot)
			}
		case !eff.OutputsImage() && strings.HasPrefix(m.ID, "gemini-"):
			sawGeminiText++
			if m.ContextWindow != 1_048_576 || m.SweetSpot != 512_000 {
				t.Errorf("gemini text family %s = (window=%d, sweet=%d), want (1048576, 512000)", m.ID, m.ContextWindow, m.SweetSpot)
			}
		}
		if specializedID == "" {
			if _, isDef := b.OfficialInstructionsTemplateFor(m.ID, ""); !isDef {
				specializedID = m.ID
			}
		}
	}
	if sawText == 0 || sawPure < 7 || sawMulti < 1 {
		t.Fatalf("embedded catalog counts text=%d pure_image=%d multimodal_image=%d, want text>0 pure>=7 multimodal>=1", sawText, sawPure, sawMulti)
	}
	for prefix, found := range imageVendors {
		if !found {
			t.Errorf("embedded catalog missing built-in image vendor prefix %q", prefix)
		}
	}
	if sawGPT6 == 0 || sawHaiku == 0 || sawClaudeFlagship == 0 || sawGeminiText == 0 {
		t.Fatalf("missing expected model families: gpt6=%d haiku=%d claude=%d gemini=%d", sawGPT6, sawHaiku, sawClaudeFlagship, sawGeminiText)
	}
	if specializedID == "" {
		t.Fatal("expected at least one builtin model with a specialized instruction template")
	}

	specTpl, specDef := b.OfficialInstructionsTemplateFor(specializedID, "")
	refTpl, refDef := b.OfficialInstructionsTemplateFor("my-custom-alias", specializedID)
	fallbackTpl, fallbackDef := b.OfficialInstructionsTemplateFor("my-custom-alias", "")
	if specTpl == "" || fallbackTpl == "" {
		t.Fatalf("expected non-empty instruction templates, got spec=%q fallback=%q", specTpl, fallbackTpl)
	}
	if specDef || refDef || !fallbackDef {
		t.Fatalf("isDefault flags = (spec=%v, ref=%v, fallback=%v), want (false, false, true)", specDef, refDef, fallbackDef)
	}
	if specTpl == fallbackTpl {
		t.Fatalf("expected specialized template to differ from fallback")
	}
	if refTpl != specTpl {
		t.Fatalf("reference model template mismatch: got %q, want %q", refTpl, specTpl)
	}
}
