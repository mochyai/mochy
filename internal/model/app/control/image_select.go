package control

import (
	"fmt"
	"strings"
)

// ImageModelFailureKind classifies why image model resolution failed.
type ImageModelFailureKind string

const (
	ImageFailureNone            ImageModelFailureKind = ""
	ImageFailureCallNotFound    ImageModelFailureKind = "call_not_found"
	ImageFailureCallNotImage    ImageModelFailureKind = "call_not_image"
	ImageFailureCallUnavailable ImageModelFailureKind = "call_unavailable"
	ImageFailureRunNotFound     ImageModelFailureKind = "run_not_found"
	ImageFailureRunNotImage     ImageModelFailureKind = "run_not_image"
	ImageFailureNoneAvailable   ImageModelFailureKind = "none_available"
)

// ImageModelResolution is the outcome of resolving the image generation model
// across call override, run selection, owner global default, and auto fallback.
type ImageModelResolution struct {
	Entry     *ModelEntry
	Failure   ImageModelFailureKind
	Requested string
	Available []ModelEntry
}

// ModelDisplayKey is e's client key when set, falling back to its catalog ID.
func ModelDisplayKey(e *ModelEntry) string {
	if e == nil {
		return ""
	}
	if e.Key != "" {
		return e.Key
	}
	return string(e.ID)
}

// AvailableImageModels returns the catalog entries that output images and have
// an available channel, preserving catalog order.
func AvailableImageModels(entries []ModelEntry) []ModelEntry {
	var out []ModelEntry
	for _, e := range entries {
		if e.Available && e.Caps.OutputsImage() {
			out = append(out, e)
		}
	}
	return out
}

// validateDefaultImageModel validates ref for model_settings.default_image_model
// and returns the canonical client key (or catalog ID if keyless). An empty ref
// clears the setting.
func validateDefaultImageModel(entries []ModelEntry, ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", nil
	}
	entry := FindModel(entries, trimmed)
	if entry == nil || !entry.Caps.OutputsImage() {
		return "", fmt.Errorf("%w: default_image_model %q is not an image-capable model in catalog", ErrInvalid, trimmed)
	}
	return ModelDisplayKey(entry), nil
}

// ResolveImageModel selects the image model for a generate_image call in order:
//  1. callModel (explicit tool argument — errors rather than falling back)
//  2. runModel (session/preset ImageModel — errors if missing or non-image)
//  3. globalDefault (owner default_image_model when present, image-capable and available)
//  4. first available image-capable model in catalog order
func ResolveImageModel(entries []ModelEntry, callModel, runModel, globalDefault string) ImageModelResolution {
	avail := AvailableImageModels(entries)

	if ref := strings.TrimSpace(callModel); ref != "" {
		entry := FindModel(entries, ref)
		if entry == nil {
			return ImageModelResolution{Failure: ImageFailureCallNotFound, Requested: ref, Available: avail}
		}
		if !entry.Caps.OutputsImage() {
			return ImageModelResolution{Failure: ImageFailureCallNotImage, Requested: ModelDisplayKey(entry), Available: avail}
		}
		if !entry.Available {
			return ImageModelResolution{Failure: ImageFailureCallUnavailable, Requested: ModelDisplayKey(entry), Available: avail}
		}
		cp := *entry
		return ImageModelResolution{Entry: &cp, Available: avail}
	}

	if ref := strings.TrimSpace(runModel); ref != "" {
		entry := FindModel(entries, ref)
		if entry == nil {
			return ImageModelResolution{Failure: ImageFailureRunNotFound, Requested: ref, Available: avail}
		}
		if !entry.Caps.OutputsImage() {
			return ImageModelResolution{Failure: ImageFailureRunNotImage, Requested: ModelDisplayKey(entry), Available: avail}
		}
		cp := *entry
		return ImageModelResolution{Entry: &cp, Available: avail}
	}

	if ref := strings.TrimSpace(globalDefault); ref != "" {
		if entry := FindModel(entries, ref); entry != nil && entry.Caps.OutputsImage() && entry.Available {
			cp := *entry
			return ImageModelResolution{Entry: &cp, Available: avail}
		}
	}

	if len(avail) > 0 {
		cp := avail[0]
		return ImageModelResolution{Entry: &cp, Available: avail}
	}

	return ImageModelResolution{Failure: ImageFailureNoneAvailable, Available: avail}
}
