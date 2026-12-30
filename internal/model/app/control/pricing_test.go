package control

import (
	"math"
	"strings"
	"testing"

	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

func TestCompilePriceUsageAndOfficialView(t *testing.T) {
	p := Price{
		Input:      1.0,
		Cached:     0.1,
		CacheWrite: 1.25,
		Output:     5.0,
		Search:     0.01,
		Tiers: []PriceTier{
			{AboveTokens: 100_000, Input: 2.0, Cached: 0.2, CacheWrite: 2.5, Output: 10.0},
		},
	}

	cp, err := compilePrice(p)
	if err != nil {
		t.Fatalf("compilePrice: %v", err)
	}
	if cp.usage.Input != usagedomain.ToMicro(1.0) || cp.usage.Search != usagedomain.ToMicro(0.01) ||
		len(cp.usage.Tiers) != 1 || cp.usage.Tiers[0].Input != usagedomain.ToMicro(2.0) {
		t.Fatalf("usage = %+v", cp.usage)
	}

	view := cp.base.OfficialView()
	if view.Input != 1.0 || view.Cached != 0.1 || view.CacheWrite != 1.25 || view.Output != 5.0 ||
		view.Search != 0.01 || len(view.Tiers) != 1 || view.Tiers[0].AboveTokens != 100_000 {
		t.Fatalf("OfficialView = %+v", view)
	}

	// Mutating input Tiers slice must not affect compiled copy.
	p.Tiers[0].Input = 99
	if cp.base.Tiers[0].Input != 2.0 {
		t.Fatalf("compiledPrice aliased caller Tiers slice")
	}
}

func TestValidatePriceRejectsInvalid(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    Price
		want string
	}{
		{"negative input", Price{Input: -1}, "invalid price.input"},
		{"NaN search", Price{Search: math.NaN()}, "invalid price.search"},
		{"rate above safe bound", Price{Input: 10_000_001}, "invalid price.input"},
		{"non-ascending tiers", Price{Tiers: []PriceTier{{AboveTokens: 100_000}, {AboveTokens: 100_000}}}, "strictly ascending"},
		{"zero tier threshold", Price{Tiers: []PriceTier{{AboveTokens: 0}}}, "strictly ascending"},
		{"negative tier output", Price{Tiers: []PriceTier{{AboveTokens: 100_000, Output: -0.5}}}, "invalid price.tiers[0].output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePrice("price", tc.p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidatePrice err = %v, want substring %q", err, tc.want)
			}
		})
	}
}
