package domain

import (
	"errors"
	"math/big"
	"math/rand/v2"
	"testing"
)

// micro is credits per million tokens as a Price field.
func micro(credits float64) int64 { return ToMicro(credits) }

// Ports old TestCreditCostPricesEachTokenKind: each request is priced per
// token kind, cache reads and writes apart from the rest of the prompt,
// output at its own price, rounded up; an unpriced model costs nothing.
func TestPriceCost(t *testing.T) {
	official := Price{Input: micro(2), Cached: micro(0.5), CacheWrite: micro(3), Output: micro(8)}
	for _, c := range []struct {
		name string
		p    Price
		u    TokenUsage
		want int64
	}{
		// 500 fresh×2 + 400 cached×0.5 + 100 written×3 + 100 out×8
		{"each kind", official, TokenUsage{Known: true, Input: 1000, CachedInput: 400, CacheWrite: 100, Output: 100},
			1000 + 200 + 300 + 800},
		{"a priced request is never free", Price{Input: micro(0.001)}, TokenUsage{Known: true, Input: 1}, 1},
		{"unpriced", Price{}, TokenUsage{Known: true, Input: 5}, 0},
		{"cache counts above the prompt", official, TokenUsage{Known: true, Input: 10, CachedInput: 20}, 10},
		{"no usage", official, TokenUsage{}, 0},
	} {
		if got := c.p.Cost(c.u); got != c.want {
			t.Errorf("%s: cost %d, want %d", c.name, got, c.want)
		}
	}
}

// A Finish is charged its whole cost at the price frozen at Begin, a late
// one upgrading an Interrupted record too; Begin and Interrupt charge
// nothing.
func TestTransitionCharge(t *testing.T) {
	a := Attribution{Price: Price{Input: micro(2), Output: micro(8)}}
	used := TokenUsage{Known: true, Input: 100, Output: 10}
	for _, c := range []struct {
		name     string
		from, to State
		want     int64
	}{
		{"begin", State{}, State{Status: StatusOpen}, 0},
		{"finish", State{Status: StatusOpen}, State{Status: StatusCompleted, Usage: used}, 100*2 + 10*8},
		{"interrupt", State{Status: StatusOpen}, State{Status: StatusInterrupted}, 0},
		{"late finish", State{Status: StatusInterrupted}, State{Status: StatusCompleted, Usage: used}, 100*2 + 10*8},
	} {
		if got := (Transition{From: c.from, To: c.to, Attribution: a}).Charge(); got != c.want {
			t.Errorf("%s: charge %d, want %d", c.name, got, c.want)
		}
	}
	if ToMicro(8.42) != 8_420_000 || Credits(1_500_000) != 1.5 {
		t.Fatalf("units: %d %v", ToMicro(8.42), Credits(1_500_000))
	}
}

// A request at the most Finish accepts, at the highest price the bound is
// meant for, costs exactly what the arithmetic says; int64 does not wrap
// anywhere inside the bound. The reference is big-integer.
func TestPriceCostInsideTheBoundIsExact(t *testing.T) {
	const top = MaxPriceRate // credits per million tokens, in micro
	ref := func(p Price, u TokenUsage) int64 {
		fresh := max(u.Input-u.CachedInput-u.CacheWrite, 0)
		sum := new(big.Int)
		for _, t := range [][2]int64{{fresh, p.Input}, {u.CachedInput, p.Cached}, {u.CacheWrite, p.CacheWrite}, {u.Output, p.Output}} {
			sum.Add(sum, new(big.Int).Mul(big.NewInt(t[0]), big.NewInt(t[1])))
		}
		sum.Add(sum, big.NewInt(MicroCredits-1))
		return sum.Div(sum, big.NewInt(MicroCredits)).Int64()
	}
	p := Price{Input: top, Cached: top, CacheWrite: top, Output: top}
	cases := []TokenUsage{
		{Known: true, Input: MaxTokens, CachedInput: MaxTokens, CacheWrite: MaxTokens, Output: MaxTokens},
		{Known: true, Input: MaxTokens, Output: MaxTokens},
		{Known: true, CachedInput: MaxTokens, CacheWrite: MaxTokens, Output: MaxTokens},
		{Known: true, Input: MaxTokens, CachedInput: MaxTokens / 2, CacheWrite: MaxTokens / 2, Output: MaxTokens},
	}
	rng := rand.New(rand.NewPCG(7, 11))
	for range 2000 {
		cases = append(cases, TokenUsage{Known: true, Input: rng.Int64N(MaxTokens + 1), CachedInput: rng.Int64N(MaxTokens + 1),
			CacheWrite: rng.Int64N(MaxTokens + 1), Output: rng.Int64N(MaxTokens + 1)})
	}
	for _, u := range cases {
		if err := u.validateReported(); err != nil {
			t.Fatalf("%+v: %v", u, err)
		}
		got, want := p.Cost(u), ref(p, u)
		if got != want || got < 0 {
			t.Fatalf("%+v: cost %d, exact %d", u, got, want)
		}
		if c := (Transition{From: State{Status: StatusInterrupted}, To: State{Status: StatusCompleted, Usage: u},
			Attribution: Attribution{Price: p}}).Charge(); c != want {
			t.Fatalf("%+v: charge %d, exact %d", u, c, want)
		}
	}
}

func TestPriceTiersAndSearch(t *testing.T) {
	p := Price{
		Input:      micro(1),
		Cached:     micro(0.1),
		CacheWrite: micro(1.25),
		Output:     micro(5),
		Search:     micro(0.01),
		Tiers: []PriceTier{
			{AboveTokens: 100_000, Input: micro(2), Cached: micro(0.2), CacheWrite: micro(2.5), Output: micro(10)},
			{AboveTokens: 272_000, Input: micro(4), Cached: micro(0.4), CacheWrite: micro(5), Output: micro(15)},
		},
	}

	for _, tc := range []struct {
		name string
		u    TokenUsage
		want int64
	}{
		// Below threshold uses base rates.
		{
			"below first tier",
			TokenUsage{Known: true, Input: 50_000, CachedInput: 10_000, CacheWrite: 10_000, Output: 1_000},
			30_000*1 + 10_000/10 + 10_000*125/100 + 1_000*5,
		},
		// Exactly at threshold still uses base rates (strict > AboveTokens).
		{
			"exact first tier boundary",
			TokenUsage{Known: true, Input: 100_000, Output: 1_000},
			100_000*1 + 1_000*5,
		},
		// One token above 100K switches the entire request to tier 1.
		{
			"above first tier",
			TokenUsage{Known: true, Input: 100_001, CachedInput: 20_000, Output: 1_000},
			80_001*2 + 20_000*2/10 + 1_000*10,
		},
		// Exactly at 272K stays in tier 1.
		{
			"exact second tier boundary",
			TokenUsage{Known: true, Input: 272_000, Output: 1_000},
			272_000*2 + 1_000*10,
		},
		// Above 272K switches the entire request to tier 2.
		{
			"above second tier",
			TokenUsage{Known: true, Input: 300_000, CachedInput: 50_000, Output: 2_000},
			250_000*4 + 50_000*4/10 + 2_000*15,
		},
		// Search-only request charges per search query.
		{
			"search only",
			TokenUsage{Known: true, Searches: 3},
			3 * micro(0.01),
		},
		// Combined token + search cost.
		{
			"tiered tokens plus search",
			TokenUsage{Known: true, Input: 100_001, Output: 1_000, Searches: 2},
			100_001*2 + 1_000*10 + 2*micro(0.01),
		},
	} {
		if got := p.Cost(tc.u); got != tc.want {
			t.Errorf("%s: cost = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestPriceValidateCloneEqual(t *testing.T) {
	valid := Price{
		Input: micro(1), Output: micro(5), Search: micro(0.01),
		Tiers: []PriceTier{{AboveTokens: 100_000, Input: micro(2), Output: micro(10)}},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid price rejected: %v", err)
	}
	cloned := valid.Clone()
	if !valid.Equal(cloned) {
		t.Fatalf("clone not equal: %+v vs %+v", valid, cloned)
	}
	cloned.Tiers[0].Input = micro(9)
	if valid.Equal(cloned) || valid.Tiers[0].Input != micro(2) {
		t.Fatalf("clone aliased Tiers slice")
	}

	for _, tc := range []struct {
		name string
		p    Price
	}{
		{"negative input", Price{Input: -1}},
		{"input above max rate", Price{Input: MaxPriceRate + 1}},
		{"negative search", Price{Search: -1}},
		{"search above max rate", Price{Search: MaxPriceRate + 1}},
		{"zero threshold", Price{Tiers: []PriceTier{{AboveTokens: 0, Input: 1}}}},
		{"non-ascending thresholds", Price{Tiers: []PriceTier{{AboveTokens: 200_000}, {AboveTokens: 200_000}}}},
		{"descending thresholds", Price{Tiers: []PriceTier{{AboveTokens: 200_000}, {AboveTokens: 100_000}}}},
		{"negative tier rate", Price{Tiers: []PriceTier{{AboveTokens: 100_000, Output: -1}}}},
		{"tier rate above max rate", Price{Tiers: []PriceTier{{AboveTokens: 100_000, Output: MaxPriceRate + 1}}}},
		{"too many tiers", func() Price {
			tiers := make([]PriceTier, MaxPriceTiers+1)
			for i := range tiers {
				tiers[i] = PriceTier{AboveTokens: int64((i + 1) * 1000)}
			}
			return Price{Tiers: tiers}
		}()},
	} {
		if err := tc.p.Validate(); !errors.Is(err, ErrInvalidAttribution) {
			t.Errorf("%s: Validate = %v, want ErrInvalidAttribution", tc.name, err)
		}
	}
}
