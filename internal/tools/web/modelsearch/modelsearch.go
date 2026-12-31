// Package modelsearch is the web.Searcher of a model's built-in search: it
// runs model's search use case (Router.Search) for one call and hands its
// hits on as web hits, filtered by the query's domains and cut to its
// limit. A model whose channels cannot search is KindUnavailable; any
// other failure is KindUpstream; cancellation is returned bare.
package modelsearch

import (
	"context"
	"errors"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

// Provider builds the searcher of one call. It is safe for concurrent use.
type Provider struct{ Router *modelapp.Router }

// For is the searcher of call c: the owner, model, lease and run every
// search of it runs under.
func (p Provider) For(c modelapp.SearchCall) web.Searcher { return searcher{r: p.Router, c: c} }

type searcher struct {
	r *modelapp.Router
	c modelapp.SearchCall
}

func (s searcher) Search(ctx context.Context, q web.SearchQuery) ([]web.SearchHit, error) {
	if q.Text == "" || q.Limit <= 0 {
		return nil, &web.Error{Kind: web.KindInvalid, Err: errors.New("empty query or non-positive limit")}
	}
	hits, err := s.r.Search(ctx, s.c, modelapp.SearchQuery{Text: q.Text,
		AllowedDomains: q.AllowedDomains, BlockedDomains: q.BlockedDomains})
	if err != nil {
		return nil, classifyError(ctx, err)
	}
	return webHits(hits, q), nil
}

// classifyError maps Router.Search failures to port error kinds:
// cancellation bare, a model whose channels cannot search to
// KindUnavailable (using NoSearchError's message), everything else to
// KindUpstream.
func classifyError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ns *modelapp.NoSearchError
	if errors.As(err, &ns) {
		return &web.Error{Kind: web.KindUnavailable, Err: ns}
	}
	return &web.Error{Kind: web.KindUpstream, Err: err}
}

// webHits are the hits q admits, by each hit's site, in order and at most
// q.Limit of them.
func webHits(hits []modeldomain.SearchHit, q web.SearchQuery) []web.SearchHit {
	out := make([]web.SearchHit, 0, min(len(hits), q.Limit))
	for _, h := range hits {
		if len(out) == q.Limit {
			break
		}
		if q.Admits(h.Host()) {
			out = append(out, web.SearchHit{Title: h.Title, URL: h.URL, Snippet: h.Snippet, Site: h.Site})
		}
	}
	return out
}
