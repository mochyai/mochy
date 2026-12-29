package domain

import (
	"fmt"
	"time"
)

const (
	defaultStickyTTLSec         = 300
	defaultSlowTTFTSec          = 60
	defaultFirstFrameTimeoutSec = 300

	minStickyTTLSec         = 30
	maxStickyTTLSec         = 86400
	minSlowTTFTSec          = 5
	maxSlowTTFTSec          = 600
	minFirstFrameTimeoutSec = 10
	maxFirstFrameTimeoutSec = 1800
)

// RoutingPolicy is the effective per-channel routing policy after merging
// built-in defaults, user defaults and per-channel overrides. A zero duration
// disables that capability explicitly.
type RoutingPolicy struct {
	StickyTTL         time.Duration
	SlowTTFT          time.Duration
	SlowTTFTAuto      bool
	FirstFrameTimeout time.Duration
}

// RoutingOverrides is the stored and API wire form of partial routing policy
// overrides. A nil field inherits from the layer below; a zero duration
// disables that capability explicitly.
type RoutingOverrides struct {
	StickyTTLSec         *int  `json:"sticky_ttl_sec,omitempty"`
	SlowTTFTSec          *int  `json:"slow_ttft_sec,omitempty"`
	SlowTTFTAuto         *bool `json:"slow_ttft_auto,omitempty"`
	FirstFrameTimeoutSec *int  `json:"first_frame_timeout_sec,omitempty"`
}

// DefaultRoutingPolicy returns the built-in default routing policy.
func DefaultRoutingPolicy() RoutingPolicy {
	return RoutingPolicy{
		StickyTTL:         defaultStickyTTLSec * time.Second,
		SlowTTFT:          defaultSlowTTFTSec * time.Second,
		SlowTTFTAuto:      false,
		FirstFrameTimeout: defaultFirstFrameTimeoutSec * time.Second,
	}
}

// Empty reports whether no override field is set.
func (o RoutingOverrides) Empty() bool {
	return o.StickyTTLSec == nil &&
		o.SlowTTFTSec == nil &&
		o.SlowTTFTAuto == nil &&
		o.FirstFrameTimeoutSec == nil
}

func (o RoutingOverrides) clone() RoutingOverrides {
	var cp RoutingOverrides
	if o.StickyTTLSec != nil {
		v := *o.StickyTTLSec
		cp.StickyTTLSec = &v
	}
	if o.SlowTTFTSec != nil {
		v := *o.SlowTTFTSec
		cp.SlowTTFTSec = &v
	}
	if o.SlowTTFTAuto != nil {
		v := *o.SlowTTFTAuto
		cp.SlowTTFTAuto = &v
	}
	if o.FirstFrameTimeoutSec != nil {
		v := *o.FirstFrameTimeoutSec
		cp.FirstFrameTimeoutSec = &v
	}
	return cp
}

func checkSecRange(name string, v *int, minSec, maxSec int) error {
	if v == nil || *v == 0 {
		return nil
	}
	if *v < minSec || *v > maxSec {
		return fmt.Errorf("%w: %s must be 0 or between %d and %d", ErrInvalidRoutingPolicy, name, minSec, maxSec)
	}
	return nil
}

func secOr(v *int, fallback int) int {
	if v != nil {
		return *v
	}
	return fallback
}

// ValidateRoutingOverrides checks every non-nil field in ov and the same-layer
// constraint when both slow_ttft_sec and first_frame_timeout_sec are positive.
func ValidateRoutingOverrides(ov RoutingOverrides) error {
	if err := checkSecRange("sticky_ttl_sec", ov.StickyTTLSec, minStickyTTLSec, maxStickyTTLSec); err != nil {
		return err
	}
	if err := checkSecRange("slow_ttft_sec", ov.SlowTTFTSec, minSlowTTFTSec, maxSlowTTFTSec); err != nil {
		return err
	}
	if err := checkSecRange("first_frame_timeout_sec", ov.FirstFrameTimeoutSec, minFirstFrameTimeoutSec, maxFirstFrameTimeoutSec); err != nil {
		return err
	}
	if ov.SlowTTFTSec != nil && *ov.SlowTTFTSec > 0 &&
		ov.FirstFrameTimeoutSec != nil && *ov.FirstFrameTimeoutSec > 0 &&
		*ov.FirstFrameTimeoutSec <= *ov.SlowTTFTSec {
		return fmt.Errorf("%w: first_frame_timeout_sec must be greater than slow_ttft_sec", ErrInvalidRoutingPolicy)
	}
	return nil
}

// ValidateUserRoutingPatch checks that a user default routing policy patch is
// non-empty and valid on its own.
func ValidateUserRoutingPatch(patch RoutingOverrides) error {
	if patch.Empty() {
		return fmt.Errorf("%w: at least one field is required", ErrInvalidRoutingPolicy)
	}
	return ValidateRoutingOverrides(patch)
}

// ApplyRoutingOverrides overlays non-nil fields of ov onto base. When a
// cross-layer merge leaves SlowTTFT >= FirstFrameTimeout while both are
// positive, the hard first-frame timeout wins and SlowTTFT is disabled at
// runtime so the slow-TTFT notice does not race the timeout redline.
func ApplyRoutingOverrides(base RoutingPolicy, ov RoutingOverrides) RoutingPolicy {
	out := base
	if ov.StickyTTLSec != nil {
		out.StickyTTL = time.Duration(*ov.StickyTTLSec) * time.Second
	}
	if ov.SlowTTFTSec != nil {
		out.SlowTTFT = time.Duration(*ov.SlowTTFTSec) * time.Second
	}
	if ov.SlowTTFTAuto != nil {
		out.SlowTTFTAuto = *ov.SlowTTFTAuto
	}
	if ov.FirstFrameTimeoutSec != nil {
		out.FirstFrameTimeout = time.Duration(*ov.FirstFrameTimeoutSec) * time.Second
	}
	if out.SlowTTFT > 0 && out.FirstFrameTimeout > 0 && out.SlowTTFT >= out.FirstFrameTimeout {
		out.SlowTTFT = 0
	}
	return out
}

// MergeUserRoutingOverrides overlays a non-empty partial patch onto the user's
// stored overrides and validates the resulting effective policy against
// DefaultRoutingPolicy.
func MergeUserRoutingOverrides(cur, patch RoutingOverrides) (RoutingOverrides, error) {
	if err := ValidateUserRoutingPatch(patch); err != nil {
		return RoutingOverrides{}, err
	}
	next := cur.clone()
	if patch.StickyTTLSec != nil {
		v := *patch.StickyTTLSec
		next.StickyTTLSec = &v
	}
	if patch.SlowTTFTSec != nil {
		v := *patch.SlowTTFTSec
		next.SlowTTFTSec = &v
	}
	if patch.SlowTTFTAuto != nil {
		v := *patch.SlowTTFTAuto
		next.SlowTTFTAuto = &v
	}
	if patch.FirstFrameTimeoutSec != nil {
		v := *patch.FirstFrameTimeoutSec
		next.FirstFrameTimeoutSec = &v
	}
	if patch.SlowTTFTSec == nil && patch.FirstFrameTimeoutSec == nil &&
		next.SlowTTFTSec == nil && next.FirstFrameTimeoutSec != nil &&
		*next.FirstFrameTimeoutSec > 0 && *next.FirstFrameTimeoutSec <= defaultSlowTTFTSec {
		zero := 0
		next.SlowTTFTSec = &zero
	}
	sticky := secOr(next.StickyTTLSec, defaultStickyTTLSec)
	slow := secOr(next.SlowTTFTSec, defaultSlowTTFTSec)
	hard := secOr(next.FirstFrameTimeoutSec, defaultFirstFrameTimeoutSec)
	if err := ValidateRoutingOverrides(RoutingOverrides{
		StickyTTLSec:         &sticky,
		SlowTTFTSec:          &slow,
		FirstFrameTimeoutSec: &hard,
	}); err != nil {
		return RoutingOverrides{}, err
	}
	return next, nil
}
