package domain

import (
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

func TestAutoCompactionThreshold(t *testing.T) {
	cases := []struct {
		name      string
		window    int
		maxOutput int
		want      int
	}{
		{"unknown zero", 0, 0, 0},
		{"negative window", -100, 0, 0},
		{"tiny below prompt", 1_500, 0, 0},
		{"32K", 32_000, 0, 22_000},
		{"64K", 64_000, 0, 46_000},
		{"128K", 128_000, 0, 102_000},
		{"200K", 200_000, 0, 160_000},
		{"256K", 256_000, 0, 195_000},
		{"500K", 500_000, 0, 310_000},
		{"1M", 1_000_000, 0, 450_000},
		{"2M", 2_000_000, 0, 580_000},
		{"small max_output raises headroom slightly", 32_000, 4_000, 26_000},
		{"huge max_output capped by 25% window", 32_000, 500_000, 22_000},
		{"huge max_output on 128K capped by 24K", 128_000, 500_000, 102_000},
		{"negative max_output ignored", 128_000, -10, 102_000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AutoCompactionThreshold(tc.window, tc.maxOutput); got != tc.want {
				t.Fatalf("AutoCompactionThreshold(%d, %d) = %d, want %d", tc.window, tc.maxOutput, got, tc.want)
			}
		})
	}
}

func TestCompactionThresholdResolveAndValidate(t *testing.T) {
	if err := ValidateCompactionThreshold(0, 1_000_000); err != nil {
		t.Fatalf("auto validate: %v", err)
	}
	if got := ResolveCompactionThreshold(0, 1_000_000, 0); got != 450_000 {
		t.Fatalf("auto resolve 1M = %d, want 450000", got)
	}
	if got := ResolveCompactionThreshold(0, 0, 0); got != 0 {
		t.Fatalf("auto resolve unknown = %d, want 0", got)
	}

	if err := ValidateCompactionThreshold(180_000, 200_000); err != nil {
		t.Fatalf("custom within window: %v", err)
	}
	if err := ValidateCompactionThreshold(180_000, 0); err != nil {
		t.Fatalf("custom with unknown window should be allowed: %v", err)
	}
	if err := ValidateCompactionThreshold(180_000, 128_000); !errors.Is(err, ErrInvalidCompactionThreshold) {
		t.Fatalf("custom > window = %v, want ErrInvalidCompactionThreshold", err)
	}
	if got := ResolveCompactionThreshold(180_000, 128_000, 0); got != 128_000 {
		t.Fatalf("custom resolve clamped to window = %d, want 128000", got)
	}
	if err := ValidateCompactionThreshold(-1, 0); !errors.Is(err, ErrInvalidCompactionThreshold) {
		t.Fatalf("negative validate = %v, want ErrInvalidCompactionThreshold", err)
	}
}

func TestFullAndSweetCompactionThresholds(t *testing.T) {
	fullCases := []struct {
		name      string
		window    int
		maxOutput int
		want      int
	}{
		{"zero window", 0, 0, 0},
		{"negative window", -1, 0, 0},
		{"1.05M", 1_050_000, 0, 890_000},
		{"1M", 1_000_000, 0, 850_000},
		{"256K", 256_000, 0, 217_000},
		{"128K unknown max_output", 128_000, 0, 102_000},
		{"128K with 8K max_output", 128_000, 8_192, 108_000},
	}
	for _, tc := range fullCases {
		t.Run("full/"+tc.name, func(t *testing.T) {
			if got := FullCompactionThreshold(tc.window, tc.maxOutput); got != tc.want {
				t.Fatalf("FullCompactionThreshold(%d, %d) = %d, want %d", tc.window, tc.maxOutput, got, tc.want)
			}
		})
	}

	sweetCases := []struct {
		name         string
		window       int
		maxOutput    int
		presetWindow int
		presetSweet  int
		want         int
	}{
		{"zero window", 0, 0, 1_050_000, 272_000, 0},
		{"matching preset window", 1_050_000, 0, 1_050_000, 272_000, 272_000},
		{"matching 1M preset window", 1_000_000, 0, 1_000_000, 400_000, 400_000},
		{"preset window mismatch falls back to auto", 200_000, 0, 1_050_000, 272_000, 160_000},
		{"preset sweet clamped to full", 128_000, 0, 128_000, 120_000, 102_000},
		{"no preset sweet falls back to auto", 1_000_000, 0, 1_000_000, 0, 450_000},
		{"zero preset window still applies sweet clamped", 500_000, 0, 0, 200_000, 200_000},
	}
	for _, tc := range sweetCases {
		t.Run("sweet/"+tc.name, func(t *testing.T) {
			if got := SweetCompactionThreshold(tc.window, tc.maxOutput, tc.presetWindow, tc.presetSweet); got != tc.want {
				t.Fatalf("SweetCompactionThreshold(%d, %d, %d, %d) = %d, want %d",
					tc.window, tc.maxOutput, tc.presetWindow, tc.presetSweet, got, tc.want)
			}
		})
	}
}

func TestNormalizeCompactionModes(t *testing.T) {
	// Legacy empty mode: 0 -> sweet/0, >0 -> custom/threshold.
	mode, thresh, err := NormalizeCompaction("", 0, 1_000_000)
	if err != nil || mode != CompactionModeSweet || thresh != 0 {
		t.Fatalf("legacy 0 = (%q, %d, %v), want (sweet, 0, nil)", mode, thresh, err)
	}
	mode, thresh, err = NormalizeCompaction("", 250_000, 1_000_000)
	if err != nil || mode != CompactionModeCustom || thresh != 250_000 {
		t.Fatalf("legacy 250k = (%q, %d, %v), want (custom, 250000, nil)", mode, thresh, err)
	}

	// Explicit sweet/full zero out threshold.
	for _, want := range []CompactionMode{CompactionModeSweet, CompactionModeFull} {
		mode, thresh, err = NormalizeCompaction(want, 300_000, 1_000_000)
		if err != nil || mode != want || thresh != 0 {
			t.Fatalf("explicit %s = (%q, %d, %v), want (%s, 0, nil)", want, mode, thresh, err, want)
		}
	}

	// Explicit custom requires positive threshold <= window.
	if _, _, err := NormalizeCompaction(CompactionModeCustom, 0, 1_000_000); !errors.Is(err, ErrInvalidCompactionThreshold) {
		t.Fatalf("custom 0 = %v, want ErrInvalidCompactionThreshold", err)
	}
	if _, _, err := NormalizeCompaction(CompactionModeCustom, 2_000_000, 1_000_000); !errors.Is(err, ErrInvalidCompactionThreshold) {
		t.Fatalf("custom > window = %v, want ErrInvalidCompactionThreshold", err)
	}
	if _, _, err := NormalizeCompaction("invalid", 0, 1_000_000); !errors.Is(err, ErrInvalidCompactionThreshold) {
		t.Fatalf("unknown mode = %v, want ErrInvalidCompactionThreshold", err)
	}
}

func TestCatalogModelCompactionReferenceAndInstructions(t *testing.T) {
	scope := OwnerScope("own_1")
	m, err := NewCatalogModel("mdl_1", scope, "Relay Model", Capabilities{
		Limits: Limits{ContextWindow: 1_000_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetClientKey("custom-relay-model"); err != nil {
		t.Fatal(err)
	}

	b := testCompactionBundle(t)

	// Unknown model without reference falls back to Auto (450K) for sweet, 850K for full.
	sweet, full, eff := b.CompactionThresholds(m.ClientKey(), m.ReferenceModel(), m.CompactionMode(), m.CompactionThreshold(), m.ContextWindow(), m.MaxOutput())
	if m.CompactionMode() != CompactionModeSweet || sweet != 450_000 || full != 850_000 || eff != 450_000 || m.EffectiveCompactionThreshold(b) != 450_000 {
		t.Fatalf("before ref: mode=%q sweet=%d full=%d eff=%d modelEff=%d",
			m.CompactionMode(), sweet, full, eff, m.EffectiveCompactionThreshold(b))
	}

	// Setting reference_model inherits sweet spot (400K) and thinking ladder.
	m.SetReferenceModel("  ref-flagship  ")
	if m.ReferenceModel() != "ref-flagship" {
		t.Fatalf("ReferenceModel = %q", m.ReferenceModel())
	}
	sweet, _, eff = b.CompactionThresholds(m.ClientKey(), m.ReferenceModel(), m.CompactionMode(), m.CompactionThreshold(), m.ContextWindow(), m.MaxOutput())
	if sweet != 400_000 || eff != 400_000 || m.EffectiveCompactionThreshold(b) != 400_000 {
		t.Fatalf("after ref: sweet=%d eff=%d modelEff=%d, want 400000", sweet, eff, m.EffectiveCompactionThreshold(b))
	}
	wantLadder := []kernel.ThinkingLevel{kernel.ThinkingLow, kernel.ThinkingMedium, kernel.ThinkingHigh, kernel.ThinkingXhigh, kernel.ThinkingMax}
	if got := m.Thinking(b).Levels; !slices.Equal(got, wantLadder) {
		t.Fatalf("Thinking() = %v, want %v", got, wantLadder)
	}
	if got := b.OfficialThinkingForModel(m.ClientKey(), m.ReferenceModel(), m.EffectiveCapabilities(b)); !slices.Equal(got, wantLadder) {
		t.Fatalf("OfficialThinkingForModel = %v, want %v", got, wantLadder)
	}

	// Switching to full mode keeps threshold 0 and resolves 850K.
	fullMode := CompactionModeFull
	if err := m.SetContextLimits(nil, nil, nil, &fullMode); err != nil {
		t.Fatal(err)
	}
	if m.CompactionMode() != CompactionModeFull || m.CompactionThreshold() != 0 || m.EffectiveCompactionThreshold(b) != 850_000 {
		t.Fatalf("full mode = (%q, %d, %d)", m.CompactionMode(), m.CompactionThreshold(), m.EffectiveCompactionThreshold(b))
	}

	// Instructions are trimmed on set.
	m.SetInstructions("  verify outputs carefully  ")
	if m.Instructions() != "verify outputs carefully" {
		t.Fatalf("Instructions = %q", m.Instructions())
	}
}

func testCompactionBundle(t *testing.T) ModelBundle {
	t.Helper()
	s := NewBundleStore()
	if err := s.Apply([]byte(`{
		"version": 1,
		"catalog": [
			{"id": "ref-flagship", "name": "Ref Flagship", "context_window": 1000000, "sweet_spot": 400000},
			{"id": "pure-img", "name": "Pure Image", "context_window": 0}
		],
		"thinking_families": [
			{"name": "ref", "pattern": "^ref-", "official": ["low", "medium", "high", "xhigh", "max"]},
			{"name": "pure", "pattern": "^pure-", "official": ["low", "high"]}
		],
		"image_specs": {
			"pure-img": {"modalities": {"in": ["text"], "out": ["image"]}, "supports_tools": false, "max_n": 1}
		}
	}`)); err != nil {
		t.Fatalf("Apply test bundle: %v", err)
	}
	return s.Current()
}

func TestPureImageModelNeverInheritsThinkingFromReferenceModel(t *testing.T) {
	b := testCompactionBundle(t)

	// Builtin pure-image key with raw empty caps must not leak a text reference model's thinking ladder.
	if got := b.OfficialThinkingForModel("pure-img", "ref-flagship", Capabilities{}); len(got) != 0 {
		t.Fatalf("builtin pure-image with text ref leaked thinking ladder: %v", got)
	}
	// Custom pure-image model with declared image-only output must not leak thinking either.
	pureCaps := Capabilities{
		Modalities: Modalities{In: []Modality{ModalityText}, Out: []Modality{ModalityImage}},
	}
	if got := b.OfficialThinkingForModel("custom-pure-img", "ref-flagship", pureCaps); len(got) != 0 {
		t.Fatalf("custom pure-image with text ref leaked thinking ladder: %v", got)
	}
	m, err := NewCatalogModel("mdl_img", OwnerScope("own_1"), "Image", Capabilities{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetClientKey("pure-img"); err != nil {
		t.Fatal(err)
	}
	m.SetReferenceModel("ref-flagship")
	if got := m.Thinking(b).Levels; len(got) != 0 {
		t.Fatalf("CatalogModel.Thinking(b) on pure-image with text ref = %v, want empty", got)
	}
}
