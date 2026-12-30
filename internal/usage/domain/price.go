package domain

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"
)

// ErrCreditsExhausted: the owner's balance on the request's channel is
// used up; the request is refused before anything is sent.
var ErrCreditsExhausted = errors.New("usage: channel balance used up")

// MicroCredits is how many of the unit balances and charges are kept in
// make one credit.
const MicroCredits = 1_000_000

// MaxPriceTiers bounds the number of context-length pricing tiers on a request.
const MaxPriceTiers = 8

// MaxPriceRate bounds every per-million-token rate and per-search rate in
// micro-credits (10,000,000 credits) so 128-bit Cost accumulation fits in
// uint64 division and int64 results within MaxTokens and MaxSearches.
const MaxPriceRate = 10_000_000 * MicroCredits

// ToMicro is credits in micro-credits, rounded.
func ToMicro(credits float64) int64 { return int64(math.Round(credits * MicroCredits)) }

// Credits is micro in credits.
func Credits(micro int64) float64 { return float64(micro) / MicroCredits }

// PriceTier applies its per-million-token rates to the entire request whenever
// TokenUsage.Input > AboveTokens. Tiers in a Price must be sorted strictly
// ascending by AboveTokens (> 0).
type PriceTier struct {
	AboveTokens                       int64
	Input, Cached, CacheWrite, Output int64
}

// Price is what one request costs, in micro-credits per million tokens of
// each kind plus Search micro-credits per billable native web search query.
// It is frozen in the request's Attribution at Begin, so a price changed while
// the request runs does not change its charge. The zero Price charges nothing:
// a request on the owner's own channel.
type Price struct {
	Input, Cached, CacheWrite, Output int64
	Search                            int64
	Tiers                             []PriceTier
}

// Equal reports whether p and o carry identical base rates, search rate, and
// context tiers.
func (p Price) Equal(o Price) bool {
	return p.Input == o.Input && p.Cached == o.Cached && p.CacheWrite == o.CacheWrite &&
		p.Output == o.Output && p.Search == o.Search && slices.Equal(p.Tiers, o.Tiers)
}

// Clone returns a copy of p with its Tiers slice detached.
func (p Price) Clone() Price {
	if len(p.Tiers) > 0 {
		p.Tiers = slices.Clone(p.Tiers)
	} else {
		p.Tiers = nil
	}
	return p
}

// Validate checks that every rate is within [0, MaxPriceRate] and Tiers are
// bounded and strictly ascending by positive AboveTokens.
func (p Price) Validate() error {
	for _, r := range []int64{p.Input, p.Cached, p.CacheWrite, p.Output, p.Search} {
		if r < 0 || r > MaxPriceRate {
			return fmt.Errorf("%w: price rate %d out of range [0, %d]", ErrInvalidAttribution, r, MaxPriceRate)
		}
	}
	if len(p.Tiers) > MaxPriceTiers {
		return fmt.Errorf("%w: too many price tiers (%d > %d)", ErrInvalidAttribution, len(p.Tiers), MaxPriceTiers)
	}
	var prev int64
	for i, t := range p.Tiers {
		if t.AboveTokens <= 0 || t.AboveTokens <= prev {
			return fmt.Errorf("%w: price tier %d above_tokens %d must be strictly ascending and positive", ErrInvalidAttribution, i, t.AboveTokens)
		}
		for _, r := range []int64{t.Input, t.Cached, t.CacheWrite, t.Output} {
			if r < 0 || r > MaxPriceRate {
				return fmt.Errorf("%w: tier %d price rate %d out of range [0, %d]", ErrInvalidAttribution, i, r, MaxPriceRate)
			}
		}
		prev = t.AboveTokens
	}
	return nil
}

// Cost is what u costs at p in micro-credits, rounded up so no priced
// request is free. Input counts every prompt token: cache reads and writes
// are priced apart from the fresh rest, never below zero. When Tiers are set,
// the highest tier with u.Input > AboveTokens prices every token kind for the
// request. Billable web search queries are added at p.Search per query.
func (p Price) Cost(u TokenUsage) int64 {
	inRate, cachedRate, cwRate, outRate := p.Input, p.Cached, p.CacheWrite, p.Output
	for _, t := range p.Tiers {
		if u.Input > t.AboveTokens {
			inRate, cachedRate, cwRate, outRate = t.Input, t.Cached, t.CacheWrite, t.Output
		}
	}
	fresh := max(u.Input-u.CachedInput-u.CacheWrite, 0)
	// Accumulate tokens × micro-credits per 1M tokens in 128 bits before
	// ceiling-dividing by MicroCredits so rates up to MaxPriceRate stay exact.
	var hi, lo uint64
	for _, term := range [][2]int64{
		{fresh, inRate},
		{u.CachedInput, cachedRate},
		{u.CacheWrite, cwRate},
		{u.Output, outRate},
	} {
		if term[0] <= 0 || term[1] <= 0 {
			continue
		}
		th, tl := bits.Mul64(uint64(term[0]), uint64(term[1]))
		var carry uint64
		lo, carry = bits.Add64(lo, tl, 0)
		hi += th + carry
	}
	var tokenCost int64
	if hi > 0 || lo > 0 {
		var carry uint64
		lo, carry = bits.Add64(lo, MicroCredits-1, 0)
		hi += carry
		q, _ := bits.Div64(hi, lo, MicroCredits)
		tokenCost = int64(q)
	}
	var searchCost int64
	if u.Searches > 0 && p.Search > 0 {
		searchCost = u.Searches * p.Search
	}
	return tokenCost + searchCost
}

// Charge is what t takes off the owner's balance on its channel: the cost
// of its new usage less that of the old, at the frozen price. Only a
// Finish has usage, so it is the whole cost of the request, a late one
// upgrading an Interrupted record included.
func (t Transition) Charge() int64 {
	p := t.Attribution.Price
	return p.Cost(t.To.Usage) - p.Cost(t.From.Usage)
}
