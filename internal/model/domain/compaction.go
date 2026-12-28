package domain

import "fmt"

// Constants for the automatic compaction threshold formula:
//
//	T_auto(W) = min(floor(0.85*W), W - CompactionPromptTokens - O_reserve, floor(W*C_max/(W+C_max)))
//
// where O_reserve = min(maxOutput, CompactionOutputReserveMax, floor(0.25*W))
// (skipping maxOutput when unknown/<= 0).
const (
	CompactionPromptTokens     = 2_000
	CompactionOutputReserveMax = 24_000
	CompactionCeiling          = 820_000
)

// CompactionMode selects how a model's proactive compaction threshold is chosen.
type CompactionMode string

const (
	CompactionModeSweet  CompactionMode = "sweet"
	CompactionModeFull   CompactionMode = "full"
	CompactionModeCustom CompactionMode = "custom"
)

// NormalizedCompactionMode returns mode when recognized; otherwise an empty
// legacy mode normalizes to custom when threshold > 0 and sweet when 0.
func NormalizedCompactionMode(mode CompactionMode, threshold int) CompactionMode {
	switch mode {
	case CompactionModeSweet, CompactionModeFull, CompactionModeCustom:
		return mode
	default:
		if threshold > 0 {
			return CompactionModeCustom
		}
		return CompactionModeSweet
	}
}

// NormalizeCompaction validates and normalizes (mode, threshold) against a
// model's context window (0 means unknown). Sweet and full modes always store
// threshold 0 so previous server versions remain rollback-compatible.
func NormalizeCompaction(mode CompactionMode, threshold, window int) (CompactionMode, int, error) {
	switch mode {
	case "":
		if err := ValidateCompactionThreshold(threshold, window); err != nil {
			return "", 0, err
		}
		if threshold > 0 {
			return CompactionModeCustom, threshold, nil
		}
		return CompactionModeSweet, 0, nil
	case CompactionModeSweet, CompactionModeFull:
		if threshold < 0 {
			return "", 0, fmt.Errorf("%w: %d", ErrInvalidCompactionThreshold, threshold)
		}
		return mode, 0, nil
	case CompactionModeCustom:
		if threshold <= 0 {
			return "", 0, fmt.Errorf("%w: custom mode requires positive threshold", ErrInvalidCompactionThreshold)
		}
		if err := ValidateCompactionThreshold(threshold, window); err != nil {
			return "", 0, err
		}
		return CompactionModeCustom, threshold, nil
	default:
		return "", 0, fmt.Errorf("%w: unknown compaction mode %q", ErrInvalidCompactionThreshold, mode)
	}
}

// ValidateCompactionThreshold checks a per-model compaction threshold override
// against the model's known context window (0 means unknown). 0 means automatic
// (always valid); negative values are invalid; a positive override cannot
// exceed a known context window.
func ValidateCompactionThreshold(threshold, window int) error {
	if threshold < 0 {
		return fmt.Errorf("%w: %d", ErrInvalidCompactionThreshold, threshold)
	}
	if threshold > 0 && window > 0 && threshold > window {
		return fmt.Errorf("%w: %d exceeds context window %d", ErrInvalidCompactionThreshold, threshold, window)
	}
	return nil
}

// ResolveCompactionThreshold computes the effective proactive compaction
// threshold in tokens. A positive custom value is used directly (clamped to a
// known window); 0 follows AutoCompactionThreshold(window, maxOutput). 0 output
// means window is unknown and proactive compaction degrades to passive overflow.
func ResolveCompactionThreshold(custom, window, maxOutput int) int {
	if custom > 0 {
		if window > 0 && custom > window {
			return window
		}
		return custom
	}
	return AutoCompactionThreshold(window, maxOutput)
}

func compactionRatioAndHeadroom(w, maxOutput int) (int64, int64) {
	w64 := int64(w)
	ratio := (w64 * 85) / 100

	reserve := min(int64(CompactionOutputReserveMax), w64/4)
	if maxOutput > 0 && int64(maxOutput) < reserve {
		reserve = int64(maxOutput)
	}
	headroom := w64 - int64(CompactionPromptTokens) - reserve
	return ratio, headroom
}

func roundCompactionThreshold(raw int64) int {
	if raw <= 0 {
		return 0
	}
	switch {
	case raw >= 300_000:
		raw = (raw / 5_000) * 5_000
	case raw >= 1_000:
		raw = (raw / 1_000) * 1_000
	}
	return int(raw)
}

// AutoCompactionThreshold computes the automatic proactive compaction threshold
// for a model with real context window w (0 when unknown) and optional probed
// maxOutput (0 when unknown). Values are rounded down to 1K (or 5K for large
// windows yielding >= 300K) to produce clean display and prefill figures.
func AutoCompactionThreshold(w, maxOutput int) int {
	if w <= 0 {
		return 0
	}
	ratio, headroom := compactionRatioAndHeadroom(w, maxOutput)
	w64 := int64(w)
	harmonic := (w64 * int64(CompactionCeiling)) / (w64 + int64(CompactionCeiling))
	return roundCompactionThreshold(min(ratio, headroom, harmonic))
}

// FullCompactionThreshold computes the full-window proactive compaction
// threshold using the same ratio, headroom, and rounding rules as
// AutoCompactionThreshold without the harmonic ceiling cap.
func FullCompactionThreshold(w, maxOutput int) int {
	if w <= 0 {
		return 0
	}
	ratio, headroom := compactionRatioAndHeadroom(w, maxOutput)
	return roundCompactionThreshold(min(ratio, headroom))
}

// SweetCompactionThreshold computes the recommended sweet-spot threshold for a
// model. When the preset declares a sweet spot matching w (or has no declared
// preset window), it uses min(presetSweet, FullCompactionThreshold(w, maxOutput));
// otherwise it falls back to AutoCompactionThreshold(w, maxOutput).
func SweetCompactionThreshold(w, maxOutput, presetWindow, presetSweet int) int {
	if w <= 0 {
		return 0
	}
	if presetSweet > 0 && (presetWindow <= 0 || w == presetWindow) {
		return min(presetSweet, FullCompactionThreshold(w, maxOutput))
	}
	return AutoCompactionThreshold(w, maxOutput)
}

func (b ModelBundle) resolveBuiltinPreset(key, referenceModel string) (BuiltinModel, bool) {
	if m, ok := b.BuiltinModelByID(key); ok {
		return m, true
	}
	if referenceModel != "" {
		return b.BuiltinModelByID(referenceModel)
	}
	return BuiltinModel{}, false
}

// CompactionThresholds computes the sweet-spot, full-window, and effective
// proactive compaction thresholds for a model using b's built-in presets.
func (b ModelBundle) CompactionThresholds(key, referenceModel string, mode CompactionMode, custom, window, maxOutput int) (sweet, full, effective int) {
	var pw, ps int
	if m, ok := b.resolveBuiltinPreset(key, referenceModel); ok {
		pw, ps = m.ContextWindow, m.SweetSpot
	}
	sweet = SweetCompactionThreshold(window, maxOutput, pw, ps)
	full = FullCompactionThreshold(window, maxOutput)
	switch NormalizedCompactionMode(mode, custom) {
	case CompactionModeCustom:
		effective = ResolveCompactionThreshold(custom, window, maxOutput)
	case CompactionModeFull:
		effective = full
	default:
		effective = sweet
	}
	return sweet, full, effective
}
