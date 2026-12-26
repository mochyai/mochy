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

// EffectiveCatalog returns the effective default catalog: the built-in
// catalog from b when UseBuiltins is set, else Catalog, followed by any
// deployment-channel models absent from it.
func (c DeploymentDefaults) EffectiveCatalog(b domain.ModelBundle) []DefaultModel {
	var out []DefaultModel
	if c.UseBuiltins {
		out = builtinCatalog(b)
	} else {
		out = slices.Clone(c.Catalog)
	}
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
	ModelByKey(ctx context.Context, scope domain.Scope, key string) (*domain.CatalogModel, error)
}

// Defaults builds each owner's copy of the deployment defaults.
type Defaults struct {
	cfg  DeploymentDefaults
	repo DefaultsRepo
	opts Config
	// done holds the owners whose marker was seen; the marker is never
	// removed, so they need no further read.
	done sync.Map
}

func NewDefaults(cfg DeploymentDefaults, repo DefaultsRepo, opts ...Option) *Defaults {
	return &Defaults{cfg: cfg, repo: repo, opts: Collect(opts...)}
}

// Ensure materialises the owner's defaults unless done before. Concurrent
// first reads may each build a copy; only one is written.
func (d *Defaults) Ensure(ctx context.Context, owner kernel.OwnerID) error {
	if _, ok := d.done.Load(owner); ok {
		return nil
	}
	done, err := d.repo.Materialized(ctx, owner)
	if err != nil {
		return err
	}
	if !done {
		seed, err := d.Build(ctx, owner)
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

// Build returns fresh aggregates of the defaults for owner: nothing is
// shared between owners or calls.
func (d *Defaults) Build(_ context.Context, owner kernel.OwnerID) (Seed, error) {
	scope := domain.OwnerScope(owner)
	models, err := d.models(scope)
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

func (d *Defaults) catalog() []DefaultModel {
	return d.catalogWithBundle(d.opts.Bundle())
}

func (d *Defaults) catalogWithBundle(b domain.ModelBundle) []DefaultModel {
	return d.cfg.EffectiveCatalog(b)
}

// models are the default catalog models of scope, unbound.
func (d *Defaults) models(scope domain.Scope) ([]*domain.CatalogModel, error) {
	cat := d.catalog()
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

// DefaultModel is the owner's catalog model the deployment default names;
// ErrNotFound when none is configured or the owner deleted it.
func (d *Defaults) DefaultModel(ctx context.Context, owner kernel.OwnerID) (domain.ModelID, error) {
	if d.cfg.DefaultModel == "" {
		return "", fmt.Errorf("%w: no deployment default model", ErrNotFound)
	}
	if err := d.Ensure(ctx, owner); err != nil {
		return "", err
	}
	m, err := d.repo.ModelByKey(ctx, domain.OwnerScope(owner), d.cfg.DefaultModel)
	if err != nil {
		return "", err
	}
	return m.ID(), nil
}
