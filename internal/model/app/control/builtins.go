package control

import (
	"slices"

	"github.com/mochyai/mochy/internal/model/domain"
)

// Deployment is what a deployment's configuration gives the model
// stack: every owner's defaults, the deployment's own channels, and the
// client keys of the catalog models only those channels serve, which the
// old system listed apart from the user's catalog.
type Deployment struct {
	Defaults       DeploymentDefaults
	Channels       []SystemChannel
	OfficialModels []string
}

// NewDeployment applies the old fallbacks to the configured catalog and
// providers (DefaultCatalog, DefaultProviders). A model a channel serves
// that the catalog lacks is added under its id, so every channel model
// resolves, and is one of the official models. OfficialModels is computed
// once at startup against the embedded compile-time bundle.
func NewDeployment(defaultModel string, catalog []DefaultModel, providers []DefaultProvider, channels []SystemChannel) Deployment {
	d := Deployment{Defaults: DeploymentDefaults{
		DefaultModel: defaultModel,
		Providers:    DefaultProviders(providers),
		Catalog:      slices.Clone(catalog),
		UseBuiltins:  len(catalog) == 0,
	}, Channels: channels}
	base := DefaultCatalog(catalog)
	seenChan := make(map[string]bool)
	for _, ch := range channels {
		for _, l := range ch.Models {
			if seenChan[l.Model] {
				continue
			}
			seenChan[l.Model] = true
			d.Defaults.ChannelModels = append(d.Defaults.ChannelModels, l.Model)
			if !slices.ContainsFunc(base, func(m DefaultModel) bool { return m.ID == l.Model }) {
				d.OfficialModels = append(d.OfficialModels, l.Model)
			}
		}
	}
	return d
}

// ParseConfigFormat reads a format a deployment's configuration lists
// for a default provider, which may use the old frontend's name of the
// responses format.
func ParseConfigFormat(s string) (domain.Format, error) {
	if s == "openai-response" {
		s = string(domain.FormatOpenAIResponses)
	}
	return domain.ParseStoredFormat(s)
}

// DefaultProvider is a provider every owner starts with, without a key and
// disabled (old bootstrap/defaults.go DefaultProviders): the owner adds a
// key and enables it.
type DefaultProvider struct {
	ID, Name, BaseURL string // ID is the client key
	Formats           []domain.Format
}

// DefaultProviders is the configured providers, else none (main #161): an
// owner adds a channel from the known ones (domain.Presets) instead of
// finding disabled ones in the list.
func DefaultProviders(configured []DefaultProvider) []DefaultProvider {
	if len(configured) > 0 {
		return configured
	}
	return nil
}

// DefaultCatalog is the old merge: the configured models when there are
// any, else the built-in catalog from the embedded compile-time bundle.
func DefaultCatalog(configured []DefaultModel) []DefaultModel {
	if len(configured) > 0 {
		return configured
	}
	return builtinCatalog(domain.EmbeddedModelBundle())
}

func builtinCatalog(b domain.ModelBundle) []DefaultModel {
	src := b.BuiltinModels()
	out := make([]DefaultModel, 0, len(src))
	for _, m := range src {
		dm := DefaultModel{ID: m.ID, Name: m.Name, Description: m.Description, ContextWindow: m.ContextWindow, SweetSpot: m.SweetSpot}
		if eff := b.EffectiveCapabilities(m.ID, domain.Capabilities{
			Limits: domain.Limits{ContextWindow: m.ContextWindow},
		}); eff.OutputsImage() {
			dm.Caps = eff
		}
		out = append(out, dm)
	}
	return out
}

// Presets is the server's built-in catalog in its configured order (old
// GET /models/presets): the deployment's catalog, else the built-in one.
// It is not an owner's catalog: models an owner added are not in it.
func (s *Catalog) Presets() []DefaultModel {
	return s.PresetsWithBundle(s.opts.Bundle())
}

// PresetsWithBundle returns Presets evaluated against the caller-supplied
// immutable ModelBundle snapshot.
func (s *Catalog) PresetsWithBundle(b domain.ModelBundle) []DefaultModel {
	if s.opts.Defaults == nil {
		return builtinCatalog(b)
	}
	return s.opts.Defaults.catalogWithBundle(b)
}
