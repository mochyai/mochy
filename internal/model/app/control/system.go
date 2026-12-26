package control

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// SystemKeyPrefix namespaces a deployment channel's client key, and its
// channel id, apart from an owner's providers (old managed: provider ids).
const SystemKeyPrefix = "managed:"

// SystemChannel is a channel the deployment serves with its own key to
// every owner (old ManagedChannel). It is held in memory only, from the
// configuration this process started with: no owner has a copy, so a
// changed key, model list or label reaches everyone on restart.
type SystemChannel struct {
	Formats                []domain.Format
	Endpoints              domain.Endpoints
	Params                 domain.DialectParams
	Disabled, InlineImages bool
	Sources                []SystemChannel
	Retry                  *domain.RetryPolicy
	ID                     string // the configuration's id; the client key is SystemKeyPrefix+ID
	Name                   string // "" is ID
	Label                  string // a short tag beside the name; "" for none
	Format                 domain.Format
	BaseURL                string
	Key                    kernel.Secret
	Models                 []SystemListing
	// Grant, when set, gives each owner a balance of that many credits on
	// the channel on first use, which its requests are admitted against
	// and charged to; nil is no balance (old CreditPolicy).
	Grant *float64
	// UserIDField, when set, is the request body field each request
	// carries the owner's stable hash in (userHash); "" sends none.
	UserIDField string
}

// SystemListing serves the catalog model with client key Model as Upstream
// ("" is Model) at Price. A model may be listed twice, under two upstream
// ids, each at its own price.
type SystemListing struct {
	SourceOrder     []domain.BindingRef
	Formats         []domain.Format
	formats         domain.FormatSet
	Model, Upstream string
	Price           Price
}

// Price is in credits per million tokens of each kind (old ModelPrice).
type Price struct {
	Input, Cached, CacheWrite, Output float64
}

func (p Price) Usage() usagedomain.Price {
	return usagedomain.Price{Input: usagedomain.ToMicro(p.Input), Cached: usagedomain.ToMicro(p.Cached),
		CacheWrite: usagedomain.ToMicro(p.CacheWrite), Output: usagedomain.ToMicro(p.Output)}
}

// systemEntry is a SystemChannel with its prices and grant in usage's
// units, converted once.
type systemEntry struct {
	SystemChannel
	group   *sourceGroup
	id      domain.ChannelID
	channel *domain.Channel
	metered *usageapp.Metered
	prices  map[[2]string]usagedomain.Price // by catalog client key and upstream
}

// SystemChannels are the deployment's channels and the key owners are
// hashed under. The zero value has none.
type SystemChannels struct {
	entries []systemEntry
	hashKey []byte
	health  *systemHealth
}

// NewSystemChannels builds the deployment's channels; none is a valid,
// empty set. hashKey is the deployment's secret the owner hashes of
// UserIDField are keyed by.
func NewSystemChannels(cs []SystemChannel, hashKey []byte) (*SystemChannels, error) {
	return newSystemChannels(cs, hashKey, SystemKeyPrefix)
}
func newSystemChannels(cs []SystemChannel, hashKey []byte, prefix string) (*SystemChannels, error) {
	s := &SystemChannels{hashKey: hashKey, health: newSystemHealth()}
	for _, sc := range cs {
		if sc.Name == "" {
			sc.Name = sc.ID
		}
		id := domain.ChannelID(prefix + sc.ID)
		if sc.ID == "" || s.entry(id) != nil {
			return nil, fmt.Errorf("empty or duplicate deployment channel ID %q", sc.ID)
		}
		e := systemEntry{id: id, prices: map[[2]string]usagedomain.Price{}}
		if sc.Sources != nil {
			if len(sc.Sources) == 0 {
				return nil, fmt.Errorf("deployment channel %q needs a source", sc.ID)
			}
			if sc.Format != "" || sc.BaseURL != "" || sc.Key.Reveal() != "" || len(sc.Formats) > 0 || len(sc.Endpoints) > 0 || len(sc.Params) > 0 || sc.InlineImages || sc.Disabled || sc.UserIDField != "" {
				return nil, fmt.Errorf("transport settings belong on sources of %q", sc.ID)
			}
			g, err := compileGroup(sc, hashKey)
			if err != nil {
				return nil, err
			}
			e.group = g
		} else {
			if sc.Retry != nil {
				return nil, fmt.Errorf("retry belongs on the aggregate entry or deployment")
			}
			c, err := sourceChannel(id, sc)
			if err != nil {
				return nil, fmt.Errorf("deployment channel %q: %w", sc.ID, err)
			}
			e.channel = c
		}
		if sc.Grant != nil {
			e.metered = &usageapp.Metered{Grant: usagedomain.ToMicro(*sc.Grant)}
		}
		sc.Models = slices.Clone(sc.Models)
		for i, l := range sc.Models {
			if len(l.SourceOrder) > 0 && e.group == nil {
				return nil, fmt.Errorf("source order requires an aggregate channel: %q", sc.ID)
			}
			if len(l.Formats) > 0 {
				set, err := domain.NewFormatSet(l.Formats)
				if err != nil || e.channel == nil || !set.SubsetOf(e.channel.Formats()) {
					return nil, domain.ErrInvalidFormats
				}
				sc.Models[i].formats = set
			}
			if l.Upstream == "" {
				sc.Models[i].Upstream = l.Model
			}
			key := [2]string{l.Model, sc.Models[i].Upstream}
			if e.group != nil {
				key[1] = l.Model
			}
			if _, ok := e.prices[key]; !ok {
				e.prices[key] = l.Price.Usage()
			}
		}
		e.SystemChannel = sc
		s.entries = append(s.entries, e)
	}
	return s, nil
}

// bindings are the deployment's bindings of the catalog model with client
// key model, in configuration order, with their channels.
func (s *SystemChannels) Bindings(model string) ([]domain.ModelBinding, map[domain.ChannelID]*domain.Channel) {
	var out []domain.ModelBinding
	var chans map[domain.ChannelID]*domain.Channel
	for _, e := range s.entries {
		for _, l := range e.Models {
			if l.Model != model {
				continue
			}
			if chans == nil {
				chans = map[domain.ChannelID]*domain.Channel{}
			}
			if e.channel != nil {
				chans[e.id] = e.channel
			}
			out = append(out, domain.ModelBinding{Channel: e.id, Upstream: l.Upstream, Formats: l.formats})
		}
	}
	return out, chans
}

// serves reports whether a deployment channel lists the catalog model with
// client key model.
func (s *SystemChannels) serves(model string) bool {
	return slices.ContainsFunc(s.entries, func(e systemEntry) bool {
		return slices.ContainsFunc(e.Models, func(l SystemListing) bool { return l.Model == model })
	})
}

// terms are what the deployment serves model as upstream on channel ch
// at: the price frozen into the request's usage and, for a channel with a
// grant, the balance it is admitted against. An owner's channel is free.
func (s *SystemChannels) Terms(ch domain.ChannelID, model, upstream string) (usagedomain.Price, *usageapp.Metered) {
	e := s.entry(ch)
	if e == nil {
		return usagedomain.Price{}, nil
	}
	return e.prices[[2]string{model, upstream}], e.metered
}

// Transport wraps rt to send owner's hash on channel ch when the channel
// names a UserIDField; rt itself for every other channel.
func (s *SystemChannels) Transport(rt http.RoundTripper, ch domain.ChannelID, owner kernel.OwnerID) http.RoundTripper {
	e := s.entry(ch)
	if e == nil || e.UserIDField == "" {
		return rt
	}
	return withUserField(rt, e.UserIDField, userHash(s.hashKey, owner))
}

// UserID returns the stable opaque end-user hash for owner under the
// deployment's hash key, or "" when no key or owner is present.
func (s *SystemChannels) UserID(owner kernel.OwnerID) string {
	if owner == "" || len(s.hashKey) == 0 {
		return ""
	}
	return userHash(s.hashKey, owner)
}

// HasChannel reports whether ch is a registered deployment channel.
func (s *SystemChannels) HasChannel(ch domain.ChannelID) bool {
	return s.entry(ch) != nil
}

// GroupPolicy returns the inner retry policy for an aggregate system channel.
func (s *SystemChannels) GroupPolicy(ch domain.ChannelID) domain.RetryPolicy {
	if e := s.entry(ch); e != nil && e.group != nil {
		return e.group.policy
	}
	return domain.RetryPolicy{}
}

// GroupSource resolves the backing source SystemChannels and source ID for an
// aggregate channel's leaf candidate.
func (s *SystemChannels) GroupSource(pub, leaf domain.ChannelID) (*SystemChannels, string) {
	pe := s.entry(pub)
	if pe == nil || pe.group == nil {
		return nil, ""
	}
	src := pe.group.sources
	if se := src.entry(leaf); se != nil {
		return src, se.ID
	}
	return src, ""
}

// GroupSourceID returns the configured source id for an aggregate leaf
// candidate, falling back to string(leaf) when absent.
func (s *SystemChannels) GroupSourceID(pub, leaf domain.ChannelID) string {
	if pe := s.entry(pub); pe != nil && pe.group != nil {
		if se := pe.group.sources.entry(leaf); se != nil {
			return se.ID
		}
	}
	return string(leaf)
}

func (s *SystemChannels) entry(ch domain.ChannelID) *systemEntry {
	for i := range s.entries {
		if s.entries[i].id == ch {
			return &s.entries[i]
		}
	}
	return nil
}

// Metered yields channel IDs and initial micro-credit grants in configuration
// order. Zero is a metered grant. An absent grant has no balance.
func (s *SystemChannels) Metered(yield func(string, int64) bool) {
	for i := range s.entries {
		e := &s.entries[i]
		if e.metered != nil && e.metered.Grant >= 0 && !yield(string(e.id), e.metered.Grant) {
			return
		}
	}
}

// Keys are the deployment channels' client keys in configuration order.
func (s *SystemChannels) Keys() []string {
	out := make([]string, len(s.entries))
	for i, e := range s.entries {
		out[i] = string(e.id)
	}
	return out
}

// Reserved reports whether key is a deployment channel's, which an owner's
// channel cannot take: the channel order could no longer tell them apart.
func (s *SystemChannels) Reserved(key string) bool { return slices.Contains(s.Keys(), key) }

// Resolve is the key of the deployment channel a RefDeploy names, as the
// configuration holds it now; ErrCredentialNotFound when the channel is
// not configured or has no key.
func (s *SystemChannels) Resolve(_ context.Context, _ domain.Binding, ref domain.CredentialRef) (kernel.Secret, error) {
	if ref.Kind != domain.RefDeploy {
		return kernel.Secret{}, fmt.Errorf("%w: kind %q", ErrUnsupportedRef, ref.Kind)
	}
	id := string(ref.Payload)
	i := slices.IndexFunc(s.entries, func(e systemEntry) bool { return string(e.id) == id })
	if i < 0 || s.entries[i].Key.Reveal() == "" {
		return kernel.Secret{}, fmt.Errorf("%w: deployment channel %q has no key", ErrCredentialNotFound, id)
	}
	return s.entries[i].Key, nil
}

// OfficialModelPrice is a deployment model's credit price per million tokens.
type OfficialModelPrice struct {
	Input      float64
	Cached     float64
	CacheWrite float64
	Output     float64
}

// OfficialModel is a deployment channel's catalog model with its configured
// price and rolling health snapshot.
type OfficialModel struct {
	ID     string
	Price  OfficialModelPrice
	Health OfficialModelHealth
}

// OfficialChannel is a deployment channel as an owner sees it.
type OfficialChannel struct {
	Key, Name, Label string
	Models           []string        // catalog model client keys, as configured
	ModelDetails     []OfficialModel // deduplicated by model key, in configured order
	// Grant is each owner's first balance on it in micro-credits, nil for
	// a channel without a balance; usage's Balance reads the owner's.
	Grant *int64
	// Position is the channel's index in the owner's channel order; nil
	// when the owner never placed it (it goes after their channels).
	Position *int
}

// officials lists the deployment channels at their places in order, the
// owner's channel order by client key.
func (s *SystemChannels) officials(order []string, now time.Time) []OfficialChannel {
	out := make([]OfficialChannel, 0, len(s.entries))
	for _, e := range s.entries {
		o := OfficialChannel{
			Key:          string(e.id),
			Name:         e.Name,
			Label:        e.Label,
			Models:       []string{},
			ModelDetails: []OfficialModel{},
		}
		seen := make(map[string]bool, len(e.Models))
		for _, l := range e.Models {
			o.Models = append(o.Models, l.Model)
			if seen[l.Model] {
				continue
			}
			seen[l.Model] = true
			o.ModelDetails = append(o.ModelDetails, OfficialModel{
				ID: l.Model,
				Price: OfficialModelPrice{
					Input:      l.Price.Input,
					Cached:     l.Price.Cached,
					CacheWrite: l.Price.CacheWrite,
					Output:     l.Price.Output,
				},
				Health: s.health.Snapshot(o.Key, l.Model, now),
			})
		}
		if i := slices.Index(order, o.Key); i >= 0 {
			o.Position = &i
		}
		if e.metered != nil {
			g := e.metered.Grant
			o.Grant = &g
		}
		out = append(out, o)
	}
	return out
}
