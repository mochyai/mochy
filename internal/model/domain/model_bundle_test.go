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

func TestEmbeddedSweetSpotsAndInstructionTemplates(t *testing.T) {
	t.Parallel()
	b := EmbeddedModelBundle()
	// Representative sweet spots across tiered-pricing cliffs and flat-rate 1M windows.
	for _, tc := range []struct {
		id         string
		wantWindow int
		wantSweet  int
	}{
		{"gpt-6.3-astra", 1_050_000, 272_000},
		{"claude-opus-5-5", 1_000_000, 400_000},
		{"claude-haiku-5-5", 1_000_000, 96_000},
		{"gemini-4-carbon", 1_048_576, 512_000},
		{"grok-4.7", 500_000, 192_000},
		{"deepseek-v4.1-flash", 1_000_000, 400_000},
	} {
		m, ok := b.BuiltinModelByID(tc.id)
		if !ok || m.ContextWindow != tc.wantWindow || m.SweetSpot != tc.wantSweet {
			t.Fatalf("BuiltinModelByID(%s) = %+v, %v; want window=%d sweet=%d", tc.id, m, ok, tc.wantWindow, tc.wantSweet)
		}
	}
	if _, ok := b.BuiltinModelByID("does-not-exist"); ok {
		t.Fatalf("BuiltinModelByID(unknown) = true, want false")
	}

	for _, m := range b.BuiltinModels() {
		eff := b.EffectiveCapabilities(m.ID, Capabilities{Limits: Limits{ContextWindow: m.ContextWindow}})
		if eff.IsPureImage() {
			if m.SweetSpot != 0 {
				t.Errorf("pure-image builtin %s has non-zero sweet_spot %d", m.ID, m.SweetSpot)
			}
			continue
		}
		if m.ContextWindow > 0 {
			full := FullCompactionThreshold(m.ContextWindow, 0)
			if m.SweetSpot <= 0 || m.SweetSpot > full {
				t.Errorf("builtin %s sweet_spot %d out of range (0, %d]", m.ID, m.SweetSpot, full)
			}
		}
	}

	gptTpl, gptDef := b.OfficialInstructionsTemplateFor("gpt-6.3-astra", "")
	refTpl, refDef := b.OfficialInstructionsTemplateFor("my-custom-alias", "gpt-6.3-astra")
	fallbackTpl, fallbackDef := b.OfficialInstructionsTemplateFor("my-custom-alias", "")
	if gptTpl == "" || fallbackTpl == "" {
		t.Fatalf("expected non-empty instruction templates, got gpt=%q fallback=%q", gptTpl, fallbackTpl)
	}
	if gptDef || refDef || !fallbackDef {
		t.Fatalf("isDefault flags = (gpt=%v, ref=%v, fallback=%v), want (false, false, true)", gptDef, refDef, fallbackDef)
	}
	if gptTpl == fallbackTpl {
		t.Fatalf("expected specialized template to differ from fallback")
	}
	if refTpl != gptTpl {
		t.Fatalf("reference model template mismatch: got %q, want %q", refTpl, gptTpl)
	}
	if !strings.Contains(gptTpl, "autonomously") {
		t.Fatalf("unexpected specialized template: %q", gptTpl)
	}
}
