package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mochyai/mochy/internal/model/domain"
)

func TestModelPresetsAndListExposeImageCapabilitiesAndSuppressPureImageThinking(t *testing.T) {
	t.Parallel()
	f := newFakes()
	h := f.handler()

	// GET /models/presets exposes all built-in image models with modalities,
	// supports_tools, official_image_capabilities, and null official_thinking_levels
	// for pure-image models.
	rec := do(t, h, alice, "GET", "/models/presets", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /models/presets = %d %s", rec.Code, rec.Body.String())
	}
	var presets []struct {
		ID                     string   `json:"id"`
		ContextWindow          int      `json:"context_window"`
		OfficialThinkingLevels []string `json:"official_thinking_levels"`
		Modalities             struct {
			In  []domain.Modality `json:"in"`
			Out []domain.Modality `json:"out"`
		} `json:"modalities"`
		SupportsTools             bool                      `json:"supports_tools"`
		OfficialImageCapabilities *domain.ImageCapabilities `json:"official_image_capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &presets); err != nil {
		t.Fatal(err)
	}
	var wantPure, wantMulti, wantText int
	bundle := domain.EmbeddedModelBundle()
	for _, m := range bundle.BuiltinModels() {
		eff := bundle.EffectiveCapabilities(m.ID, domain.Capabilities{Limits: domain.Limits{ContextWindow: m.ContextWindow}})
		switch {
		case eff.IsPureImage():
			wantPure++
		case eff.OutputsImage():
			wantMulti++
		default:
			wantText++
		}
	}
	var sawPure, sawMulti, sawText int
	for _, p := range presets {
		eff := bundle.EffectiveCapabilities(p.ID, domain.Capabilities{Limits: domain.Limits{ContextWindow: p.ContextWindow}})
		switch {
		case eff.IsPureImage():
			sawPure++
			// Pure-image models must have null official_thinking_levels even when their key matches a text family regex.
			if p.OfficialThinkingLevels != nil {
				t.Errorf("%s: official_thinking_levels = %v, want null", p.ID, p.OfficialThinkingLevels)
			}
			if p.SupportsTools {
				t.Errorf("%s: supports_tools = true, want false", p.ID)
			}
			if p.OfficialImageCapabilities == nil || len(p.Modalities.Out) != 1 || p.Modalities.Out[0] != domain.ModalityImage {
				t.Errorf("%s: modalities=%+v image_caps=%+v", p.ID, p.Modalities, p.OfficialImageCapabilities)
			}
		case eff.OutputsText() && eff.OutputsImage():
			sawMulti++
			// Multimodal image model keeps thinking levels, sets supports_tools=false, and exposes image capabilities.
			if len(p.OfficialThinkingLevels) == 0 || p.SupportsTools || p.OfficialImageCapabilities == nil {
				t.Errorf("%s multimodal image preset = %+v", p.ID, p)
			}
		default:
			sawText++
			// Normal LLM has supports_tools=true and official_image_capabilities=null.
			if !p.SupportsTools || p.OfficialImageCapabilities != nil || len(p.Modalities.Out) != 1 || p.Modalities.Out[0] != domain.ModalityText {
				t.Errorf("%s text preset = %+v", p.ID, p)
			}
		}
	}
	if sawPure != wantPure || sawMulti != wantMulti || sawText != wantText || sawPure < 7 || sawMulti < 1 {
		t.Fatalf("preset categories = (pure=%d, multi=%d, text=%d), want (%d, %d, %d)", sawPure, sawMulti, sawText, wantPure, wantMulti, wantText)
	}

	// Create a legacy-shaped multimodal image model (stored Out=["text"]) and verify
	// GET /models and GET /models/{id}/capabilities return overlaid image capabilities.
	create := do(t, h, alice, "POST", "/catalog", `{"key":"gemini-nano-banana-2.1","name":"Nano Banana 2.1"}`)
	if create.Code != http.StatusCreated {
		t.Fatalf("POST /catalog = %d %s", create.Code, create.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(create.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	list := do(t, h, alice, "GET", "/models", "")
	if list.Code != http.StatusOK {
		t.Fatalf("GET /models = %d %s", list.Code, list.Body.String())
	}
	var listed []struct {
		Key        string `json:"key"`
		Modalities struct {
			In  []domain.Modality `json:"in"`
			Out []domain.Modality `json:"out"`
		} `json:"modalities"`
		SupportsTools             bool                      `json:"supports_tools"`
		OfficialImageCapabilities *domain.ImageCapabilities `json:"official_image_capabilities"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].SupportsTools || listed[0].OfficialImageCapabilities == nil || len(listed[0].Modalities.Out) != 2 {
		t.Fatalf("GET /models = %+v", listed)
	}

	capRec := do(t, h, alice, "GET", "/models/"+created.ID+"/capabilities", "")
	if capRec.Code != http.StatusOK {
		t.Fatalf("GET /models/{id}/capabilities = %d %s", capRec.Code, capRec.Body.String())
	}
	var capOut struct {
		SupportsTools             bool                      `json:"supports_tools"`
		OfficialImageCapabilities *domain.ImageCapabilities `json:"official_image_capabilities"`
	}
	if err := json.Unmarshal(capRec.Body.Bytes(), &capOut); err != nil {
		t.Fatal(err)
	}
	if capOut.SupportsTools || capOut.OfficialImageCapabilities == nil || capOut.OfficialImageCapabilities.MaxInputImages != 14 {
		t.Fatalf("capabilities = %+v", capOut)
	}

	// Verify ErrInvalidImageParams maps to HTTP 400 invalid_image_params.
	errRec := httptest.NewRecorder()
	writeError(errRec, nil, nil, domain.ErrInvalidImageParams)
	if errRec.Code != http.StatusBadRequest || errorOf(t, errRec).Code != "invalid_image_params" {
		t.Fatalf("writeError(ErrInvalidImageParams) = (%d, %+v), want (400, invalid_image_params)", errRec.Code, errorOf(t, errRec))
	}
}
