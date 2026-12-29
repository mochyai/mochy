package domain

import (
	"errors"
	"testing"
	"time"
)

func intPtr(v int) *int    { return &v }
func boolPtr(v bool) *bool { return &v }

func TestDefaultRoutingPolicy(t *testing.T) {
	got := DefaultRoutingPolicy()
	want := RoutingPolicy{
		StickyTTL:         5 * time.Minute,
		SlowTTFT:          60 * time.Second,
		SlowTTFTAuto:      false,
		FirstFrameTimeout: 300 * time.Second,
	}
	if got != want {
		t.Fatalf("DefaultRoutingPolicy = %+v, want %+v", got, want)
	}
	if err := ValidateRoutingOverrides(RoutingOverrides{
		StickyTTLSec:         intPtr(int(got.StickyTTL / time.Second)),
		SlowTTFTSec:          intPtr(int(got.SlowTTFT / time.Second)),
		FirstFrameTimeoutSec: intPtr(int(got.FirstFrameTimeout / time.Second)),
	}); err != nil {
		t.Fatalf("ValidateRoutingOverrides(default): %v", err)
	}
}

func TestValidateRoutingOverrides(t *testing.T) {
	tests := []struct {
		name string
		ov   RoutingOverrides
		ok   bool
	}{
		{"empty clears", RoutingOverrides{}, true},
		{"explicit zeros disable", RoutingOverrides{StickyTTLSec: intPtr(0), SlowTTFTSec: intPtr(0), SlowTTFTAuto: boolPtr(false), FirstFrameTimeoutSec: intPtr(0)}, true},
		{"valid bounds", RoutingOverrides{StickyTTLSec: intPtr(30), SlowTTFTSec: intPtr(5), SlowTTFTAuto: boolPtr(true), FirstFrameTimeoutSec: intPtr(10)}, true},
		{"max bounds", RoutingOverrides{StickyTTLSec: intPtr(86400), SlowTTFTSec: intPtr(600), FirstFrameTimeoutSec: intPtr(1800)}, true},
		{"single slow valid on its own", RoutingOverrides{SlowTTFTSec: intPtr(300)}, true},
		{"single hard valid on its own", RoutingOverrides{FirstFrameTimeoutSec: intPtr(15)}, true},
		{"sticky out of range low", RoutingOverrides{StickyTTLSec: intPtr(29)}, false},
		{"sticky negative", RoutingOverrides{StickyTTLSec: intPtr(-1)}, false},
		{"sticky out of range high", RoutingOverrides{StickyTTLSec: intPtr(86401)}, false},
		{"slow out of range low", RoutingOverrides{SlowTTFTSec: intPtr(4)}, false},
		{"slow out of range high", RoutingOverrides{SlowTTFTSec: intPtr(601)}, false},
		{"hard out of range low", RoutingOverrides{FirstFrameTimeoutSec: intPtr(9)}, false},
		{"hard out of range high", RoutingOverrides{FirstFrameTimeoutSec: intPtr(1801)}, false},
		{"same layer equal", RoutingOverrides{SlowTTFTSec: intPtr(20), FirstFrameTimeoutSec: intPtr(20)}, false},
		{"same layer hard below slow", RoutingOverrides{SlowTTFTSec: intPtr(30), FirstFrameTimeoutSec: intPtr(20)}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateRoutingOverrides(tt.ov)
			if tt.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.ok && !errors.Is(err, ErrInvalidRoutingPolicy) {
				t.Fatalf("err = %v, want ErrInvalidRoutingPolicy", err)
			}
		})
	}
}

func TestApplyRoutingOverrides(t *testing.T) {
	base := DefaultRoutingPolicy()

	t.Run("empty preserves base", func(t *testing.T) {
		if got := ApplyRoutingOverrides(base, RoutingOverrides{}); got != base {
			t.Fatalf("got %+v, want %+v", got, base)
		}
	})

	t.Run("zero explicitly disables", func(t *testing.T) {
		got := ApplyRoutingOverrides(base, RoutingOverrides{
			StickyTTLSec:         intPtr(0),
			SlowTTFTSec:          intPtr(0),
			SlowTTFTAuto:         boolPtr(true),
			FirstFrameTimeoutSec: intPtr(0),
		})
		want := RoutingPolicy{StickyTTL: 0, SlowTTFT: 0, SlowTTFTAuto: true, FirstFrameTimeout: 0}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("cross-layer conflict disables slow TTFT in favor of hard timeout", func(t *testing.T) {
		// Channel raises slow_ttft_sec to >= inherited first_frame_timeout_sec (300s).
		got := ApplyRoutingOverrides(base, RoutingOverrides{SlowTTFTSec: intPtr(300)})
		if got.SlowTTFT != 0 || got.FirstFrameTimeout != 300*time.Second {
			t.Fatalf("slow >= hard: got %+v, want SlowTTFT=0 and FirstFrameTimeout=300s", got)
		}
		// Channel lowers first_frame_timeout_sec to <= inherited slow_ttft_sec (60s).
		got = ApplyRoutingOverrides(base, RoutingOverrides{FirstFrameTimeoutSec: intPtr(45)})
		if got.SlowTTFT != 0 || got.FirstFrameTimeout != 45*time.Second {
			t.Fatalf("hard <= slow: got %+v, want SlowTTFT=0 and FirstFrameTimeout=45s", got)
		}
	})

	t.Run("disabling hard timeout keeps high slow TTFT", func(t *testing.T) {
		got := ApplyRoutingOverrides(base, RoutingOverrides{SlowTTFTSec: intPtr(300), FirstFrameTimeoutSec: intPtr(0)})
		if got.SlowTTFT != 300*time.Second || got.FirstFrameTimeout != 0 {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestMergeUserRoutingOverrides(t *testing.T) {
	if _, err := MergeUserRoutingOverrides(RoutingOverrides{}, RoutingOverrides{}); !errors.Is(err, ErrInvalidRoutingPolicy) {
		t.Fatalf("empty patch: err = %v, want ErrInvalidRoutingPolicy", err)
	}

	// Patch lowering hard timeout below default slow_ttft (60s) is rejected.
	if _, err := MergeUserRoutingOverrides(RoutingOverrides{}, RoutingOverrides{FirstFrameTimeoutSec: intPtr(45)}); !errors.Is(err, ErrInvalidRoutingPolicy) {
		t.Fatalf("hard below default slow: err = %v, want ErrInvalidRoutingPolicy", err)
	}

	// Patch raising slow_ttft to default hard timeout (300s) is rejected.
	if _, err := MergeUserRoutingOverrides(RoutingOverrides{}, RoutingOverrides{SlowTTFTSec: intPtr(300)}); !errors.Is(err, ErrInvalidRoutingPolicy) {
		t.Fatalf("slow >= default hard: err = %v, want ErrInvalidRoutingPolicy", err)
	}

	// Valid incremental patches merge cleanly.
	cur, err := MergeUserRoutingOverrides(RoutingOverrides{}, RoutingOverrides{StickyTTLSec: intPtr(1800), SlowTTFTAuto: boolPtr(true)})
	if err != nil {
		t.Fatalf("first merge: %v", err)
	}
	eff := ApplyRoutingOverrides(DefaultRoutingPolicy(), cur)
	if eff.StickyTTL != 30*time.Minute || !eff.SlowTTFTAuto || eff.SlowTTFT != 60*time.Second || eff.FirstFrameTimeout != 300*time.Second {
		t.Fatalf("first eff = %+v", eff)
	}
	cur, err = MergeUserRoutingOverrides(cur, RoutingOverrides{SlowTTFTSec: intPtr(10), FirstFrameTimeoutSec: intPtr(15)})
	if err != nil {
		t.Fatalf("second merge: %v", err)
	}
	eff = ApplyRoutingOverrides(DefaultRoutingPolicy(), cur)
	if eff.StickyTTL != 30*time.Minute || !eff.SlowTTFTAuto || eff.SlowTTFT != 10*time.Second || eff.FirstFrameTimeout != 15*time.Second {
		t.Fatalf("second eff = %+v", eff)
	}
	// Raising slow_ttft to stored hard timeout (15s) fails.
	if _, err := MergeUserRoutingOverrides(cur, RoutingOverrides{SlowTTFTSec: intPtr(15)}); !errors.Is(err, ErrInvalidRoutingPolicy) {
		t.Fatalf("slow >= stored hard: err = %v, want ErrInvalidRoutingPolicy", err)
	}
	// Disabling slow_ttft allows a small hard timeout; disabling hard timeout allows a high slow_ttft.
	if _, err := MergeUserRoutingOverrides(RoutingOverrides{}, RoutingOverrides{SlowTTFTSec: intPtr(0), FirstFrameTimeoutSec: intPtr(10)}); err != nil {
		t.Fatalf("slow disabled hard small: %v", err)
	}
	if _, err := MergeUserRoutingOverrides(RoutingOverrides{}, RoutingOverrides{SlowTTFTSec: intPtr(600), FirstFrameTimeoutSec: intPtr(0)}); err != nil {
		t.Fatalf("hard disabled slow high: %v", err)
	}
	// Legacy stored override with only first_frame_timeout_sec <= new defaultSlowTTFTSec (60s):
	// updating unrelated fields preserves runtime disabled SlowTTFT instead of failing.
	legacyCur := RoutingOverrides{FirstFrameTimeoutSec: intPtr(60)}
	mergedLegacy, err := MergeUserRoutingOverrides(legacyCur, RoutingOverrides{StickyTTLSec: intPtr(900)})
	if err != nil {
		t.Fatalf("legacy 60s override + sticky patch: %v", err)
	}
	effLegacy := ApplyRoutingOverrides(DefaultRoutingPolicy(), mergedLegacy)
	if effLegacy.StickyTTL != 15*time.Minute || effLegacy.SlowTTFT != 0 || effLegacy.FirstFrameTimeout != 60*time.Second {
		t.Fatalf("legacy effective = %+v", effLegacy)
	}
}

func TestChannelRoutingOverridesAndSnapshot(t *testing.T) {
	c, err := NewChannel("ch_1", alice, "n", "https://api.example.com/v1", FormatOpenAI, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !c.RoutingOverrides().Empty() {
		t.Fatalf("fresh channel should have empty overrides")
	}

	ttl := 900
	if err := c.SetRoutingOverrides(RoutingOverrides{StickyTTLSec: &ttl, SlowTTFTAuto: boolPtr(true)}); err != nil {
		t.Fatalf("SetRoutingOverrides: %v", err)
	}
	// Mutating caller's pointer does not affect stored overrides.
	ttl = 10
	got := c.RoutingOverrides()
	if got.StickyTTLSec == nil || *got.StickyTTLSec != 900 || got.SlowTTFTAuto == nil || !*got.SlowTTFTAuto {
		t.Fatalf("stored overrides = %+v", got)
	}

	// Snapshot / restore round-trip preserves overrides without aliasing.
	snap := c.Snapshot()
	restored := RestoreChannel(snap)
	if restored.RoutingOverrides().StickyTTLSec == nil || *restored.RoutingOverrides().StickyTTLSec != 900 {
		t.Fatalf("restored overrides = %+v", restored.RoutingOverrides())
	}

	// Invalid overrides leave channel untouched.
	if err := c.SetRoutingOverrides(RoutingOverrides{StickyTTLSec: intPtr(10)}); !errors.Is(err, ErrInvalidRoutingPolicy) {
		t.Fatalf("invalid override: %v, want ErrInvalidRoutingPolicy", err)
	}
	if c.RoutingOverrides().StickyTTLSec == nil || *c.RoutingOverrides().StickyTTLSec != 900 {
		t.Fatalf("channel changed on error: %+v", c.RoutingOverrides())
	}

	// Empty overrides clear them.
	if err := c.SetRoutingOverrides(RoutingOverrides{}); err != nil {
		t.Fatalf("clear overrides: %v", err)
	}
	if !c.RoutingOverrides().Empty() {
		t.Fatalf("expected empty overrides after clear, got %+v", c.RoutingOverrides())
	}

	// Deleted channel rejects updates.
	c.Delete()
	if err := c.SetRoutingOverrides(RoutingOverrides{StickyTTLSec: intPtr(600)}); !errors.Is(err, ErrChannelDeleted) {
		t.Fatalf("deleted channel: %v, want ErrChannelDeleted", err)
	}
}

func TestResolveWithGroupsSetsCandidatePolicy(t *testing.T) {
	m, err := NewCatalogModel("m", alice, "n", thinkingCaps)
	if err != nil {
		t.Fatal(err)
	}
	direct, err := NewChannel("ch_direct", alice, "d", "https://api.example.com/v1", FormatOpenAI, server, sealed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := direct.SetRoutingOverrides(RoutingOverrides{StickyTTLSec: intPtr(1800), SlowTTFTSec: intPtr(45)}); err != nil {
		t.Fatal(err)
	}
	if err := m.Bind(ModelBinding{Channel: direct.ID(), Upstream: "up-d"}, alice); err != nil {
		t.Fatal(err)
	}

	userPolicy := RoutingPolicy{
		StickyTTL:         10 * time.Minute,
		SlowTTFT:          15 * time.Second,
		SlowTTFTAuto:      true,
		FirstFrameTimeout: 90 * time.Second,
	}
	groupBinding := ModelBinding{Channel: "managed:agg", Upstream: "m"}
	groups := map[BindingRef]*SourceRoute{
		groupBinding.Ref(): {
			Name:     "Aggregate",
			Model:    "m",
			Location: server,
			Candidates: []Candidate{{
				Channel: "src_1", Upstream: "m", Location: server, Policy: userPolicy,
			}},
		},
	}

	r, err := ResolveWithGroups(EmbeddedModelBundle(), m, map[ChannelID]*Channel{direct.ID(): direct},
		[]ChannelID{groupBinding.Channel, direct.ID()}, []ModelBinding{groupBinding},
		map[Location]Readiness{server: {Ready: true}}, "alice", "", groups, userPolicy)
	if err != nil {
		t.Fatalf("ResolveWithGroups: %v", err)
	}
	if len(r.Candidates) != 2 {
		t.Fatalf("got %d candidates, want 2", len(r.Candidates))
	}

	// Aggregate group candidate inherits userPolicy directly.
	if got := r.Candidates[0].Policy; got != userPolicy {
		t.Fatalf("group candidate policy = %+v, want %+v", got, userPolicy)
	}

	// Direct candidate merges per-channel overrides on top of userPolicy.
	wantDirect := RoutingPolicy{
		StickyTTL:         30 * time.Minute,
		SlowTTFT:          45 * time.Second,
		SlowTTFTAuto:      true,
		FirstFrameTimeout: 90 * time.Second,
	}
	if got := r.Candidates[1].Policy; got != wantDirect {
		t.Fatalf("direct candidate policy = %+v, want %+v", got, wantDirect)
	}
}
