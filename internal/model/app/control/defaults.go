package control

import (
	"context"
	"fmt"
	"slices"
	"sync"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// DeploymentDefaults are the catalog and providers every owner starts
// with and the model an empty request resolves to. Providers and Catalog
// are taken as given: DefaultProviders and DefaultCatalog apply the old
// fallback to the built-in lists. The deployment's own channels are not
// among them: they are SystemChannels, served to every owner uncopied.
type DeploymentDefaults struct {
	Providers     []DefaultProvider
	DefaultModel  string         // a catalog client key
	Catalog       []DefaultModel // configured static catalog (mutually exclusive with UseBuiltins)
	UseBuiltins   bool           // true to read the live built-in catalog dynamically
	ChannelModels []string       // unique model IDs served by deployment channels
}

// BaseCatalog returns the base default catalog (the built-in catalog from b
// when UseBuiltins is set, else Catalog) without deployment-channel-only additions.
func (c DeploymentDefaults) BaseCatalog(b domain.ModelBundle) []DefaultModel {
	if c.UseBuiltins {
		return builtinCatalog(b)
	}
	return slices.Clone(c.Catalog)
}

// EffectiveCatalog returns the effective default catalog: the built-in
// catalog from b when UseBuiltins is set, else Catalog, followed by any
// deployment-channel models absent from it.
func (c DeploymentDefaults) EffectiveCatalog(b domain.ModelBundle) []DefaultModel {
	out := c.BaseCatalog(b)
	for _, id := range c.ChannelModels {
		if !slices.ContainsFunc(out, func(m DefaultModel) bool { return m.ID == id }) {
			out = append(out, DefaultModel{ID: id, Name: id})
		}
	}
	return out
}

type DefaultModel struct {
	ID            string // the client key
	Name          string
	Description   string
	ContextWindow int
	SweetSpot     int
	Caps          domain.Capabilities
}

// Seed is one owner's copy of the defaults. Placed are the channels stored
// in the channel order, in that order: the providers, at the positions the
// old ones took.
type Seed struct {
	Channels []*domain.Channel
	Models   []*domain.CatalogModel
	Placed   []domain.ChannelID
}

// DefaultsRepo materialises an owner's defaults once. Materialize writes
// a per-owner marker first and the seed only when the marker was absent,
// in one transaction; it reports whether it wrote it.
type DefaultsRepo interface {
	Materialized(ctx context.Context, owner kernel.OwnerID) (bool, error)
	Materialize(ctx context.Context, owner kernel.OwnerID, seed Seed) (bool, error)
	EnsureModels(ctx context.Context, owner kernel.OwnerID, models []*domain.CatalogModel) error
	ModelByKey(ctx context.Context, scope domain.Scope, key string) (*domain.CatalogModel, error)
}

type ownerModelKey struct {
	owner kernel.OwnerID
	key   string
}

// Defaults builds each owner's copy of the deployment defaults.
type Defaults struct {
	cfg  DeploymentDefaults
	repo DefaultsRepo
	opts Config
	// done holds the owners whose marker was seen; the marker is never
	// removed, so they need no further read.
	done sync.Map
	// officialDone tracks (owner, key) pairs whose gated deployment-only seed
	// row has already been ensured in this process.
	officialDone sync.Map
}

func NewDefaults(cfg DeploymentDefaults, repo DefaultsRepo, opts ...Option) *Defaults {
	return &Defaults{cfg: cfg, repo: repo, opts: Collect(opts...)}
}

// Ensure materialises the owner's defaults unless done before. Concurrent
// first reads may each build a copy; only one is written.
func (d *Defaults) Ensure(ctx context.Context, owner kernel.OwnerID) error {
	return d.ensure(ctx, owner, false)
}

func (d *Defaults) ensure(ctx context.Context, owner kernel.OwnerID, omitChannelModels bool) error {
	if _, ok := d.done.Load(owner); ok {
		return nil
	}
	done, err := d.repo.Materialized(ctx, owner)
	if err != nil {
		return err
	}
	if !done {
		seed, err := d.build(owner, omitChannelModels)
		if err != nil {
			return err
		}
		if _, err := d.repo.Materialize(ctx, owner, seed); err != nil {
			return err
		}
	}
	d.done.Store(owner, struct{}{})
	return nil
}

// EnsureOfficial idempotently inserts any deployment-only models currently
// served to owner under acc that have not yet been ensured in this process.
func (d *Defaults) EnsureOfficial(ctx context.Context, owner kernel.OwnerID, system *SystemChannels, acc ChannelAccess) error {
	if owner == "" || system == nil || !system.ModelGated() {
		return nil
	}
	scope := domain.OwnerScope(owner)
	var missing []*domain.CatalogModel
	var keys []string
	for _, k := range system.officialOnlyKeys {
		if !system.servesAllowed(k, acc) {
			continue
		}
		if _, ok := d.officialDone.Load(ownerModelKey{owner: owner, key: k}); ok {
			continue
		}
		m, err := newKeyedModel(scope, k, k, 0, 0, 0, "", domain.Capabilities{})
		if err != nil {
			return fmt.Errorf("model: official model %q: %w", k, err)
		}
		missing = append(missing, m)
		keys = append(keys, k)
	}
	if len(missing) == 0 {
		return nil
	}
	if err := d.repo.EnsureModels(ctx, owner, missing); err != nil {
		return err
	}
	for _, k := range keys {
		d.officialDone.Store(ownerModelKey{owner: owner, key: k}, struct{}{})
	}
	return nil
}

// ForgetOfficial clears the in-process seed cache for (owner, key) after the
// owner deletes a personal model sharing that key.
func (d *Defaults) ForgetOfficial(owner kernel.OwnerID, key string) {
	if d == nil || owner == "" || key == "" {
		return
	}
	d.officialDone.Delete(ownerModelKey{owner: owner, key: key})
}

// Build returns fresh aggregates of the defaults for owner: nothing is
// shared between owners or calls.
func (d *Defaults) Build(_ context.Context, owner kernel.OwnerID) (Seed, error) {
	return d.build(owner, false)
}

func (d *Defaults) build(owner kernel.OwnerID, omitChannelModels bool) (Seed, error) {
	scope := domain.OwnerScope(owner)
	b := d.opts.Bundle()
	cat := d.cfg.EffectiveCatalog(b)
	if omitChannelModels {
		cat = d.cfg.BaseCatalog(b)
	}
	models, err := buildDefaultModels(scope, cat)
	if err != nil {
		return Seed{}, err
	}
	seed := Seed{Models: models}
	for _, dp := range d.cfg.Providers {
		c, err := newProvider(scope, dp)
		if err != nil {
			return Seed{}, err
		}
		seed.Channels = append(seed.Channels, c)
		seed.Placed = append(seed.Placed, c.ID())
	}
	return seed, nil
}

// newProvider is a disabled channel without a key that calls through the
// first servable listed format (openai when none is).
func newProvider(scope domain.Scope, dp DefaultProvider) (*domain.Channel, error) {
	primary := domain.FormatOpenAI
	if i := slices.IndexFunc(dp.Formats, domain.Servable); i >= 0 {
		primary = dp.Formats[i]
	}
	c, err := domain.NewChannel(domain.ChannelID(MintID("ch")), scope, dp.Name, dp.BaseURL, primary,
		domain.Location{Kind: egressdomain.LocationServer}, domain.NoCredential(), nil)
	if err == nil {
		err = c.SetClientKey(dp.ID)
	}
	if err == nil {
		err = c.SetFormats(dp.Formats)
	}
	if err == nil {
		err = c.Disable()
	}
	if err != nil {
		return nil, fmt.Errorf("model: default provider %q: %w", dp.ID, err)
	}
	return c, nil
}

func (d *Defaults) catalogWithBundle(b domain.ModelBundle) []DefaultModel {
	return d.cfg.EffectiveCatalog(b)
}

// modelsFor returns the default catalog models visible to scope under acc.
func (d *Defaults) modelsFor(scope domain.Scope, system *SystemChannels, acc ChannelAccess) ([]*domain.CatalogModel, error) {
	b := d.opts.Bundle()
	if system == nil || !system.ModelGated() {
		return buildDefaultModels(scope, d.catalogWithBundle(b))
	}
	cat := d.cfg.BaseCatalog(b)
	for _, id := range d.cfg.ChannelModels {
		if !slices.ContainsFunc(cat, func(m DefaultModel) bool { return m.ID == id }) && system.servesAllowed(id, acc) {
			cat = append(cat, DefaultModel{ID: id, Name: id})
		}
	}
	return buildDefaultModels(scope, cat)
}

func buildDefaultModels(scope domain.Scope, cat []DefaultModel) ([]*domain.CatalogModel, error) {
	out := make([]*domain.CatalogModel, 0, len(cat))
	for _, dm := range cat {
		m, err := newKeyedModel(scope, dm.ID, dm.Name, dm.ContextWindow, 0, 0, "", dm.Caps)
		if err != nil {
			return nil, fmt.Errorf("model: default model %q: %w", dm.ID, err)
		}
		m.SetDescription(dm.Description)
		out = append(out, m)
	}
	return out, nil
}

// DefaultModelKey returns the configured deployment default catalog model key.
func (d *Defaults) DefaultModelKey() string { return d.cfg.DefaultModel }

// DefaultModel is the owner's catalog model the deployment default names;
// ErrNotFound when none is configured or the owner deleted it.
func (d *Defaults) DefaultModel(ctx context.Context, owner kernel.OwnerID) (domain.ModelID, error) {
	return d.DefaultModelFor(ctx, owner, nil, ChannelAccess{})
}

func (d *Defaults) DefaultModelFor(ctx context.Context, owner kernel.OwnerID, system *SystemChannels, acc ChannelAccess) (domain.ModelID, error) {
	if d.cfg.DefaultModel == "" {
		return "", fmt.Errorf("%w: no deployment default model", ErrNotFound)
	}
	if err := d.ensure(ctx, owner, system != nil && system.ModelGated()); err != nil {
		return "", err
	}
	if err := d.EnsureOfficial(ctx, owner, system, acc); err != nil {
		return "", err
	}
	m, err := d.repo.ModelByKey(ctx, domain.OwnerScope(owner), d.cfg.DefaultModel)
	if err != nil {
		return "", err
	}
	return m.ID(), nil
}
