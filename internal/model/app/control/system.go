package control

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// ChannelAccess reports which deployment channels an owner may see and use.
// A nil Allow permits every configured deployment channel.
type ChannelAccess struct {
	Allow func(channelKey string) bool
}

// Allows reports whether channelKey is visible and usable under this decision.
func (a ChannelAccess) Allows(channelKey string) bool {
	return a.Allow == nil || a.Allow(channelKey)
}

// ChannelGate resolves an owner's deployment-channel visibility.
type ChannelGate func(ctx context.Context, owner kernel.OwnerID) (ChannelAccess, error)

// ParseCurrency normalizes an optional ISO 4217 display currency code.
// Empty means unspecified; non-empty values must be exactly 3 ASCII letters.
func ParseCurrency(raw string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return "", nil
	}
	if len(s) != 3 {
		return "", fmt.Errorf("invalid currency %q: want 3 ASCII letters", raw)
	}
	for i := range len(s) {
		if s[i] < 'A' || s[i] > 'Z' {
			return "", fmt.Errorf("invalid currency %q: want 3 ASCII letters", raw)
		}
	}
	return s, nil
}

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
	Currency               string // optional ISO 4217 display currency code (e.g. CNY, USD)
	Format                 domain.Format
	BaseURL                string
	Key                    kernel.Secret
	Models                 []SystemListing
	// Grant, when set, gives each owner a balance of that many credits on
	// the channel on first use, which its requests are admitted against
	// and charged to; nil is no balance (old CreditPolicy).
	Grant *float64
	// CreditPool, when set, shares one credit balance key (prefix+CreditPool)
	// across multiple metered channels. Requires Grant != nil.
	CreditPool string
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

// systemEntry is a SystemChannel with its prices and grant in usage's
// units, converted once.
type systemEntry struct {
	SystemChannel
	group      *sourceGroup
	id         domain.ChannelID
	balanceKey string
	channel    *domain.Channel
	metered    *usageapp.Metered
	prices     map[[2]string]compiledPrice // by catalog client key and upstream
}

// SystemChannels are the deployment's channels and the key owners are
// hashed under. The zero value has none.
type SystemChannels struct {
	entries          []systemEntry
	hashKey          []byte
	health           *systemHealth
	gate             ChannelGate
	officialOnly     map[string]bool
	officialOnlyKeys []string
}

// SetGate installs the optional owner-level deployment-channel visibility gate.
// Must be called during startup before serving traffic.
func (s *SystemChannels) SetGate(g ChannelGate) {
	s.gate = g
}

// SetOfficialOnly records catalog model keys introduced solely by deployment
// channels (absent from the base catalog). Must be called before serving traffic.
func (s *SystemChannels) SetOfficialOnly(keys []string) {
	if len(keys) == 0 {
		s.officialOnly = nil
		s.officialOnlyKeys = nil
		return
	}
	m := make(map[string]bool, len(keys))
	ordered := make([]string, 0, len(keys))
	for _, k := range keys {
		if !m[k] {
			m[k] = true
			ordered = append(ordered, k)
		}
	}
	s.officialOnly = m
	s.officialOnlyKeys = ordered
}

func (s *SystemChannels) Access(ctx context.Context, owner kernel.OwnerID) (ChannelAccess, error) {
	if len(s.entries) == 0 || s.gate == nil {
		return ChannelAccess{}, nil
	}
	return s.gate(ctx, owner)
}

func (s *SystemChannels) Allows(ctx context.Context, owner kernel.OwnerID, channelKey string) (bool, error) {
	acc, err := s.Access(ctx, owner)
	if err != nil {
		return false, err
	}
	return acc.Allows(channelKey), nil
}

// ModelVisibleOf is the single owner of deployment-only model visibility once
// acc has been resolved: base/user models and owner-created or owner-bound
// models stay visible; deployment-only seed models without personal ownership
// require a visible deployment channel serving them.
func (s *SystemChannels) ModelVisibleOf(acc ChannelAccess, modelKey string, personal bool) bool {
	if !s.officialOnly[modelKey] || personal {
		return true
	}
	return s.servesAllowed(modelKey, acc)
}

func (s *SystemChannels) modelVisible(ctx context.Context, owner kernel.OwnerID, modelKey string, personal bool) (bool, error) {
	if s.gate == nil || !s.officialOnly[modelKey] || personal {
		return true, nil
	}
	acc, err := s.Access(ctx, owner)
	if err != nil {
		return false, err
	}
	return s.ModelVisibleOf(acc, modelKey, personal), nil
}

func (s *SystemChannels) InvolvesModel(modelKey string) bool {
	return s.officialOnly[modelKey] || s.serves(modelKey)
}

func (s *SystemChannels) IsOfficialOnly(modelKey string) bool {
	return s.officialOnly[modelKey]
}

// filterPriority removes hidden deployment channels from outward priority
// projections without mutating the underlying persisted preference.
func (s *SystemChannels) filterPriority(acc ChannelAccess, p domain.Priority) domain.Priority {
	if len(p.Order) == 0 || s.gate == nil {
		return p
	}
	var filtered []domain.BindingRef
	for i, ref := range p.Order {
		if s.ChannelHidden(acc, ref.Channel) {
			if filtered == nil {
				filtered = make([]domain.BindingRef, 0, len(p.Order)-1)
				filtered = append(filtered, p.Order[:i]...)
			}
			continue
		}
		if filtered != nil {
			filtered = append(filtered, ref)
		}
	}
	if filtered == nil {
		return p
	}
	p.Order = filtered
	return p
}

func (s *SystemChannels) visibleKeysOf(acc ChannelAccess) []string {
	out := make([]string, 0, len(s.entries))
	for _, e := range s.entries {
		if acc.Allows(string(e.id)) {
			out = append(out, string(e.id))
		}
	}
	return out
}

func (s *SystemChannels) visibleKeys(ctx context.Context, owner kernel.OwnerID) ([]string, error) {
	acc, err := s.Access(ctx, owner)
	if err != nil {
		return nil, err
	}
	return s.visibleKeysOf(acc), nil
}

// NewSystemChannels builds the deployment's channels; none is a valid,
// empty set. hashKey is the deployment's secret the owner hashes of
// UserIDField are keyed by.
func NewSystemChannels(cs []SystemChannel, hashKey []byte) (*SystemChannels, error) {
	return newSystemChannels(cs, hashKey, SystemKeyPrefix)
}
func validateCreditPool(prefix, pool string) error {
	if len(prefix)+len(pool) > usagedomain.MaxRequestIDLen {
		return fmt.Errorf("credits.pool %q exceeds maximum length", pool)
	}
	for _, r := range pool {
		if r == '/' || unicode.IsSpace(r) || r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid credits.pool %q", pool)
		}
	}
	return nil
}

func newSystemChannels(cs []SystemChannel, hashKey []byte, prefix string) (*SystemChannels, error) {
	type poolSpec struct {
		grant    int64
		currency string
	}
	s := &SystemChannels{hashKey: hashKey, health: newSystemHealth()}
	pools := map[string]poolSpec{}
	for _, sc := range cs {
		if sc.Name == "" {
			sc.Name = sc.ID
		}
		id := domain.ChannelID(prefix + sc.ID)
		if sc.ID == "" || s.entry(id) != nil {
			return nil, fmt.Errorf("empty or duplicate deployment channel ID %q", sc.ID)
		}
		cur, err := ParseCurrency(sc.Currency)
		if err != nil {
			return nil, fmt.Errorf("deployment channel %q: %w", sc.ID, err)
		}
		sc.Currency = cur
		rawPool := sc.CreditPool
		sc.CreditPool = strings.TrimSpace(rawPool)
		if rawPool != "" && sc.CreditPool == "" {
			return nil, fmt.Errorf("deployment channel %q: invalid credits.pool %q", sc.ID, rawPool)
		}
		if sc.CreditPool != "" {
			if sc.Grant == nil {
				return nil, fmt.Errorf("deployment channel %q: credits.pool requires credits.grant", sc.ID)
			}
			if err := validateCreditPool(prefix, sc.CreditPool); err != nil {
				return nil, fmt.Errorf("deployment channel %q: %w", sc.ID, err)
			}
		}
		e := systemEntry{id: id, prices: map[[2]string]compiledPrice{}}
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
			grantMicro := usagedomain.ToMicro(*sc.Grant)
			balanceKey := string(id)
			if sc.CreditPool != "" {
				balanceKey = prefix + sc.CreditPool
			}
			if prev, ok := pools[balanceKey]; ok {
				if prev.grant != grantMicro {
					return nil, fmt.Errorf("deployment channel %q: credits.pool %q has mismatched grant", sc.ID, balanceKey)
				}
				if prev.currency != sc.Currency {
					return nil, fmt.Errorf("deployment channel %q: credits.pool %q has mismatched currency (%q vs %q)", sc.ID, balanceKey, prev.currency, sc.Currency)
				}
			} else {
				pools[balanceKey] = poolSpec{grant: grantMicro, currency: sc.Currency}
			}
			e.balanceKey = balanceKey
			balID := ""
			if balanceKey != string(id) {
				balID = balanceKey
			}
			e.metered = &usageapp.Metered{Grant: grantMicro, BalanceID: balID}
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
				cp, err := compilePrice(l.Price)
				if err != nil {
					return nil, fmt.Errorf("deployment channel %q model %q: %w", sc.ID, l.Model, err)
				}
				e.prices[key] = cp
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
	return s.BindingsAllowed(model, ChannelAccess{})
}

func (s *SystemChannels) BindingsAllowed(model string, acc ChannelAccess) ([]domain.ModelBinding, map[domain.ChannelID]*domain.Channel) {
	var out []domain.ModelBinding
	var chans map[domain.ChannelID]*domain.Channel
	for _, e := range s.entries {
		if !acc.Allows(string(e.id)) {
			continue
		}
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
	return s.servesAllowed(model, ChannelAccess{})
}

func (s *SystemChannels) servesAllowed(model string, acc ChannelAccess) bool {
	return slices.ContainsFunc(s.entries, func(e systemEntry) bool {
		return acc.Allows(string(e.id)) && slices.ContainsFunc(e.Models, func(l SystemListing) bool { return l.Model == model })
	})
}

// Terms returns the effective micro-credit price at now (using any installed
// dynamic PriceAt hook; base rates when unset or now is zero) and metering
// policy for channel ch. An owner's channel is free.
func (s *SystemChannels) Terms(ch domain.ChannelID, model, upstream string, now time.Time) (usagedomain.Price, *usageapp.Metered) {
	e := s.entry(ch)
	if e == nil {
		return usagedomain.Price{}, nil
	}
	cp, ok := e.prices[[2]string{model, upstream}]
	if !ok {
		return usagedomain.Price{}, e.metered
	}
	if cp.priceAt != nil && !now.IsZero() {
		return cp.priceAt(now).Usage(), e.metered
	}
	return cp.usage.Clone(), e.metered
}

// Listings returns read-only metadata for every configured model listing across
// all deployment channels without exposing credentials or internal source channels.
func (s *SystemChannels) Listings() []DeploymentListing {
	var out []DeploymentListing
	for _, e := range s.entries {
		seen := make(map[[2]string]bool, len(e.Models))
		for _, l := range e.Models {
			key := [2]string{l.Model, l.Upstream}
			if e.group != nil {
				key[1] = l.Model
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			var baseOrder []domain.BindingRef
			if e.group != nil {
				baseOrder = slices.Clone(e.group.routes[l.Model].base)
			}
			out = append(out, DeploymentListing{
				Binding:   ChannelModelBinding{Channel: e.id, Model: l.Model, Upstream: key[1]},
				ChannelID: e.ID,
				Aggregate: e.group != nil,
				Price:     e.prices[key].base.Clone(),
				BaseOrder: baseOrder,
			})
		}
	}
	return out
}

// ResolveGroupSourceOrder validates and resolves configured source references
// against aggregate deployment channel ch and published model into internal
// source ChannelIDs.
func (s *SystemChannels) ResolveGroupSourceOrder(ch domain.ChannelID, model string, prefs []domain.BindingRef) ([]domain.BindingRef, error) {
	e := s.entry(ch)
	if e == nil {
		return nil, fmt.Errorf("unknown deployment channel %q", ch)
	}
	if e.group == nil {
		return nil, fmt.Errorf("source order requires an aggregate channel: %q", e.ID)
	}
	for _, l := range e.Models {
		if l.Model != model {
			continue
		}
		bindings, _ := e.group.sources.Bindings(l.Upstream)
		return resolveSourceOrder(prefs, bindings, e.group.byID, l.Model)
	}
	return nil, fmt.Errorf("unknown published model %q in %q", model, e.ID)
}

// SetListingPolicies installs optional dynamic pricing and aggregate
// source-order hooks for configured deployment listings. Must be called during
// startup before serving traffic.
func (s *SystemChannels) SetListingPolicies(policies map[ChannelModelBinding]ListingPolicy) error {
	for b, pol := range policies {
		e := s.entry(b.Channel)
		if e == nil {
			return fmt.Errorf("listing policy references unknown channel %q", b.Channel)
		}
		key := [2]string{b.Model, b.Upstream}
		cp, ok := e.prices[key]
		if !ok {
			return fmt.Errorf("listing policy references unknown model %q (%q) on %q", b.Model, b.Upstream, e.ID)
		}
		if pol.SourceOrderAt != nil {
			if e.group == nil {
				return fmt.Errorf("source order policy requires an aggregate channel: %q", e.ID)
			}
			if _, ok := e.group.routes[b.Model]; !ok {
				return fmt.Errorf("source order policy references unknown published model %q on %q", b.Model, e.ID)
			}
		}
		if pol.PriceAt != nil {
			cp.priceAt = pol.PriceAt
			e.prices[key] = cp
		}
		if pol.SourceOrderAt != nil {
			mso := e.group.routes[b.Model]
			mso.policy = pol.SourceOrderAt
			e.group.routes[b.Model] = mso
		}
	}
	return nil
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
	if _, id := s.GroupSource(pub, leaf); id != "" {
		return id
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

// Metered yields metered deployment channel IDs with their initial
// micro-credit grants in configuration order.
// Zero is a metered grant. An absent grant has no balance.
func (s *SystemChannels) Metered(yield func(string, int64) bool) {
	for i := range s.entries {
		e := &s.entries[i]
		if e.metered == nil || e.metered.Grant < 0 {
			continue
		}
		if !yield(string(e.id), e.metered.Grant) {
			return
		}
	}
}

// BalanceKeys maps every metered deployment channel ID to its effective
// balance key. Returns nil when no metered channels exist.
func (s *SystemChannels) BalanceKeys() map[string]string {
	var out map[string]string
	for _, e := range s.entries {
		if e.metered == nil || e.balanceKey == "" {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[string(e.id)] = e.balanceKey
	}
	return out
}

// Keys are the deployment channels' client keys in configuration order.
func (s *SystemChannels) Keys() []string {
	out := make([]string, len(s.entries))
	for i, e := range s.entries {
		out[i] = string(e.id)
	}
	return out
}

func (s *SystemChannels) ModelGated() bool {
	return s.gate != nil && len(s.officialOnly) > 0
}

func (s *SystemChannels) requireModelVisible(ctx context.Context, owner kernel.OwnerID, m *domain.CatalogModel) error {
	visible, err := s.modelVisible(ctx, owner, m.ClientKey(), m.Personal())
	if err != nil {
		return err
	}
	if !visible {
		return ErrNotFound
	}
	return nil
}

// projectModel enforces model visibility and filters hidden deployment channels
// from outward Priority.Order with at most one ChannelGate lookup.
func (s *SystemChannels) projectModel(ctx context.Context, scope domain.Scope, m *domain.CatalogModel, b domain.ModelBundle) (ModelView, error) {
	if scope.IsSystem() || s.gate == nil {
		return modelViewOf(m, b), nil
	}
	needVisible := s.officialOnly[m.ClientKey()] && !m.Personal()
	needPriority := len(m.Priority().Order) > 0
	if !needVisible && !needPriority {
		return modelViewOf(m, b), nil
	}
	acc, err := s.Access(ctx, scope.Owner())
	if err != nil {
		return ModelView{}, err
	}
	return s.projectModelWith(acc, m, b)
}

func (s *SystemChannels) projectModelWith(acc ChannelAccess, m *domain.CatalogModel, b domain.ModelBundle) (ModelView, error) {
	if !s.ModelVisibleOf(acc, m.ClientKey(), m.Personal()) {
		return ModelView{}, ErrNotFound
	}
	v := modelViewOf(m, b)
	v.Priority = s.filterPriority(acc, v.Priority)
	return v, nil
}

func (s *SystemChannels) ChannelHidden(acc ChannelAccess, id domain.ChannelID) bool {
	return s.entry(id) != nil && !acc.Allows(string(id))
}

// Currencies maps each deployment channel key with a configured display
// currency to its normalized ISO 4217 code. Returns nil when none are set.
func (s *SystemChannels) Currencies() map[string]string {
	var out map[string]string
	for _, e := range s.entries {
		if e.Currency == "" {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[string(e.id)] = e.Currency
	}
	return out
}

// Reserved reports whether key belongs to a deployment channel or shared
// balance pool, which an owner's channel cannot take. When a channel gate is
// installed, the entire deployment prefix is reserved so callers cannot probe
// hidden channel IDs.
func (s *SystemChannels) Reserved(key string) bool {
	if s.gate != nil {
		return strings.HasPrefix(key, SystemKeyPrefix)
	}
	return slices.ContainsFunc(s.entries, func(e systemEntry) bool {
		return string(e.id) == key || (e.balanceKey != "" && e.balanceKey == key)
	})
}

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

// OfficialModel is a deployment channel's catalog model with its configured
// price and rolling health snapshot.
type OfficialModel struct {
	ID     string
	Price  OfficialModelPrice
	Health OfficialModelHealth
}

// OfficialChannel is a deployment channel as an owner sees it.
type OfficialChannel struct {
	Key, Name, Label, Currency string
	// BalanceKey is the effective usage balance key for a metered channel
	// (empty for unmetered channels). Not serialized to clients.
	BalanceKey   string
	Models       []string        // catalog model client keys, as configured
	ModelDetails []OfficialModel // deduplicated by model key, in configured order
	// Grant is each owner's first balance on it in micro-credits, nil for
	// a channel without a balance; usage's Balance reads the owner's.
	Grant *int64
	// Position is the channel's index in the owner's channel order; nil
	// when the owner never placed it (it goes after their channels).
	Position *int
}

// officials lists the deployment channels visible under acc at their places in
// order, the owner's channel order by client key.
func (s *SystemChannels) officials(order []string, now time.Time, acc ChannelAccess) []OfficialChannel {
	out := make([]OfficialChannel, 0, len(s.entries))
	for _, e := range s.entries {
		if !acc.Allows(string(e.id)) {
			continue
		}
		o := OfficialChannel{
			Key:          string(e.id),
			Name:         e.Name,
			Label:        e.Label,
			Currency:     e.Currency,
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
			key := [2]string{l.Model, l.Upstream}
			if e.group != nil {
				key[1] = l.Model
			}
			cp := e.prices[key]
			p := cp.base
			if cp.priceAt != nil && !now.IsZero() {
				p = cp.priceAt(now)
			}
			o.ModelDetails = append(o.ModelDetails, OfficialModel{
				ID:     l.Model,
				Price:  p.Clone(),
				Health: s.health.Snapshot(o.Key, l.Model, now),
			})
		}
		if i := slices.Index(order, o.Key); i >= 0 {
			o.Position = &i
		}
		if e.metered != nil {
			g := e.metered.Grant
			o.Grant = &g
			o.BalanceKey = e.balanceKey
		}
		out = append(out, o)
	}
	return out
}
