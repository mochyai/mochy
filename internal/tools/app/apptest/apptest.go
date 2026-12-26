// Package apptest builds the web tools for tests: every user is on auto,
// the deployment's search backend is s (nil for none, when a search falls
// to the conversation model, whose channels cannot search) and pages are
// fetched by f.
package apptest

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelcontrol "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/app/webtool"
	"github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

// WebTools are WebFetch and WebSearch as described above.
func WebTools(s web.Searcher, f web.Fetcher) []toolrt.Tool {
	w, err := app.NewWeb(app.WebDeps{Repo: autoRepo{}, Models: noModels{}, Model: NoModelSearch{},
		Hosted: Hosted(nil, nil), Default: app.Deployment{SearchName: "test", Search: s}, Direct: f})
	if err != nil {
		panic(err) // Hosted covers every provider
	}
	return app.NewWebTools(w)
}

// Hosted opens every search provider as s and every fetch provider as f.
func Hosted(s web.Searcher, f web.Fetcher) app.HostedProviders {
	h := app.HostedProviders{
		Search: make(map[string]func(kernel.Secret) (web.Searcher, error), len(domain.SearchProviders)),
		Fetch:  make(map[string]func(kernel.Secret) (web.Fetcher, error), len(domain.FetchProviders)),
	}
	for _, p := range domain.SearchProviders {
		h.Search[p] = func(kernel.Secret) (web.Searcher, error) { return s, nil }
	}
	for _, p := range domain.FetchProviders {
		h.Fetch[p] = func(kernel.Secret) (web.Fetcher, error) { return f, nil }
	}
	return h
}

// NoModelSearch is a model search whose model has no channel that can
// search.
type NoModelSearch struct{}

func (NoModelSearch) For(modelapp.SearchCall) web.Searcher { return noSearch{} }

type noSearch struct{}

func (noSearch) Search(context.Context, web.SearchQuery) ([]web.SearchHit, error) {
	return nil, &web.Error{Kind: web.KindUnavailable, Err: errors.New(`the channels of model "test-model" have no built-in search`)}
}

type autoRepo struct{}

func (autoRepo) Choice(context.Context, kernel.OwnerID) (domain.WebSettings, map[string]webtool.StoredKey, error) {
	return domain.DefaultWeb, nil, nil
}

func (autoRepo) View(context.Context, kernel.OwnerID) (domain.WebSettings, []string, error) {
	return domain.DefaultWeb, nil, nil
}

func (autoRepo) Update(context.Context, kernel.OwnerID, webtool.WebUpdate) error { return nil }

type noModels struct{}

func (noModels) List(context.Context, kernel.OwnerID) ([]modelcontrol.ModelEntry, error) {
	return nil, nil
}
