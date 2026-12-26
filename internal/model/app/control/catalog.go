package control

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// ModelView is the outward projection of a catalog model.
type ModelView struct {
	ID                  domain.ModelID
	Key                 string
	Scope               domain.Scope
	Name                string
	Description         string
	ContextWindow       int
	MaxOutput           int
	CompactionThreshold int
	CompactionMode      domain.CompactionMode
	ReferenceModel      string
	Instructions        string
	Bindings            []domain.ModelBinding
	Priority            domain.Priority
	Caps                domain.Capabilities
	Version             int
}

func modelViewOf(m *domain.CatalogModel, b domain.ModelBundle) ModelView {
	return ModelView{ID: m.ID(), Key: m.ClientKey(), Scope: m.Scope(), Name: m.Name(),
		Description: m.Description(), ContextWindow: m.ContextWindow(), MaxOutput: m.MaxOutput(),
		CompactionThreshold: m.CompactionThreshold(), CompactionMode: m.CompactionMode(),
		ReferenceModel: m.ReferenceModel(), Instructions: m.Instructions(),
		Bindings: m.Bindings(), Priority: m.Priority(),
		Caps: m.EffectiveCapabilities(b), Version: m.Version()}
}

// Catalog holds the catalog model commands and queries.
type Catalog struct {
	models   CatalogRepo
	channels ChannelRepo
	listing  ListingQuery
	opts     Config
}

func NewCatalog(models CatalogRepo, channels ChannelRepo, listing ListingQuery, opts ...Option) *Catalog {
	return &Catalog{models: models, channels: channels, listing: listing, opts: Collect(opts...)}
}

// Bundle returns the currently active immutable ModelBundle snapshot for this catalog.
func (s *Catalog) Bundle() domain.ModelBundle { return s.opts.Bundle() }

func (s *Catalog) Get(ctx context.Context, scope domain.Scope, id domain.ModelID) (ModelView, error) {
	return s.GetWithBundle(ctx, scope, id, s.opts.Bundle())
}

// GetWithBundle loads one model and computes its effective capabilities against
// the caller-supplied immutable ModelBundle snapshot.
func (s *Catalog) GetWithBundle(ctx context.Context, scope domain.Scope, id domain.ModelID, b domain.ModelBundle) (ModelView, error) {
	if !scope.IsSystem() {
		if err := s.opts.ensure(ctx, scope.Owner()); err != nil {
			return ModelView{}, err
		}
	}
	m, err := s.models.Get(ctx, scope, id)
	if err != nil {
		return ModelView{}, err
	}
	return modelViewOf(m, b), nil
}

func (s *Catalog) Create(ctx context.Context, scope domain.Scope, name string, caps domain.Capabilities) (ModelView, error) {
	m, err := domain.NewCatalogModel(domain.ModelID(MintID("mdl")), scope, name, caps)
	if err != nil {
		return ModelView{}, err
	}
	if err := s.models.Save(ctx, m); err != nil {
		return ModelView{}, err
	}
	return modelViewOf(m, s.opts.Bundle()), nil
}

func (s *Catalog) apply(ctx context.Context, scope domain.Scope, id domain.ModelID, version int,
	cmd func(*domain.CatalogModel) error) (ModelView, error) {
	return s.applyWithBundle(ctx, scope, id, version, s.opts.Bundle(), cmd)
}

func (s *Catalog) applyWithBundle(ctx context.Context, scope domain.Scope, id domain.ModelID, version int,
	b domain.ModelBundle, cmd func(*domain.CatalogModel) error) (ModelView, error) {
	m, err := s.models.Get(ctx, scope, id)
	if err != nil {
		return ModelView{}, err
	}
	if m.Version() != version {
		return ModelView{}, fmt.Errorf("%w: model %s at version %d, not %d", ErrConflict, id, m.Version(), version)
	}
	if err := cmd(m); err != nil {
		return ModelView{}, err
	}
	if err := s.models.Save(ctx, m); err != nil {
		return ModelView{}, err
	}
	return modelViewOf(m, b), nil
}

func (s *Catalog) UpdateCapabilities(ctx context.Context, scope domain.Scope, id domain.ModelID, version int,
	caps domain.Capabilities) (ModelView, error) {
	return s.apply(ctx, scope, id, version, func(m *domain.CatalogModel) error { return m.SetCapabilities(caps) })
}

// BindChannel binds a channel of the same scope; a channel of another
// scope is not visible through Get and reads as ErrNotFound.
func (s *Catalog) BindChannel(ctx context.Context, scope domain.Scope, id domain.ModelID, version int,
	ch domain.ChannelID, upstream string) (ModelView, error) {
	c, err := s.channels.Get(ctx, scope, ch)
	if err != nil {
		return ModelView{}, err
	}
	return s.apply(ctx, scope, id, version, func(m *domain.CatalogModel) error {
		return m.Bind(domain.ModelBinding{Channel: ch, Upstream: upstream}, c.Scope())
	})
}

func (s *Catalog) UnbindChannel(ctx context.Context, scope domain.Scope, id domain.ModelID, version int,
	ch domain.ChannelID) (ModelView, error) {
	return s.apply(ctx, scope, id, version, func(m *domain.CatalogModel) error { return m.Unbind(ch) })
}

func (s *Catalog) ReorderBindings(ctx context.Context, scope domain.Scope, id domain.ModelID, version int,
	order []domain.ChannelID) (ModelView, error) {
	return s.apply(ctx, scope, id, version, func(m *domain.CatalogModel) error { return m.Reorder(order) })
}

// Delete is idempotent; deletion has no invariant, so the repository
// deletes by version (D-model-app-12).
func (s *Catalog) Delete(ctx context.Context, scope domain.Scope, id domain.ModelID, version int) error {
	err := s.models.Delete(ctx, scope, id, version)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// List materialises the owner's defaults on the first read. A model a
// deployment channel serves is available.
func (s *Catalog) List(ctx context.Context, owner kernel.OwnerID) ([]ModelEntry, error) {
	return s.ListWithBundle(ctx, owner, s.opts.Bundle())
}

// ListWithBundle lists the owner's models and evaluates effective capabilities
// against the caller-supplied immutable ModelBundle snapshot.
func (s *Catalog) ListWithBundle(ctx context.Context, owner kernel.OwnerID, b domain.ModelBundle) ([]ModelEntry, error) {
	if err := s.opts.ensure(ctx, owner); err != nil {
		return nil, err
	}
	es, err := s.listing.Models(ctx, owner)
	for i, e := range es {
		es[i].Available = e.Available || s.opts.System.serves(e.Key)
		es[i].Caps = b.EffectiveCapabilities(e.Key, e.Caps)
	}
	return es, err
}

// RunModelKey resolves a persisted run's model for display. Current runs
// store an ID. Only older runs naming a key or display name need the list
// and its ordering to break ties.
func (s *Catalog) RunModelKey(ctx context.Context, owner kernel.OwnerID, ref string) (string, error) {
	if err := s.opts.ensure(ctx, owner); err != nil {
		return "", err
	}
	m, err := s.models.GetVisible(ctx, owner, domain.ModelID(ref))
	if err == nil {
		return m.ClientKey(), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return "", err
	}
	entries, err := s.listing.Models(ctx, owner)
	if err != nil {
		return "", err
	}
	if found := FindModel(entries, ref); found != nil {
		return found.Key, nil
	}
	return ref, nil
}

// Keys are the client keys of catalog models by id, across owners, for
// the admin's site-wide usage summary, which the old system keyed by model
// name; an unknown id is left out.
func (s *Catalog) Keys(ctx context.Context, ids []domain.ModelID) (map[domain.ModelID]string, error) {
	if len(ids) == 0 {
		return map[domain.ModelID]string{}, nil
	}
	return s.listing.Keys(ctx, ids)
}

// Capabilities is a model visible to owner as agent's resolution reads it.
func (s *Catalog) Capabilities(ctx context.Context, owner kernel.OwnerID, id domain.ModelID) (Capabilities, error) {
	m, err := s.models.GetVisible(ctx, owner, id)
	if err != nil {
		return Capabilities{}, err
	}
	b := s.opts.Bundle()
	c := m.EffectiveCapabilities(b)
	out := Capabilities{Key: m.ClientKey(), Name: m.Name(),
		In: c.Modalities.In, Out: c.Modalities.Out,
		ContextWindow: m.ContextWindow(), MaxOutput: m.MaxOutput(),
		CompactionThreshold: m.EffectiveCompactionThreshold(b),
		SupportsTools:       c.ToolsSupported(), Image: c.Image,
		Instructions: m.Instructions()}
	t := m.Thinking(b)
	out.Thinking.Levels, out.Thinking.Default = t.Levels, t.Default
	return out, nil
}
