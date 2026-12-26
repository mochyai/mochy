package webtool

import (
	"context"
	"fmt"
	"slices"

	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

// WebRepo stores each owner's web settings and provider keys (tools/data).
// Choice is the one read a call makes: the owner's settings,
// domain.DefaultWeb when none are stored, with the keys stored for their
// Provider and FetchProvider, a provider without one absent. View is the
// settings with the providers holding a stored key, opening none. Update
// stores u in one transaction.
type WebRepo interface {
	Choice(ctx context.Context, owner kernel.OwnerID) (domain.WebSettings, map[string]StoredKey, error)
	View(ctx context.Context, owner kernel.OwnerID) (domain.WebSettings, []string, error)
	Update(ctx context.Context, owner kernel.OwnerID, u WebUpdate) error
}

// StoredKey is a provider key as a call reads it: Unreadable when the
// deployment's web-cred key cannot open it (the root key changed).
type StoredKey struct {
	Secret     kernel.Secret
	Unreadable bool
}

// WebUpdate replaces the settings and sets the keys it names; a zero key
// clears that provider's.
type WebUpdate struct {
	Settings domain.WebSettings
	Keys     map[string]kernel.Secret
}

var _ toolbase.ModelCatalog = (*modelapp.Catalog)(nil)

// ModelSearch is a model's built-in search for one call
// (tools/web/modelsearch). Its searcher returns web.KindUnavailable when
// no channel of the model can search.
type ModelSearch interface {
	For(c modelapp.SearchCall) web.Searcher
}

// HostedProviders open each search provider (domain.SearchProviders) and
// each fetch provider (domain.FetchProviders) with a key. Opening is
// cheap: a user's provider is opened per call with their key.
type HostedProviders struct {
	Search map[string]func(key kernel.Secret) (web.Searcher, error)
	Fetch  map[string]func(key kernel.Secret) (web.Fetcher, error)
}

// Deployment is the deployment's default hosted search and fetch
// providers, each by its name; an empty name is none.
type Deployment struct {
	SearchName string
	Search     web.Searcher
	FetchName  string
	Fetch      web.Fetcher
}

// WebDeps are what Web resolves with. Direct is the fetcher that reaches
// pages itself, behind the dial guard.
type WebDeps struct {
	Repo    WebRepo
	Models  toolbase.ModelCatalog
	Model   ModelSearch
	Hosted  HostedProviders
	Default Deployment
	Direct  web.Fetcher
}

// Web holds the web settings use cases and resolves, per call, who serves
// WebSearch and WebFetch. It is read-only after NewWeb.
type Web struct{ d WebDeps }

// NewWeb checks that Hosted opens exactly domain.SearchProviders and
// domain.FetchProviders.
func NewWeb(d WebDeps) (*Web, error) {
	if err := checkHosted("search", domain.SearchProviders, d.Hosted.Search); err != nil {
		return nil, err
	}
	if err := checkHosted("fetch", domain.FetchProviders, d.Hosted.Fetch); err != nil {
		return nil, err
	}
	return &Web{d: d}, nil
}

func checkHosted[F any](what string, want []string, got map[string]func(kernel.Secret) (F, error)) error {
	if len(got) != len(want) {
		return fmt.Errorf("tools: %d hosted %s providers, want %v", len(got), what, want)
	}
	for _, p := range want {
		if got[p] == nil {
			return fmt.Errorf("tools: hosted %s provider %q is not linked", what, p)
		}
	}
	return nil
}

// SearchUnavailable is a WebSearch call nothing can serve. The text says
// why and what the user and the model can do.
type SearchUnavailable struct{ Reason string }

func (e *SearchUnavailable) Error() string {
	return "Web search is unavailable: " + e.Reason + ". The user can choose a search method in Settings → Web search. " +
		"WebFetch still works for URLs you already know."
}

// FetchUnavailable is a WebFetch call its chosen provider cannot serve.
type FetchUnavailable struct{ Reason string }

func (e *FetchUnavailable) Error() string {
	return "Web fetch is unavailable: " + e.Reason + ". The user can choose a fetch method in Settings → Web search."
}

// keyReason is why provider's stored key cannot serve a call, or "".
func keyReason(keys map[string]StoredKey, what, provider string) string {
	k := keys[provider]
	switch {
	case k.Unreadable:
		return fmt.Sprintf("the saved API key of the %s provider %q cannot be opened; save it again", what, provider)
	case k.Secret.Reveal() == "":
		return fmt.Sprintf("no API key is saved for the %s provider %q", what, provider)
	}
	return ""
}

// searcher resolves who serves sc's WebSearch call (docs/web-search.md
// section 4): the provider the user chose with their key, never another
// when it has none; the model the user chose, or the conversation's; or,
// on auto, the deployment's provider, else the conversation model's
// search. A model whose channels cannot search answers when it is asked.
func (s *Web) searcher(ctx context.Context, sc toolrt.Scope) (web.Searcher, error) {
	set, keys, err := s.d.Repo.Choice(ctx, sc.Owner)
	if err != nil {
		return nil, err
	}
	switch set.Method {
	case domain.SearchByProvider:
		if r := keyReason(keys, "search", set.Provider); r != "" {
			return nil, &SearchUnavailable{Reason: r}
		}
		return s.d.Hosted.Search[set.Provider](keys[set.Provider].Secret)
	case domain.SearchByModel:
		if set.Model == "" {
			return s.model(sc, modeldomain.ModelID(sc.Model)), nil
		}
		id, err := s.modelID(ctx, sc.Owner, set.Model)
		if err != nil {
			return nil, err
		}
		return s.model(sc, id), nil
	}
	if s.d.Default.Search != nil {
		return s.d.Default.Search, nil
	}
	return s.model(sc, modeldomain.ModelID(sc.Model)), nil
}

// modelID is the id of the owner's model with client key key.
func (s *Web) modelID(ctx context.Context, owner kernel.OwnerID, key string) (modeldomain.ModelID, error) {
	models, err := s.d.Models.List(ctx, owner)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(models, func(m modelapp.ModelEntry) bool { return m.Key == key })
	if i < 0 {
		return "", &SearchUnavailable{Reason: fmt.Sprintf("the model %q chosen for search no longer exists", key)}
	}
	return models[i].ID, nil
}

// model is model's search for sc's call: on the owner's route, fenced by
// the call's lease (following a background handoff via LeaseSource) and
// attributed to its run and parent run.
func (s *Web) model(sc toolrt.Scope, model modeldomain.ModelID) web.Searcher {
	c := modelapp.SearchCall{Owner: sc.Owner, Model: model, Lease: sc.LeaseSource, Tree: sc.Tree, Run: sc.Run, Root: sc.RootRun, Parent: sc.ParentRun}
	if c.Lease == nil && sc.Lease != nil {
		c.Lease = *sc.Lease
	}
	return s.d.Model.For(c)
}

// fetcher resolves who serves owner's WebFetch call (docs/web-search.md
// section 5.2), independently of who searches: the direct fetcher when the
// user chose it; the provider the user chose with their key, never another
// when it has none; or, on auto, the deployment's fetch provider, else the
// direct fetcher.
func (s *Web) fetcher(ctx context.Context, owner kernel.OwnerID) (web.Fetcher, error) {
	set, keys, err := s.d.Repo.Choice(ctx, owner)
	if err != nil {
		return nil, err
	}
	switch set.Fetch {
	case domain.FetchDirect:
		return s.d.Direct, nil
	case domain.FetchByProvider:
		if r := keyReason(keys, "fetch", set.FetchProvider); r != "" {
			return nil, &FetchUnavailable{Reason: r}
		}
		return s.d.Hosted.Fetch[set.FetchProvider](keys[set.FetchProvider].Secret)
	}
	if s.d.Default.Fetch != nil {
		return s.d.Default.Fetch, nil
	}
	return s.d.Direct, nil
}

// WebView is the settings page's view: the owner's settings, the providers
// they stored a key for (never the keys) and the deployment's default
// search and fetch providers ("" for none).
type WebView struct {
	Settings         domain.WebSettings
	Saved            []string
	DeploymentSearch string
	DeploymentFetch  string
}

// View returns owner's web settings.
func (s *Web) View(ctx context.Context, owner kernel.OwnerID) (WebView, error) {
	set, saved, err := s.d.Repo.View(ctx, owner)
	if err != nil {
		return WebView{}, err
	}
	return WebView{Settings: set, Saved: saved, DeploymentSearch: s.d.Default.SearchName, DeploymentFetch: s.d.Default.FetchName}, nil
}

// Update stores owner's settings and the keys u names, then returns the
// view. Invalid settings or a key for an unknown provider are
// domain.ErrInvalidWebSettings and change nothing.
func (s *Web) Update(ctx context.Context, owner kernel.OwnerID, u WebUpdate) (WebView, error) {
	if err := u.Settings.Check(); err != nil {
		return WebView{}, err
	}
	for p := range u.Keys {
		if err := domain.CheckKeyProvider(p); err != nil {
			return WebView{}, err
		}
	}
	if err := s.d.Repo.Update(ctx, owner, u); err != nil {
		return WebView{}, err
	}
	return s.View(ctx, owner)
}
