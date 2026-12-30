package control

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

type modelSourceOrder struct {
	base   []domain.BindingRef
	policy SourceOrderAt
}

type sourceGroup struct {
	byID    map[string]domain.ChannelID
	routes  map[string]modelSourceOrder
	sources *SystemChannels
	policy  domain.RetryPolicy
}

func resolveSourceOrder(prefs []domain.BindingRef, bindings []domain.ModelBinding, byID map[string]domain.ChannelID, model string) ([]domain.BindingRef, error) {
	if len(prefs) == 0 {
		return nil, nil
	}
	out := make([]domain.BindingRef, 0, len(prefs))
	for _, pref := range prefs {
		ch := byID[string(pref.Channel)]
		matched := false
		for _, b := range bindings {
			if b.Channel != ch || pref.Upstream != "" && pref.Upstream != b.Upstream {
				continue
			}
			if slices.Contains(out, b.Ref()) {
				return nil, fmt.Errorf("duplicate binding in source order on %q", model)
			}
			out = append(out, b.Ref())
			matched = true
		}
		if !matched {
			return nil, fmt.Errorf("unknown binding in source order on %q", model)
		}
	}
	return out, nil
}

func compileGroup(sc SystemChannel, hashKey []byte) (*sourceGroup, error) {
	p := domain.DefaultRetryPolicy()
	if sc.Retry != nil {
		p = *sc.Retry
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	byID := map[string]domain.ChannelID{}
	sources := slices.Clone(sc.Sources)
	for i, source := range sources {
		if source.ID == "" || source.Sources != nil || source.Retry != nil || source.Grant != nil || source.Currency != "" || source.CreditPool != "" {
			return nil, fmt.Errorf("invalid source %q of %q", source.ID, sc.ID)
		}
		if sources[i].Name == "" {
			sources[i].Name = sources[i].ID
		}
		sources[i].ID = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q:%q", sc.ID, source.ID))))
	}
	inner, err := newSystemChannels(sources, hashKey, "source:")
	if err != nil {
		return nil, err
	}
	for i, source := range sc.Sources {
		inner.entries[i].ID = source.ID
		byID[source.ID] = inner.entries[i].id
	}
	routes := map[string]modelSourceOrder{}
	published := map[string]bool{}
	for _, l := range sc.Models {
		key := l.Upstream
		if key == "" {
			key = l.Model
		}
		if published[l.Model] || !inner.serves(key) {
			return nil, fmt.Errorf("invalid published model %q in %q", l.Model, sc.ID)
		}
		bindings, _ := inner.Bindings(key)
		baseOrder, err := resolveSourceOrder(l.SourceOrder, bindings, byID, l.Model)
		if err != nil {
			return nil, err
		}
		routes[l.Model] = modelSourceOrder{base: baseOrder}
		published[l.Model] = true
	}
	return &sourceGroup{byID: byID, routes: routes, sources: inner, policy: p}, nil
}

func (s *SystemChannels) ResolveGroups(bundle domain.ModelBundle, model *domain.CatalogModel, bs []domain.ModelBinding, ready map[domain.Location]domain.Readiness, owner kernel.OwnerID, want kernel.ThinkingLevel, search bool, userPolicy domain.RoutingPolicy, now time.Time) map[domain.BindingRef]*domain.SourceRoute {
	var out map[domain.BindingRef]*domain.SourceRoute
	for _, b := range bs {
		e := s.entry(b.Channel)
		if e.group == nil {
			continue
		}
		bindings, channels := e.group.sources.Bindings(b.Upstream)
		mso := e.group.routes[model.ClientKey()]
		baseSnap := model.Snapshot()
		baseSnap.Caps = model.EffectiveCapabilities(bundle)
		baseSnap.ClientKey = b.Upstream
		baseSnap.Bindings = bindings
		resolveOrder := func(order []domain.BindingRef) (domain.Route, error) {
			snap := baseSnap
			snap.Priority = domain.Priority{Enabled: true, Order: order}
			inner := domain.RestoreCatalogModel(snap)
			if search {
				return domain.ResolveSearchWithGroups(bundle, inner, channels, nil, nil, ready, owner, want, nil, userPolicy)
			}
			return domain.ResolveWithGroups(bundle, inner, channels, nil, nil, ready, owner, want, nil, userPolicy) // an unavailable internal route marks only its entry unavailable
		}
		order := mso.base
		var nextChange time.Time
		if mso.policy != nil && !now.IsZero() {
			var dyn []domain.BindingRef
			dyn, nextChange = mso.policy(now)
			if dyn != nil {
				order = dyn
			}
		}
		route, err := resolveOrder(order)
		var skip domain.SkipReason
		if err != nil {
			route.Candidates = nil
			if search && (errors.Is(err, domain.ErrNoCandidate) || errors.Is(err, domain.ErrNoSearchCandidate)) {
				skip = domain.SkipFormat
			}
		}
		var primaryUntil time.Time
		if err == nil && len(route.Candidates) > 0 && mso.policy != nil && !nextChange.IsZero() && !now.IsZero() && userPolicy.StickyTTL > 0 {
			const maxLookaheadSteps = 32
			avail := make(map[domain.BindingRef]domain.ChannelRef, len(route.Candidates))
			for _, c := range route.Candidates {
				ref := domain.BindingRef{Channel: c.Channel, Upstream: c.Upstream}
				if _, seen := avail[ref]; !seen {
					avail[ref] = c.Ref()
				}
			}
			var defaultTop domain.ChannelRef
			for _, bb := range bindings {
				if ch, ok := avail[bb.Ref()]; ok {
					defaultTop = ch
					break
				}
			}
			topFor := func(ord []domain.BindingRef) domain.ChannelRef {
				for _, ref := range ord {
					if ch, ok := avail[ref]; ok {
						return ch
					}
				}
				return defaultTop
			}
			curTop := route.Candidates[0].Ref()
			horizon := now.Add(userPolicy.StickyTTL + 15*time.Minute)
			for steps, t := 0, nextChange; steps < maxLookaheadSteps && !t.IsZero() && t.After(now) && !t.After(horizon); steps++ {
				nextOrder, afterT := mso.policy(t)
				if nextOrder == nil {
					nextOrder = mso.base
				}
				if top := topFor(nextOrder); top.ID != "" && top != curTop {
					primaryUntil = t
					break
				}
				if !afterT.After(t) {
					break
				}
				t = afterT
			}
		}
		if out == nil {
			out = map[domain.BindingRef]*domain.SourceRoute{}
		}
		out[b.Ref()] = &domain.SourceRoute{
			Name:         e.Name,
			Model:        b.Upstream,
			Location:     domain.Location{Kind: egressdomain.LocationServer},
			Candidates:   route.Candidates,
			Skip:         skip,
			PrimaryUntil: primaryUntil,
		}
	}
	return out
}

func sourceChannel(id domain.ChannelID, sc SystemChannel) (*domain.Channel, error) {
	c, err := domain.NewChannel(id, domain.SystemScope(), sc.Name, sc.BaseURL, sc.Format, domain.Location{Kind: egressdomain.LocationServer}, domain.NoCredential(), sc.Params)
	if err != nil {
		return nil, err
	}
	if len(sc.Formats) > 0 {
		if err = c.SetFormats(sc.Formats); err != nil {
			return nil, err
		}
	}
	if len(sc.Endpoints) > 0 {
		if err = c.SetEndpoints(sc.Endpoints); err != nil {
			return nil, err
		}
	}
	if sc.InlineImages {
		if err = c.SetInlineImages(true); err != nil {
			return nil, err
		}
	}
	if sc.Disabled {
		if err = c.Disable(); err != nil {
			return nil, err
		}
	}
	if err = c.RotateKey(domain.DeployCredential(string(id))); err != nil {
		return nil, err
	}
	return c, nil
}
