package control

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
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

	view := cp.base.Clone()
	if view.Input != 1.0 || view.Cached != 0.1 || view.CacheWrite != 1.25 || view.Output != 5.0 ||
		view.Search != 0.01 || len(view.Tiers) != 1 || view.Tiers[0].AboveTokens != 100_000 {
		t.Fatalf("Clone = %+v", view)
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

func TestSystemChannelsListingPoliciesAndSourceResolution(t *testing.T) {
	sys, err := NewSystemChannels([]SystemChannel{
		{
			ID:      "direct",
			Format:  domain.FormatOpenAI,
			BaseURL: "https://direct.example/v1",
			Key:     kernel.NewSecret("k-direct"),
			Models: []SystemListing{
				{Model: "m1", Upstream: "up-1", Price: Price{Input: 2.0, Output: 10.0}},
			},
		},
		{
			ID: "agg",
			Models: []SystemListing{
				{
					Model:       "m2",
					Upstream:    "phys-m2",
					Price:       Price{Input: 4.0, Output: 20.0},
					SourceOrder: []domain.BindingRef{{Channel: "s1"}, {Channel: "s2"}},
				},
			},
			Sources: []SystemChannel{
				{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.example/v1", Key: kernel.NewSecret("k1"), Models: []SystemListing{{Model: "phys-m2", Upstream: "s1-m2"}}},
				{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://s2.example/v1", Key: kernel.NewSecret("k2"), Models: []SystemListing{{Model: "phys-m2", Upstream: "s2-m2"}}},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("NewSystemChannels: %v", err)
	}

	listings := sys.Listings()
	if len(listings) != 2 ||
		listings[0].Binding != (ChannelModelBinding{Channel: "managed:direct", Model: "m1", Upstream: "up-1"}) || listings[0].Aggregate ||
		listings[1].Binding != (ChannelModelBinding{Channel: "managed:agg", Model: "m2", Upstream: "m2"}) || !listings[1].Aggregate ||
		len(listings[1].BaseOrder) != 2 {
		t.Fatalf("Listings() = %+v", listings)
	}

	resolved, err := sys.ResolveGroupSourceOrder("managed:agg", "m2", []domain.BindingRef{{Channel: "s2"}, {Channel: "s1", Upstream: "s1-m2"}})
	if err != nil || len(resolved) != 2 || resolved[0] != listings[1].BaseOrder[1] || resolved[1] != listings[1].BaseOrder[0] {
		t.Fatalf("ResolveGroupSourceOrder = %+v, %v", resolved, err)
	}
	if _, err := sys.ResolveGroupSourceOrder("managed:direct", "m1", []domain.BindingRef{{Channel: "s1"}}); err == nil {
		t.Fatalf("expected non-aggregate ResolveGroupSourceOrder to fail")
	}
	if _, err := sys.ResolveGroupSourceOrder("managed:agg", "m2", []domain.BindingRef{{Channel: "ghost"}}); err == nil {
		t.Fatalf("expected unknown source ResolveGroupSourceOrder to fail")
	}

	// Reject unknown binding and SourceOrderAt on direct channel.
	if err := sys.SetListingPolicies(map[ChannelModelBinding]ListingPolicy{
		{Channel: "managed:missing", Model: "m1", Upstream: "up-1"}: {},
	}); err == nil {
		t.Fatalf("expected unknown channel rejection")
	}
	if err := sys.SetListingPolicies(map[ChannelModelBinding]ListingPolicy{
		listings[0].Binding: {SourceOrderAt: func(time.Time) ([]domain.BindingRef, time.Time) { return nil, time.Time{} }},
	}); err == nil {
		t.Fatalf("expected direct channel SourceOrderAt rejection")
	}

	t0 := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	if err := sys.SetListingPolicies(map[ChannelModelBinding]ListingPolicy{
		listings[0].Binding: {
			PriceAt: func(now time.Time) Price {
				if now.Before(t1) {
					return Price{Input: 1.0, Output: 5.0}
				}
				return Price{Input: 3.0, Output: 15.0}
			},
		},
	}); err != nil {
		t.Fatalf("SetListingPolicies: %v", err)
	}

	// Zero time falls back to static base price; non-zero time uses PriceAt in both Terms and officials.
	if p, _ := sys.Terms("managed:direct", "m1", "up-1", time.Time{}); p.Input != usagedomain.ToMicro(2.0) {
		t.Fatalf("zero-time Terms.Input = %d, want base 2.0", p.Input)
	}
	if p, _ := sys.Terms("managed:direct", "m1", "up-1", t0); p.Input != usagedomain.ToMicro(1.0) {
		t.Fatalf("t0 Terms.Input = %d, want 1.0", p.Input)
	}
	if p, _ := sys.Terms("managed:direct", "m1", "up-1", t1); p.Input != usagedomain.ToMicro(3.0) {
		t.Fatalf("t1 Terms.Input = %d, want 3.0", p.Input)
	}
	off := sys.officials(nil, t0, ChannelAccess{})
	if len(off) != 2 || off[0].ModelDetails[0].Price.Input != 1.0 {
		t.Fatalf("officials at t0 = %+v, want dynamic input 1.0", off[0].ModelDetails)
	}
}
