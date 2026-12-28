package domain

import (
	"regexp"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
)

// Family is a model family: how its vendor's own API takes thinking,
// whatever channel or protocol carries it (old vendors.go). Adapters key
// their wire encoding on Name.
type Family struct {
	Name  string
	match *regexp.Regexp
	// official is the vendor's ladder, least first; off only when the
	// family can stop thinking.
	official []kernel.ThinkingLevel
	// chat is the ladder on Chat Completions where it stops short of the
	// vendor's own API; nil is official.
	chat []kernel.ThinkingLevel
}

// Official is the vendor's ladder as documented.
func (f Family) Official() []kernel.ThinkingLevel { return slices.Clone(f.official) }

// Chat is the family's ladder on Chat Completions.
func (f Family) Chat() []kernel.ThinkingLevel {
	if f.chat == nil {
		return f.Official()
	}
	return slices.Clone(f.chat)
}

// Levels is the family's ladder on format.
func (f Family) Levels(format Format) []kernel.ThinkingLevel {
	if TraitsOf(format).Chat {
		return f.Chat()
	}
	return f.Official()
}

// FamilyOf is the family of the catalog model id in b, false for none. A
// gateway's "vendor/" prefix is not part of the name.
func (b ModelBundle) FamilyOf(modelID string) (Family, bool) {
	m := strings.ToLower(modelID)
	m = m[strings.LastIndex(m, "/")+1:]
	for _, f := range b.resolved().families {
		if m != "" && f.match.MatchString(m) {
			return f, true
		}
	}
	return Family{}, false
}

// FamilyFor returns FamilyOf(key), falling back to FamilyOf(referenceModel)
// when key matches no family and referenceModel is set.
func (b ModelBundle) FamilyFor(key, referenceModel string) (Family, bool) {
	if f, ok := b.FamilyOf(key); ok {
		return f, true
	}
	if referenceModel != "" {
		return b.FamilyOf(referenceModel)
	}
	return Family{}, false
}

// EffectiveThinking is the ladder a model with client key and declared
// thinking t routes with: the user's when declared, else its family's
// ladder in b, with no default (unset sends nothing); a model of no family
// has none.
func (b ModelBundle) EffectiveThinking(key string, t ThinkingSupport) ThinkingSupport {
	if !t.FollowsFamily() {
		return ThinkingSupport{Levels: slices.Clone(t.Levels), Default: t.Default}
	}
	if f, ok := b.FamilyOf(key); ok {
		return ThinkingSupport{Levels: f.Official()}
	}
	return ThinkingSupport{}
}

// OfficialThinkingFor returns the official thinking ladder for a catalog model
// with key and capabilities caps. Models that do not output text (pure-image
// models) never expose a thinking ladder, eliminating family regex collisions.
func (b ModelBundle) OfficialThinkingFor(key string, caps Capabilities) []kernel.ThinkingLevel {
	return b.OfficialThinkingForModel(key, "", caps)
}

// OfficialThinkingForModel returns the official thinking ladder for key,
// falling back to referenceModel when key matches no family. Models that do
// not output text (pure-image models) never expose a thinking ladder.
func (b ModelBundle) OfficialThinkingForModel(key, referenceModel string, caps Capabilities) []kernel.ThinkingLevel {
	eff := b.EffectiveCapabilities(key, caps)
	if !eff.OutputsText() {
		return nil
	}
	if f, ok := b.FamilyFor(key, referenceModel); ok {
		return f.Official()
	}
	return nil
}

// EffectiveThinkingFor is the unified capability-gated thinking ladder helper:
// returns an empty ThinkingSupport whenever the effective capabilities do not
// output text, and otherwise delegates to EffectiveThinking.
func (b ModelBundle) EffectiveThinkingFor(key string, caps Capabilities) ThinkingSupport {
	eff := b.EffectiveCapabilities(key, caps)
	if !eff.OutputsText() {
		return ThinkingSupport{}
	}
	return b.EffectiveThinking(key, eff.Thinking)
}

// Nearest is the level of ladder to send for l (old thinking.Level.Within):
// l itself when on it, else the nearest canonical level, the stronger on a
// tie; off is not a degree, so a level that thinks never lands on it. ""
// stays "", and so does a level with nothing near.
func Nearest(l kernel.ThinkingLevel, ladder []kernel.ThinkingLevel) kernel.ThinkingLevel {
	if l == "" || slices.Contains(ladder, l) {
		return l
	}
	want := l.Rank()
	if want < 0 {
		return ""
	}
	var best kernel.ThinkingLevel
	bestDist, bestRank := len(kernel.ThinkingLevels), -1
	for _, s := range ladder {
		r := s.Rank()
		if r < 0 || s == kernel.ThinkingOff && l != kernel.ThinkingOff {
			continue
		}
		dist := max(r-want, want-r)
		if dist < bestDist || dist == bestDist && r > bestRank {
			best, bestDist, bestRank = s, dist, r
		}
	}
	return best
}
