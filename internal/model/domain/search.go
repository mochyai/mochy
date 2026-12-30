package domain

import (
	"net/url"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
)

// SearchHit is one result of a model's built-in search: what the provider
// reports in structured form, never read from the reply's text. Site is
// the page's host when URL does not name it (a provider's redirect link);
// empty means URL's own host. Host is what a domain filter matches.
type SearchHit struct {
	Title, URL, Snippet string
	Site                string
}

// Host is the hit's site: Site, else URL's host, lower-cased.
func (h SearchHit) Host() string {
	if h.Site != "" {
		return strings.ToLower(h.Site)
	}
	u, err := url.Parse(h.URL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// ResolveSearchOrdered resolves m's bindings for a built-in search call,
// picking the first allowed format with a built-in search on each channel.
// It returns ErrNoSearchCandidate when no visible binding has a searchable
// format, and NoReadyError when a searchable binding exists but is not ready.
func ResolveSearchOrdered(b ModelBundle, m *CatalogModel, chans map[ChannelID]*Channel, order []ChannelID, system []ModelBinding,
	ready map[Location]Readiness, owner kernel.OwnerID, want kernel.ThinkingLevel) (Route, error) {
	if m != nil && m.EffectiveCapabilities(b).IsPureImage() {
		return Route{}, ErrNoSearchCandidate
	}
	return resolveWithGroups(b, m, chans, order, system, ready, owner, want, nil, DefaultRoutingPolicy(), true)
}

// ResolveSearchWithGroups is ResolveWithGroups picking, on each channel,
// the first allowed format with a built-in search.
func ResolveSearchWithGroups(b ModelBundle, m *CatalogModel, chans map[ChannelID]*Channel, order []ChannelID, system []ModelBinding,
	ready map[Location]Readiness, owner kernel.OwnerID, want kernel.ThinkingLevel,
	groups map[BindingRef]*SourceRoute, userPolicy RoutingPolicy) (Route, error) {
	if m != nil && m.EffectiveCapabilities(b).IsPureImage() {
		return Route{}, ErrNoSearchCandidate
	}
	return resolveWithGroups(b, m, chans, order, system, ready, owner, want, groups, userPolicy, true)
}
