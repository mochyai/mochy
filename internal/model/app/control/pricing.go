package control

import (
	"fmt"
	"math"
	"slices"

	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

const maxPriceCredits = float64(usagedomain.MaxPriceRate) / float64(usagedomain.MicroCredits)

// PriceTier applies its per-million-token rates to the entire request whenever
// prompt input tokens exceed AboveTokens.
type PriceTier struct {
	AboveTokens int64
	Input       float64
	Cached      float64
	CacheWrite  float64
	Output      float64
}

// Price is a deployment model's rate configuration: credits per million tokens
// plus optional Search credits per billable native web search query and
// context-length Tiers.
type Price struct {
	Input      float64
	Cached     float64
	CacheWrite float64
	Output     float64
	Search     float64
	Tiers      []PriceTier
}

// OfficialModelPrice is a deployment model's effective credit price plus
// optional per-search rate and context-length tiers.
type OfficialModelPrice struct {
	Input      float64
	Cached     float64
	CacheWrite float64
	Output     float64
	Search     float64
	Tiers      []PriceTier
}

// Clone returns a copy of p with its Tiers slice detached.
func (p Price) Clone() Price {
	p.Tiers = slices.Clone(p.Tiers)
	return p
}

// Usage converts p into usage's micro-credit Price representation.
func (p Price) Usage() usagedomain.Price {
	u := usagedomain.Price{
		Input:      usagedomain.ToMicro(p.Input),
		Cached:     usagedomain.ToMicro(p.Cached),
		CacheWrite: usagedomain.ToMicro(p.CacheWrite),
		Output:     usagedomain.ToMicro(p.Output),
		Search:     usagedomain.ToMicro(p.Search),
	}
	if len(p.Tiers) > 0 {
		u.Tiers = make([]usagedomain.PriceTier, len(p.Tiers))
		for i, t := range p.Tiers {
			u.Tiers[i] = usagedomain.PriceTier{
				AboveTokens: t.AboveTokens,
				Input:       usagedomain.ToMicro(t.Input),
				Cached:      usagedomain.ToMicro(t.Cached),
				CacheWrite:  usagedomain.ToMicro(t.CacheWrite),
				Output:      usagedomain.ToMicro(t.Output),
			}
		}
	}
	return u
}

// OfficialView projects p into the outward official channel price DTO.
func (p Price) OfficialView() OfficialModelPrice {
	return OfficialModelPrice{
		Input:      p.Input,
		Cached:     p.Cached,
		CacheWrite: p.CacheWrite,
		Output:     p.Output,
		Search:     p.Search,
		Tiers:      slices.Clone(p.Tiers),
	}
}

type compiledPrice struct {
	base  Price
	usage usagedomain.Price
}

func compilePrice(p Price) (compiledPrice, error) {
	c := p.Clone()
	if err := ValidatePrice("price", c); err != nil {
		return compiledPrice{}, err
	}
	return compiledPrice{base: c, usage: c.Usage()}, nil
}

// ValidatePrice checks that every rate in p is finite and within
// [0, maxPriceCredits] and that Tiers are bounded and strictly ascending by
// positive AboveTokens.
func ValidatePrice(label string, p Price) error {
	for _, r := range []struct {
		name string
		val  float64
	}{
		{"input", p.Input},
		{"cached", p.Cached},
		{"cache_write", p.CacheWrite},
		{"output", p.Output},
		{"search", p.Search},
	} {
		if err := checkNonNegativeRate(label+"."+r.name, r.val); err != nil {
			return err
		}
	}
	if len(p.Tiers) > usagedomain.MaxPriceTiers {
		return fmt.Errorf("%s: too many tiers (%d > %d)", label, len(p.Tiers), usagedomain.MaxPriceTiers)
	}
	var prev int64
	for i, t := range p.Tiers {
		if t.AboveTokens <= 0 || t.AboveTokens <= prev {
			return fmt.Errorf("%s.tiers[%d]: above_tokens %d must be strictly ascending and positive", label, i, t.AboveTokens)
		}
		for _, r := range []struct {
			name string
			val  float64
		}{
			{"input", t.Input},
			{"cached", t.Cached},
			{"cache_write", t.CacheWrite},
			{"output", t.Output},
		} {
			if err := checkNonNegativeRate(fmt.Sprintf("%s.tiers[%d].%s", label, i, r.name), r.val); err != nil {
				return err
			}
		}
		prev = t.AboveTokens
	}
	return nil
}

func checkNonNegativeRate(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > maxPriceCredits {
		return fmt.Errorf("invalid %s %v: must be within [0, %.0f]", name, v, maxPriceCredits)
	}
	return nil
}
