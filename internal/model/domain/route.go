package domain

import (
	"cmp"

	"github.com/mochyai/mochy/internal/kernel"
)

// SourceRoute is the private route behind one published model binding.
type SourceRoute struct {
	Name, Model string
	Location    Location
	Candidates  []Candidate
	// Skip is why Candidates is empty when known (zero is SkipNotReady).
	Skip SkipReason
}

// Candidate is one channel to try for a call, in try order.
type Candidate struct {
	Group    *SourceRoute
	Channel  ChannelID
	Upstream string
	// Key and Name are the channel's client key and name; ModelKey is the
	// catalog model's client key, which a deployment channel's listing price
	// is found by.
	Key, Name, ModelKey string
	BaseURL             string
	// Endpoint is the full request address of Format, with its
	// placeholders; "" sends to BaseURL plus the SDK's path.
	Endpoint string
	// ChannelBaseURL is the channel's own base URL, which a known channel
	// is matched by (MatchPreset) whatever endpoint Format sends to.
	ChannelBaseURL string
	Format         Format
	Params         DialectParams
	Location       Location
	Cred           CredentialRef
	Binding        Binding
	Thinking       kernel.ThinkingLevel
	// Family is the catalog model's family (zero for none); CustomThinking:
	// the model declares the user's ladder instead of following the family.
	Family         Family
	CustomThinking bool
	InlineImages   bool
	Policy         RoutingPolicy
}

// SkipReason is why a bound channel is not a candidate.
type SkipReason string

const (
	SkipDisabled SkipReason = "disabled"
	SkipDeleted  SkipReason = "deleted"
	SkipScope    SkipReason = "scope"
	SkipNotReady SkipReason = "not_ready"
	SkipMissing  SkipReason = "missing"
	SkipNoKey    SkipReason = "no_key"
	// SkipFormat: no format of the binding can be called through yet.
	SkipFormat SkipReason = "unsupported_format"
	// SkipMachineUnavailable and SkipClientUnavailable are the reasons the
	// old route preview showed for a machine or client channel.
	SkipMachineUnavailable SkipReason = "machine_unavailable"
	SkipClientUnavailable  SkipReason = "client_executor_unavailable"
)

type Skipped struct {
	Channel ChannelID
	Reason  SkipReason
}

// Readiness is the send-location verdict app collected, by value. Skip is
// the reason when not ready; "" reads as SkipNotReady.
type Readiness struct {
	Ready  bool
	Reason string
	Skip   SkipReason
}

// Hop is one binding in try order, usable or not.
type Hop struct {
	Key, Name string
	Channel   ChannelID
	Upstream  string
	Location  Location
	Format    Format
	Available bool
	Reason    SkipReason
}

// Route is a resolved candidate list. Hops is every binding in try order;
// Candidates are the available ones.
type Route struct {
	Candidates []Candidate
	Skipped    []Skipped
	Hops       []Hop
	Thinking   kernel.ThinkingLevel
}

// ResolveOrdered orders the usable bindings of m in TryOrder under the
// owner's channel order, with system, the deployment's bindings of the
// model, merged in by WithSystem: the top of the list is the user's first
// choice, where every chain starts (StartChain). chans holds the channels
// found, system channels included; a missing one is skipped. ready is
// keyed by Location; an absent entry is not ready. RoutePreview and Bind
// share this function.
func ResolveOrdered(b ModelBundle, m *CatalogModel, chans map[ChannelID]*Channel, order []ChannelID, system []ModelBinding,
	ready map[Location]Readiness, owner kernel.OwnerID, want kernel.ThinkingLevel) (Route, error) {
	return ResolveWithGroups(b, m, chans, order, system, ready, owner, want, nil, DefaultRoutingPolicy())
}

// ResolveWithGroups treats each published group as one candidate in the caller's order.
func ResolveWithGroups(b ModelBundle, m *CatalogModel, chans map[ChannelID]*Channel, order []ChannelID, system []ModelBinding,
	ready map[Location]Readiness, owner kernel.OwnerID, want kernel.ThinkingLevel,
	groups map[BindingRef]*SourceRoute, userPolicy RoutingPolicy) (Route, error) {
	return resolveWithGroups(b, m, chans, order, system, ready, owner, want, groups, userPolicy, false)
}

func resolveWithGroups(bundle ModelBundle, m *CatalogModel, chans map[ChannelID]*Channel, order []ChannelID, system []ModelBinding,
	ready map[Location]Readiness, owner kernel.OwnerID, want kernel.ThinkingLevel,
	groups map[BindingRef]*SourceRoute, userPolicy RoutingPolicy, search bool) (Route, error) {
	eff := m.EffectiveCapabilities(bundle)
	prefer, accept := formatPolicy(eff, search)
	var (
		thinking kernel.ThinkingLevel
		fam      Family
		custom   bool
	)
	if eff.OutputsText() {
		thinking = ResolveThinking(want, m.Thinking(bundle))
		fam, _ = bundle.FamilyFor(m.clientKey, m.referenceModel)
		custom = !eff.Thinking.FollowsFamily()
	}
	if len(m.bindings)+len(system) == 0 {
		return Route{}, ErrNoCandidate
	}
	r := Route{Thinking: thinking}
	hasSearchable := false
	for _, b := range WithSystem(m.TryOrder(order), system, order) {
		var c Candidate
		var reason SkipReason
		if group := groups[b.Ref()]; group != nil {
			c = Candidate{Channel: b.Channel, Key: string(b.Channel), Name: group.Name, ModelKey: m.clientKey,
				Upstream: m.clientKey, Location: group.Location, Group: group, Policy: userPolicy}
			reason = cmp.Or(group.Skip, SkipNotReady)
			if len(group.Candidates) > 0 {
				reason = ""
			}
			if search && reason != SkipFormat {
				hasSearchable = true
			}
			b.Upstream = c.Upstream
		} else {
			c, reason = candidateOf(m, b, chans[b.Channel], ready, owner, userPolicy, prefer, accept)
			if search && c.Format != "" && reason != SkipDeleted && reason != SkipMissing && reason != SkipScope {
				hasSearchable = true
			}
		}
		r.Hops = append(r.Hops, Hop{Key: c.Key, Name: c.Name, Channel: b.Channel, Upstream: b.Upstream, Location: c.Location, Format: c.Format,
			Available: reason == "", Reason: reason})
		if reason != "" {
			r.Skipped = append(r.Skipped, Skipped{Channel: b.Channel, Reason: reason})
			continue
		}
		c.Thinking, c.Family, c.CustomThinking = thinking, fam, custom
		r.Candidates = append(r.Candidates, c)
	}
	if len(r.Candidates) == 0 {
		if search && !hasSearchable {
			return Route{}, ErrNoSearchCandidate
		}
		return Route{}, &NoReadyError{Skipped: r.Skipped, Hops: r.Hops}
	}
	return r, nil
}

func candidateOf(m *CatalogModel, b ModelBinding, c *Channel, ready map[Location]Readiness,
	owner kernel.OwnerID, userPolicy RoutingPolicy, prefer, accept func(Format) bool) (Candidate, SkipReason) {
	if c == nil {
		return Candidate{}, SkipMissing
	}
	f, servable := effectiveFormat(c.formats, b.Formats, prefer, accept)
	base, full := c.Address(f)
	cand := Candidate{Channel: c.id, Upstream: b.Upstream, Key: c.ClientKey(), Name: c.Name(), ModelKey: m.clientKey, BaseURL: base, Endpoint: full, ChannelBaseURL: c.baseURL, Format: f,
		Params: c.params.clone(), Location: c.loc, Cred: c.cred.Ref, Binding: c.CredBinding(),
		InlineImages: c.inline, Policy: ApplyRoutingOverrides(userPolicy, c.routing)}
	// A system channel serves every owner's model it is bound to: only the
	// deployment binds one, by configuration, never a stored binding.
	switch {
	case c.state == StateDeleted:
		return cand, SkipDeleted
	case c.state == StateDisabled:
		return cand, SkipDisabled
	case !c.scope.IsSystem() && !CanBind(m.scope, c.scope) || !c.scope.VisibleTo(owner):
		return cand, SkipScope
	case !c.HasKey():
		return cand, SkipNoKey
	case !servable:
		return cand, SkipFormat
	case !ready[c.loc].Ready:
		if s := ready[c.loc].Skip; s != "" {
			return cand, s
		}
		return cand, SkipNotReady
	}
	return cand, ""
}

// MayReleaseKey reports whether c's key may be sent from sendFrom: only
// from the location the channel is configured for.
func MayReleaseKey(c Candidate, sendFrom Location) bool { return c.Location == sendFrom }
