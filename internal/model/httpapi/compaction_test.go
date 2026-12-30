package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestCatalogCompactionThresholdAutoAndCustom(t *testing.T) {
	t.Parallel()
	env := newFakes()
	h := env.handler()

	// Create with window=1_000_000, max_output=128_000, default Auto compaction (0).
	res := do(t, h, alice, "POST", "/catalog", `{"key":"m-1m","name":"Model 1M","context_window":1000000,"max_output":128000}`)
	if res.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", res.Code, res.Body.String())
	}
	var got struct {
		ID                           string `json:"id"`
		Version                      int    `json:"version"`
		ContextWindow                int    `json:"context_window"`
		MaxOutput                    int    `json:"max_output"`
		CompactionThreshold          int    `json:"compaction_threshold"`
		EffectiveCompactionThreshold int    `json:"effective_compaction_threshold"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ContextWindow != 1_000_000 || got.MaxOutput != 128_000 || got.CompactionThreshold != 0 ||
		got.EffectiveCompactionThreshold != 450_000 {
		t.Fatalf("created = %+v", got)
	}

	// Patch custom threshold = 250000.
	res = do(t, h, alice, "PATCH", "/catalog/"+got.ID, `{"version":1,"compaction_threshold":250000}`)
	if res.Code != http.StatusOK {
		t.Fatalf("patch custom status=%d body=%s", res.Code, res.Body.String())
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.CompactionThreshold != 250_000 || got.EffectiveCompactionThreshold != 250_000 {
		t.Fatalf("after custom = %+v", got)
	}

	// Reject threshold > window and negative threshold.
	res = do(t, h, alice, "PATCH", "/catalog/"+got.ID, `{"version":2,"compaction_threshold":2000000}`)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("over window status=%d body=%s, want 400", res.Code, res.Body.String())
	}
	res = do(t, h, alice, "PATCH", "/catalog/"+got.ID, `{"version":2,"compaction_threshold":-1}`)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("negative status=%d body=%s, want 400", res.Code, res.Body.String())
	}

	// Patch back to Auto = 0.
	res = do(t, h, alice, "PATCH", "/catalog/"+got.ID, `{"version":2,"compaction_threshold":0}`)
	if res.Code != http.StatusOK {
		t.Fatalf("patch auto status=%d body=%s", res.Code, res.Body.String())
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.CompactionThreshold != 0 || got.EffectiveCompactionThreshold != 450_000 {
		t.Fatalf("after auto = %+v", got)
	}
}

func TestCatalogCompactionModesReferenceAndPresetsHTTP(t *testing.T) {
	t.Parallel()
	env := newFakes()
	bundles := domain.NewBundleStore()
	if err := bundles.Apply([]byte(`{
		"version": 1,
		"catalog": [
			{"id": "tier-a", "name": "Tier A", "description": "specialized", "context_window": 1050000, "sweet_spot": 272000},
			{"id": "ref-b", "name": "Ref B", "description": "default", "context_window": 1000000, "sweet_spot": 400000},
			{"id": "pure-img", "name": "Pure Img", "description": "image", "context_window": 0}
		],
		"thinking_families": [
			{"name": "ref-b", "pattern": "^ref-", "official": ["low", "medium", "high", "xhigh", "max"]}
		],
		"image_specs": {
			"pure-img": {"modalities": {"in": ["text"], "out": ["image"]}, "supports_tools": false, "max_n": 1}
		},
		"default_instruction_template": "Default instructions.",
		"instruction_templates": [
			{"name": "tier-a", "pattern": "^tier-", "template": "Specialized instructions."}
		]
	}`)); err != nil {
		t.Fatalf("Apply test bundle: %v", err)
	}
	env.services.Catalog = app.NewCatalog(env.catalog, env.channels, env.catalog, app.WithBundleStore(bundles))
	h := env.handler()

	// Presets expose sweet_spot and official_instructions_template for text models, omitted for pure-image models.
	res := do(t, h, alice, "GET", "/models/presets", "")
	if res.Code != http.StatusOK {
		t.Fatalf("presets status=%d body=%s", res.Code, res.Body.String())
	}
	var presets []struct {
		ID                                  string `json:"id"`
		ContextWindow                       int    `json:"context_window"`
		SweetSpot                           int    `json:"sweet_spot"`
		OfficialInstructionsTemplate        string `json:"official_instructions_template"`
		OfficialInstructionsTemplateDefault bool   `json:"official_instructions_template_default"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &presets); err != nil {
		t.Fatal(err)
	}
	var sawSpecialized, sawDefault, sawPureImage bool
	for _, p := range presets {
		switch p.ID {
		case "tier-a":
			sawSpecialized = true
			if p.SweetSpot != 272_000 || p.OfficialInstructionsTemplate != "Specialized instructions." || p.OfficialInstructionsTemplateDefault {
				t.Fatalf("tier-a preset = %+v", p)
			}
		case "ref-b":
			sawDefault = true
			if p.SweetSpot != 400_000 || p.OfficialInstructionsTemplate != "Default instructions." || !p.OfficialInstructionsTemplateDefault {
				t.Fatalf("ref-b preset = %+v", p)
			}
		case "pure-img":
			sawPureImage = true
			if p.SweetSpot != 0 || p.OfficialInstructionsTemplate != "" || p.OfficialInstructionsTemplateDefault {
				t.Fatalf("pure-image preset should omit sweet_spot and template: %+v", p)
			}
		}
	}
	if !sawSpecialized || !sawDefault || !sawPureImage {
		t.Fatalf("missing expected presets: specialized=%v default=%v pureImage=%v", sawSpecialized, sawDefault, sawPureImage)
	}

	// Create custom relay referencing ref-b with instructions.
	res = do(t, h, alice, "POST", "/catalog", `{"key":"relay-b","name":"Relay B","context_window":1000000,"reference_model":"ref-b","instructions":"Verify carefully."}`)
	if res.Code != http.StatusCreated {
		t.Fatalf("create relay status=%d body=%s", res.Code, res.Body.String())
	}
	var got struct {
		ID                           string   `json:"id"`
		Version                      int      `json:"version"`
		CompactionMode               string   `json:"compaction_mode"`
		CompactionThreshold          int      `json:"compaction_threshold"`
		SweetCompactionThreshold     int      `json:"sweet_compaction_threshold"`
		FullCompactionThreshold      int      `json:"full_compaction_threshold"`
		EffectiveCompactionThreshold int      `json:"effective_compaction_threshold"`
		ReferenceModel               string   `json:"reference_model"`
		Instructions                 string   `json:"instructions"`
		OfficialInstructionsTemplate string   `json:"official_instructions_template"`
		OfficialThinkingLevels       []string `json:"official_thinking_levels"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.CompactionMode != "sweet" || got.CompactionThreshold != 0 ||
		got.SweetCompactionThreshold != 400_000 || got.FullCompactionThreshold != 850_000 ||
		got.EffectiveCompactionThreshold != 400_000 || got.ReferenceModel != "ref-b" ||
		got.Instructions != "Verify carefully." || got.OfficialInstructionsTemplate != "Default instructions." ||
		len(got.OfficialThinkingLevels) == 0 {
		t.Fatalf("created relay = %+v", got)
	}

	// Switch to full mode via PATCH.
	res = do(t, h, alice, "PATCH", "/catalog/"+got.ID, `{"version":1,"compaction_mode":"full"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("patch full status=%d body=%s", res.Code, res.Body.String())
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.CompactionMode != "full" || got.CompactionThreshold != 0 || got.EffectiveCompactionThreshold != 850_000 {
		t.Fatalf("patched full = %+v", got)
	}

	// Invalid mode and custom mode without positive threshold are rejected with 400.
	res = do(t, h, alice, "PATCH", "/catalog/"+got.ID, `{"version":2,"compaction_mode":"bogus"}`)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("bogus mode status=%d, want 400", res.Code)
	}
	res = do(t, h, alice, "PATCH", "/catalog/"+got.ID, `{"version":2,"compaction_mode":"custom","compaction_threshold":0}`)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("custom 0 status=%d, want 400", res.Code)
	}

	// Switch reference_model to tier-a and verify specialized template inheritance.
	res = do(t, h, alice, "PATCH", "/catalog/"+got.ID, `{"version":2,"reference_model":"tier-a","context_window":1050000,"compaction_mode":"sweet"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("patch ref status=%d body=%s", res.Code, res.Body.String())
	}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SweetCompactionThreshold != 272_000 || got.FullCompactionThreshold != 890_000 || got.EffectiveCompactionThreshold != 272_000 ||
		got.OfficialInstructionsTemplate != "Specialized instructions." {
		t.Fatalf("patched ref thresholds = %+v", got)
	}
}
