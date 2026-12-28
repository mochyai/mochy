package domain

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/mochyai/mochy/internal/kernel"
)

//go:embed preset/models.json
var embeddedModelsJSON string

// EmbeddedModelsJSON is the immutable compile-time built-in models.json payload.
var EmbeddedModelsJSON = embeddedModelsJSON

// BuiltinModel is one built-in catalog entry loaded from models.json.
type BuiltinModel struct {
	ID            string
	Name          string
	Description   string
	ContextWindow int
	SweetSpot     int
}

type instructionTemplate struct {
	match    *regexp.Regexp
	template string
}

// ModelBundle is a validated, immutable value handle to a snapshot of the
// built-in model catalog, thinking family rules, official image capability
// registry, and instruction templates. The zero value resolves to
// EmbeddedModelBundle().
type ModelBundle struct {
	data *bundleData
}

type bundleData struct {
	catalog                    []BuiltinModel
	catalogByID                map[string]BuiltinModel
	families                   []Family
	imageSpecs                 map[string]officialImageSpec
	defaultInstructionTemplate string
	instructionTemplates       []instructionTemplate
}

// BundleStore holds one stack's active immutable ModelBundle, initialized to
// EmbeddedModelBundle() and updated atomically by Apply. A nil *BundleStore
// reads EmbeddedModelBundle().
type BundleStore struct {
	cur atomic.Pointer[bundleData]
}

// NewBundleStore returns a BundleStore initialized to EmbeddedModelBundle().
func NewBundleStore() *BundleStore {
	return &BundleStore{}
}

// Current returns the currently active immutable ModelBundle snapshot.
func (s *BundleStore) Current() ModelBundle {
	if s != nil {
		if d := s.cur.Load(); d != nil {
			return ModelBundle{data: d}
		}
	}
	return EmbeddedModelBundle()
}

// Apply parses, validates, and atomically installs a new model bundle into s.
// Invalid payloads leave the currently active bundle untouched.
func (s *BundleStore) Apply(raw []byte) error {
	b, err := ParseModelBundle(raw)
	if err != nil {
		return err
	}
	s.cur.Store(b.data)
	return nil
}

// EmbeddedModelBundle returns the immutable compile-time built-in model bundle.
func EmbeddedModelBundle() ModelBundle {
	return ModelBundle{data: embeddedBundle}
}

func (b ModelBundle) resolved() *bundleData {
	if b.data != nil {
		return b.data
	}
	return embeddedBundle
}

type modelBundleJSON struct {
	Version                    int                       `json:"version"`
	Catalog                    []builtinModelJSON        `json:"catalog"`
	ThinkingFamilies           []thinkingFamilyJSON      `json:"thinking_families"`
	ImageSpecs                 map[string]imageSpecJSON  `json:"image_specs"`
	DefaultInstructionTemplate string                    `json:"default_instruction_template,omitempty"`
	InstructionTemplates       []instructionTemplateJSON `json:"instruction_templates,omitempty"`
}

type builtinModelJSON struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	ContextWindow int    `json:"context_window"`
	SweetSpot     int    `json:"sweet_spot,omitempty"`
}

type instructionTemplateJSON struct {
	Name     string `json:"name"`
	Pattern  string `json:"pattern"`
	Template string `json:"template"`
}

type thinkingFamilyJSON struct {
	Name     string                 `json:"name"`
	Pattern  string                 `json:"pattern"`
	Official []kernel.ThinkingLevel `json:"official"`
	Chat     []kernel.ThinkingLevel `json:"chat,omitempty"`
}

type imageSpecJSON struct {
	Modalities         Modalities     `json:"modalities"`
	SupportsTools      bool           `json:"supports_tools"`
	AspectRatios       []string       `json:"aspect_ratios,omitempty"`
	Resolutions        []string       `json:"resolutions,omitempty"`
	Qualities          []string       `json:"qualities,omitempty"`
	Backgrounds        []string       `json:"backgrounds,omitempty"`
	MaxN               int            `json:"max_n"`
	MaxInputImages     int            `json:"max_input_images"`
	MaxInputImageBytes int            `json:"max_input_image_bytes,omitempty"`
	OmitOutputFormat   bool           `json:"omit_output_format,omitempty"`
	SizeSpec           *ImageSizeSpec `json:"size_spec,omitempty"`
}

var embeddedBundle = mustParseModelBundle([]byte(embeddedModelsJSON))

func mustParseModelBundle(raw []byte) *bundleData {
	b, err := ParseModelBundle(raw)
	if err != nil {
		panic("model/domain: preset/models.json: " + err.Error())
	}
	return b.data
}

// ParseModelBundle decodes and validates a models.json payload.
func ParseModelBundle(raw []byte) (ModelBundle, error) {
	var in modelBundleJSON
	if err := json.Unmarshal(raw, &in); err != nil {
		return ModelBundle{}, fmt.Errorf("decode model bundle: %w", err)
	}
	if in.Version != 1 {
		return ModelBundle{}, fmt.Errorf("unsupported model bundle version %d", in.Version)
	}
	if len(in.Catalog) == 0 {
		return ModelBundle{}, fmt.Errorf("model bundle catalog is empty")
	}
	seen := make(map[string]bool, len(in.Catalog))
	catalog := make([]BuiltinModel, 0, len(in.Catalog))
	catalogByID := make(map[string]BuiltinModel, len(in.Catalog))
	for i, m := range in.Catalog {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			return ModelBundle{}, fmt.Errorf("catalog[%d]: empty id", i)
		}
		if seen[id] {
			return ModelBundle{}, fmt.Errorf("catalog[%d]: duplicate id %q", i, id)
		}
		if m.ContextWindow < 0 {
			return ModelBundle{}, fmt.Errorf("catalog[%d] (%s): negative context_window %d", i, id, m.ContextWindow)
		}
		if m.SweetSpot < 0 {
			return ModelBundle{}, fmt.Errorf("catalog[%d] (%s): negative sweet_spot %d", i, id, m.SweetSpot)
		}
		if m.ContextWindow > 0 && m.SweetSpot > m.ContextWindow {
			return ModelBundle{}, fmt.Errorf("catalog[%d] (%s): sweet_spot %d exceeds context_window %d", i, id, m.SweetSpot, m.ContextWindow)
		}
		seen[id] = true
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		bm := BuiltinModel{
			ID:            id,
			Name:          name,
			Description:   m.Description,
			ContextWindow: m.ContextWindow,
			SweetSpot:     m.SweetSpot,
		}
		catalog = append(catalog, bm)
		catalogByID[strings.ToLower(id)] = bm
	}
	families := make([]Family, 0, len(in.ThinkingFamilies))
	for i, f := range in.ThinkingFamilies {
		if strings.TrimSpace(f.Name) == "" {
			return ModelBundle{}, fmt.Errorf("thinking_families[%d]: empty name", i)
		}
		re, err := regexp.Compile(f.Pattern)
		if err != nil {
			return ModelBundle{}, fmt.Errorf("thinking_families[%d] (%s): invalid pattern %q: %w", i, f.Name, f.Pattern, err)
		}
		if err := validateLadder(f.Official); err != nil {
			return ModelBundle{}, fmt.Errorf("thinking_families[%d] (%s): official: %w", i, f.Name, err)
		}
		if len(f.Chat) > 0 {
			if err := validateLadder(f.Chat); err != nil {
				return ModelBundle{}, fmt.Errorf("thinking_families[%d] (%s): chat: %w", i, f.Name, err)
			}
		}
		families = append(families, Family{
			Name:     f.Name,
			match:    re,
			official: slices.Clone(f.Official),
			chat:     slices.Clone(f.Chat),
		})
	}
	specs := make(map[string]officialImageSpec, len(in.ImageSpecs))
	for k, s := range in.ImageSpecs {
		key := strings.ToLower(strings.TrimSpace(k))
		if key == "" {
			return ModelBundle{}, fmt.Errorf("image_specs: empty key")
		}
		img := ImageCapabilities{
			AspectRatios:       slices.Clone(s.AspectRatios),
			Resolutions:        slices.Clone(s.Resolutions),
			Qualities:          slices.Clone(s.Qualities),
			Backgrounds:        slices.Clone(s.Backgrounds),
			MaxN:               s.MaxN,
			MaxInputImages:     s.MaxInputImages,
			MaxInputImageBytes: s.MaxInputImageBytes,
			OmitOutputFormat:   s.OmitOutputFormat,
			SizeSpec:           s.SizeSpec.clone(),
		}
		mods := Modalities{In: slices.Clone(s.Modalities.In), Out: slices.Clone(s.Modalities.Out)}
		if err := (Capabilities{Modalities: mods, Image: &img}).validate(); err != nil {
			return ModelBundle{}, fmt.Errorf("image_specs[%q]: %w", key, err)
		}
		specs[key] = officialImageSpec{
			modalities:    mods,
			supportsTools: s.SupportsTools,
			image:         img,
		}
	}
	tpls := make([]instructionTemplate, 0, len(in.InstructionTemplates))
	for i, tpl := range in.InstructionTemplates {
		name := strings.TrimSpace(tpl.Name)
		if name == "" {
			return ModelBundle{}, fmt.Errorf("instruction_templates[%d]: empty name", i)
		}
		pattern := strings.TrimSpace(tpl.Pattern)
		if pattern == "" {
			return ModelBundle{}, fmt.Errorf("instruction_templates[%d] (%s): empty pattern", i, name)
		}
		body := strings.TrimSpace(tpl.Template)
		if body == "" {
			return ModelBundle{}, fmt.Errorf("instruction_templates[%d] (%s): empty template", i, name)
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return ModelBundle{}, fmt.Errorf("instruction_templates[%d] (%s): invalid pattern %q: %w", i, name, pattern, err)
		}
		tpls = append(tpls, instructionTemplate{
			match:    re,
			template: body,
		})
	}
	return ModelBundle{data: &bundleData{
		catalog:                    catalog,
		catalogByID:                catalogByID,
		families:                   families,
		imageSpecs:                 specs,
		defaultInstructionTemplate: strings.TrimSpace(in.DefaultInstructionTemplate),
		instructionTemplates:       tpls,
	}}, nil
}

func validateLadder(ls []kernel.ThinkingLevel) error {
	if len(ls) == 0 {
		return fmt.Errorf("empty ladder")
	}
	for _, l := range ls {
		if l.Rank() < 0 {
			return fmt.Errorf("unknown thinking level %q", l)
		}
	}
	return nil
}

// BuiltinModels returns a copy of the bundle's built-in catalog entries.
func (b ModelBundle) BuiltinModels() []BuiltinModel {
	return slices.Clone(b.resolved().catalog)
}

// BuiltinModelByID looks up a built-in catalog entry by id in b.
func (b ModelBundle) BuiltinModelByID(id string) (BuiltinModel, bool) {
	k := strings.ToLower(strings.TrimSpace(id))
	if k == "" {
		return BuiltinModel{}, false
	}
	m, ok := b.resolved().catalogByID[k]
	return m, ok
}

func normalizeModelMatchKey(modelID string) string {
	m := strings.ToLower(strings.TrimSpace(modelID))
	return m[strings.LastIndex(m, "/")+1:]
}

// OfficialInstructionsTemplateFor returns the recommended supplemental
// instructions template for a model and whether it came from the universal
// default template rather than a model-specific pattern.
func (b ModelBundle) OfficialInstructionsTemplateFor(modelID, referenceModel string) (template string, isDefault bool) {
	d := b.resolved()
	key := normalizeModelMatchKey(modelID)
	ref := normalizeModelMatchKey(referenceModel)
	if key != "" {
		for _, t := range d.instructionTemplates {
			if t.match.MatchString(key) {
				return t.template, false
			}
		}
	}
	if ref != "" {
		for _, t := range d.instructionTemplates {
			if t.match.MatchString(ref) {
				return t.template, false
			}
		}
	}
	if d.defaultInstructionTemplate != "" {
		return d.defaultInstructionTemplate, true
	}
	return "", false
}
