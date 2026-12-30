package control

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

type sourceGroup struct {
	orders  map[string][]domain.BindingRef
	sources *SystemChannels
	policy  domain.RetryPolicy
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
	orders := map[string][]domain.BindingRef{}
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
		for _, pref := range l.SourceOrder {
			ch := byID[string(pref.Channel)]
			matched := false
			for _, b := range bindings {
				if b.Channel != ch || pref.Upstream != "" && pref.Upstream != b.Upstream {
					continue
				}
				if slices.Contains(orders[l.Model], b.Ref()) {
					return nil, fmt.Errorf("duplicate binding in source order on %q", l.Model)
				}
				orders[l.Model] = append(orders[l.Model], b.Ref())
				matched = true
			}
			if !matched {
				return nil, fmt.Errorf("unknown binding in source order on %q", l.Model)
			}
		}
		published[l.Model] = true
	}
	return &sourceGroup{orders: orders, sources: inner, policy: p}, nil
}

func (s *SystemChannels) ResolveGroups(bundle domain.ModelBundle, model *domain.CatalogModel, bs []domain.ModelBinding, ready map[domain.Location]domain.Readiness, owner kernel.OwnerID, want kernel.ThinkingLevel, search bool, userPolicy domain.RoutingPolicy) map[domain.BindingRef]*domain.SourceRoute {
	var out map[domain.BindingRef]*domain.SourceRoute
	for _, b := range bs {
		e := s.entry(b.Channel)
		if e.group == nil {
			continue
		}
		bindings, channels := e.group.sources.Bindings(b.Upstream)
		snap := model.Snapshot()
		snap.Caps = model.EffectiveCapabilities(bundle)
		snap.ClientKey = b.Upstream
		snap.Bindings = bindings
		snap.Priority = domain.Priority{Enabled: true, Order: e.group.orders[model.ClientKey()]}
		inner := domain.RestoreCatalogModel(snap)
		var (
			route domain.Route
			err   error
		)
		if search {
			route, err = domain.ResolveSearchWithGroups(bundle, inner, channels, nil, nil, ready, owner, want, nil, userPolicy)
		} else {
			route, err = domain.ResolveWithGroups(bundle, inner, channels, nil, nil, ready, owner, want, nil, userPolicy) // an unavailable internal route marks only its entry unavailable
		}
		var skip domain.SkipReason
		if err != nil {
			route.Candidates = nil
			if search && (errors.Is(err, domain.ErrNoCandidate) || errors.Is(err, domain.ErrNoSearchCandidate)) {
				skip = domain.SkipFormat
			}
		}
		if out == nil {
			out = map[domain.BindingRef]*domain.SourceRoute{}
		}
		out[b.Ref()] = &domain.SourceRoute{Name: e.Name, Model: b.Upstream, Location: domain.Location{Kind: egressdomain.LocationServer}, Candidates: route.Candidates, Skip: skip}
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
