package domain

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
)

// ImageSizeSpec constrains canonical (aspect_ratio, resolution) -> "WxH"
// conversion for wire protocols that accept pixel dimensions.
type ImageSizeSpec struct {
	Step              int               `json:"step,omitempty"`
	MinEdge           int               `json:"min_edge,omitempty"`
	MaxEdge           int               `json:"max_edge,omitempty"`
	MinPixels         int               `json:"min_pixels,omitempty"`
	MaxPixels         int               `json:"max_pixels,omitempty"`
	Presets           map[string]string `json:"presets,omitempty"`
	AcceptsTierString bool              `json:"accepts_tier_string,omitempty"`
}

func (s *ImageSizeSpec) clone() *ImageSizeSpec {
	if s == nil {
		return nil
	}
	cp := *s
	cp.Presets = maps.Clone(s.Presets)
	return &cp
}

func (s *ImageSizeSpec) validate() error {
	if s == nil {
		return nil
	}
	if s.Step < 0 || s.MinEdge < 0 || s.MaxEdge < 0 || s.MinPixels < 0 || s.MaxPixels < 0 {
		return fmt.Errorf("%w: negative image size spec bound", ErrInvalidCapabilities)
	}
	if s.MinEdge > 0 && s.MaxEdge > 0 && s.MinEdge > s.MaxEdge {
		return fmt.Errorf("%w: image min_edge exceeds max_edge", ErrInvalidCapabilities)
	}
	if s.MinPixels > 0 && s.MaxPixels > 0 && s.MinPixels > s.MaxPixels {
		return fmt.Errorf("%w: image min_pixels exceeds max_pixels", ErrInvalidCapabilities)
	}
	return nil
}

// ImageCapabilities declares what an image-producing model (Out contains
// "image") accepts and produces. Public JSON fields align with the catalog API;
// internal wire-shaping hints are omitted from JSON.
type ImageCapabilities struct {
	AspectRatios       []string       `json:"aspect_ratios,omitempty"`
	Resolutions        []string       `json:"resolutions,omitempty"`
	Qualities          []string       `json:"qualities,omitempty"`
	Backgrounds        []string       `json:"backgrounds,omitempty"`
	MaxN               int            `json:"max_n,omitempty"`
	MaxInputImages     int            `json:"max_input_images,omitempty"`
	MaxInputImageBytes int            `json:"-"`
	OmitOutputFormat   bool           `json:"-"`
	SizeSpec           *ImageSizeSpec `json:"-"`
}

// Clone returns a deep copy of c, or nil when c is nil.
func (c *ImageCapabilities) Clone() *ImageCapabilities {
	if c == nil {
		return nil
	}
	cp := *c
	cp.AspectRatios = slices.Clone(c.AspectRatios)
	cp.Resolutions = slices.Clone(c.Resolutions)
	cp.Qualities = slices.Clone(c.Qualities)
	cp.Backgrounds = slices.Clone(c.Backgrounds)
	cp.SizeSpec = c.SizeSpec.clone()
	return &cp
}

func (c *ImageCapabilities) validate() error {
	if c == nil {
		return nil
	}
	if c.MaxN < 0 || c.MaxN > 10 {
		return fmt.Errorf("%w: image max_n %d out of range", ErrInvalidCapabilities, c.MaxN)
	}
	if c.MaxInputImages < 0 {
		return fmt.Errorf("%w: image max_input_images must not be negative", ErrInvalidCapabilities)
	}
	for _, r := range c.AspectRatios {
		if _, _, ok := parseRatio(r); !ok {
			return fmt.Errorf("%w: invalid aspect ratio %q", ErrInvalidCapabilities, r)
		}
	}
	for _, res := range c.Resolutions {
		if !slices.Contains(knownResolutions, res) {
			return fmt.Errorf("%w: invalid resolution %q", ErrInvalidCapabilities, res)
		}
	}
	for _, q := range c.Qualities {
		if !slices.Contains(knownQualities, q) {
			return fmt.Errorf("%w: invalid quality %q", ErrInvalidCapabilities, q)
		}
	}
	for _, bg := range c.Backgrounds {
		if !slices.Contains(knownBackgrounds, bg) {
			return fmt.Errorf("%w: invalid background %q", ErrInvalidCapabilities, bg)
		}
	}
	return c.SizeSpec.validate()
}

// ImageParams aliases kernel.ImageParams so callers across layers share one
// canonical value type without conversion boilerplate.
type ImageParams = kernel.ImageParams

// ValidateImageParams validates p strictly against caps without silent
// downgrade. Zero ImageParams are always valid (even on non-image models).
func ValidateImageParams(p ImageParams, caps *ImageCapabilities) error {
	if p.IsZero() {
		return nil
	}
	if caps == nil {
		return fmt.Errorf("%w: model does not support image generation parameters", ErrInvalidImageParams)
	}
	if p.AspectRatio != "" && !slices.Contains(caps.AspectRatios, p.AspectRatio) {
		return fmt.Errorf("%w: unsupported aspect_ratio %q", ErrInvalidImageParams, p.AspectRatio)
	}
	if p.Resolution != "" && !slices.Contains(caps.Resolutions, p.Resolution) {
		return fmt.Errorf("%w: unsupported resolution %q", ErrInvalidImageParams, p.Resolution)
	}
	if p.Quality != "" && !slices.Contains(caps.Qualities, p.Quality) {
		return fmt.Errorf("%w: unsupported quality %q", ErrInvalidImageParams, p.Quality)
	}
	if p.Background != "" && !slices.Contains(caps.Backgrounds, p.Background) {
		return fmt.Errorf("%w: unsupported background %q", ErrInvalidImageParams, p.Background)
	}
	if p.N != 0 {
		maxN := caps.MaxN
		if maxN <= 0 {
			maxN = 1
		}
		if p.N < 1 || p.N > maxN {
			return fmt.Errorf("%w: n=%d out of range [1, %d]", ErrInvalidImageParams, p.N, maxN)
		}
	}
	return nil
}

var (
	knownResolutions = []string{"1K", "2K", "4K"}
	knownQualities   = []string{"low", "medium", "high", "xhigh", "max"}
	knownBackgrounds = []string{"opaque", "transparent"}
)

// baseSizes maps canonical aspect ratios to {1K, 2K, 4K} pixel dimensions
// (multiples of 16, each 1K >= 921,600 px, 4K <= 3840 edge).
var baseSizes = map[string][3][2]int{
	"1:1":  {{1024, 1024}, {2048, 2048}, {3072, 3072}},
	"3:2":  {{1536, 1024}, {2496, 1664}, {3648, 2432}},
	"2:3":  {{1024, 1536}, {1664, 2496}, {2432, 3648}},
	"4:3":  {{1280, 960}, {2304, 1728}, {3584, 2688}},
	"3:4":  {{960, 1280}, {1728, 2304}, {2688, 3584}},
	"16:9": {{1344, 768}, {2560, 1440}, {3840, 2160}},
	"9:16": {{768, 1344}, {1440, 2560}, {2160, 3840}},
	"4:5":  {{960, 1200}, {1792, 2240}, {2688, 3360}},
	"5:4":  {{1200, 960}, {2240, 1792}, {3360, 2688}},
	"21:9": {{1536, 640}, {3072, 1280}, {3840, 1600}},
}

// ResolveWireSize deterministically translates canonical (AspectRatio,
// Resolution) into a wire "WxH" (or tier string when SizeSpec permits) for
// pixel-sized pure-image protocols. Returns "" when both are unset.
func ResolveWireSize(p ImageParams, caps *ImageCapabilities) string {
	ratio, res := p.AspectRatio, p.Resolution
	if ratio == "" && res == "" {
		return ""
	}
	var spec *ImageSizeSpec
	if caps != nil {
		spec = caps.SizeSpec
	}
	if ratio == "" {
		if spec != nil && spec.AcceptsTierString {
			return res
		}
		ratio = "1:1"
	}
	if spec != nil && len(spec.Presets) > 0 {
		if res != "" {
			if exact, ok := spec.Presets[ratio+"@"+res]; ok {
				return exact
			}
		}
		if res == "" || caps == nil || len(caps.Resolutions) <= 1 {
			if exact, ok := spec.Presets[ratio]; ok {
				return exact
			}
		}
	}
	tierIdx := resolutionIndex(res)
	w, h, ok := lookupBaseSize(ratio, tierIdx)
	if !ok {
		return ""
	}
	w, h = clampSize(w, h, spec)
	return fmt.Sprintf("%dx%d", w, h)
}

func resolutionIndex(res string) int {
	switch res {
	case "2K":
		return 1
	case "4K":
		return 2
	default:
		return 0
	}
}

func lookupBaseSize(ratio string, tierIdx int) (int, int, bool) {
	if row, ok := baseSizes[ratio]; ok {
		return row[tierIdx][0], row[tierIdx][1], true
	}
	rw, rh, ok := parseRatio(ratio)
	if !ok {
		return 0, 0, false
	}
	areas := [3]float64{1024 * 1024, 2048 * 2048, 3072 * 3072}
	ar := float64(rw) / float64(rh)
	w := int(math.Round(math.Sqrt(areas[tierIdx] * ar)))
	h := int(math.Round(math.Sqrt(areas[tierIdx] / ar)))
	return max(w, 16), max(h, 16), true
}

func clampSize(w, h int, spec *ImageSizeSpec) (int, int) {
	step := 16
	if spec != nil && spec.Step > 0 {
		step = spec.Step
	}
	if spec != nil {
		if spec.MaxEdge > 0 && max(w, h) > spec.MaxEdge {
			scale := float64(spec.MaxEdge) / float64(max(w, h))
			w = int(math.Round(float64(w) * scale))
			h = int(math.Round(float64(h) * scale))
		}
		if spec.MaxPixels > 0 && w*h > spec.MaxPixels {
			scale := math.Sqrt(float64(spec.MaxPixels) / float64(w*h))
			w = int(math.Floor(float64(w) * scale))
			h = int(math.Floor(float64(h) * scale))
		}
		if spec.MinEdge > 0 && min(w, h) < spec.MinEdge {
			scale := float64(spec.MinEdge) / float64(min(w, h))
			w = int(math.Ceil(float64(w) * scale))
			h = int(math.Ceil(float64(h) * scale))
		}
		if spec.MinPixels > 0 && w*h < spec.MinPixels {
			scale := math.Sqrt(float64(spec.MinPixels) / float64(w*h))
			w = int(math.Ceil(float64(w) * scale))
			h = int(math.Ceil(float64(h) * scale))
		}
	}
	w = max(roundToStep(w, step), step)
	h = max(roundToStep(h, step), step)
	if spec != nil {
		if spec.MaxEdge > 0 {
			for w > spec.MaxEdge && w > step {
				w -= step
			}
			for h > spec.MaxEdge && h > step {
				h -= step
			}
		}
		if spec.MaxPixels > 0 {
			for w*h > spec.MaxPixels && max(w, h) > step {
				if w >= h {
					w -= step
				} else {
					h -= step
				}
			}
		}
		if spec.MinEdge > 0 {
			for w < spec.MinEdge && (spec.MaxEdge == 0 || w+step <= spec.MaxEdge) {
				w += step
			}
			for h < spec.MinEdge && (spec.MaxEdge == 0 || h+step <= spec.MaxEdge) {
				h += step
			}
		}
	}
	return w, h
}

func roundToStep(v, step int) int {
	return ((v + step/2) / step) * step
}

func parseRatio(s string) (int, int, bool) {
	a, b, ok := strings.Cut(s, ":")
	if !ok || a == "" || b == "" {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(a)
	h, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

// officialImageSpec holds the read-time official capability overlay for a
// built-in image-producing catalog model key.
type officialImageSpec struct {
	modalities    Modalities
	supportsTools bool
	image         ImageCapabilities
}

func (b ModelBundle) lookupOfficialImage(clientKey string) (officialImageSpec, bool) {
	k := strings.ToLower(strings.TrimSpace(clientKey))
	if i := strings.LastIndex(k, "/"); i >= 0 {
		k = k[i+1:]
	}
	spec, ok := b.resolved().imageSpecs[k]
	return spec, ok
}

func defaultImageCapabilities(caps Capabilities) *ImageCapabilities {
	if !caps.OutputsImage() {
		return nil
	}
	maxIn := 0
	if caps.AcceptsImage() {
		maxIn = 4
	}
	return &ImageCapabilities{
		AspectRatios:   []string{"1:1", "16:9", "9:16", "4:3", "3:4"},
		MaxN:           1,
		MaxInputImages: maxIn,
	}
}

// EffectiveCapabilities overlays official built-in image model capabilities
// from b onto stored caps at read time so existing catalogs (for instance
// legacy multimodal image rows stored with Out=["text"]) gain accurate
// Modalities, SupportsTools and Image capabilities with zero DB migration.
func (b ModelBundle) EffectiveCapabilities(clientKey string, caps Capabilities) Capabilities {
	out := caps.clone()
	if spec, ok := b.lookupOfficialImage(clientKey); ok {
		if !out.OutputsImage() {
			out.Modalities.Out = slices.Clone(spec.modalities.Out)
		}
		if len(out.Modalities.In) == 0 && len(spec.modalities.In) > 0 {
			out.Modalities.In = slices.Clone(spec.modalities.In)
		}
		if out.SupportsTools == nil {
			v := spec.supportsTools
			out.SupportsTools = &v
		}
		if out.Image == nil {
			out.Image = spec.image.Clone()
		}
	} else {
		if out.SupportsTools == nil {
			v := out.OutputsText()
			out.SupportsTools = &v
		}
		if out.OutputsImage() && out.Image == nil {
			out.Image = defaultImageCapabilities(out)
		}
	}
	if !out.OutputsText() {
		out.Thinking = ThinkingSupport{}
	}
	return out
}
