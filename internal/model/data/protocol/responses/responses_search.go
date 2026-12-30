package responses

import (
	"github.com/mochyai/mochy/internal/llm"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// responsesSearchKey is the reply Extra under which the Responses row
// reports what its web searches did, for responsesFound; only a search
// reads it, so originModel drops it (redundantExtras).
const responsesSearchKey = "openai-responses-search"

const itemWebSearch = "web_search_call"

// responsesSearch is a reply's web searches: how many ran and succeeded,
// the pages its answer cites (with titles) and the sources they read.
type responsesSearch struct {
	Calls, OK int
	Cited     []domain.SearchHit
	Sources   []string
}

// searchRequest adds the web search tool for s, allowed one search, with the
// sources it read: the tool takes allowed domains only, and the caller
// drops blocked hits itself.
func searchRequest(s *app.SearchRequest, p *responses.ResponseNewParams) {
	if s == nil {
		return
	}
	tool := &responses.WebSearchToolParam{Type: responses.WebSearchToolTypeWebSearch}
	if len(s.AllowedDomains) > 0 {
		tool.Filters.AllowedDomains = s.AllowedDomains
	}
	p.Tools = append(p.Tools, responses.ToolUnionParam{OfWebSearch: tool})
	p.MaxToolCalls = param.NewOpt(int64(1))
	p.Include = append(p.Include, responses.ResponseIncludableWebSearchCallActionSources)
}

// searchItem records a web_search_call in its final form.
func (s *responsesStream) searchItem(u responses.ResponseOutputItemUnion) {
	s.search.Calls++
	if u.Status == "completed" {
		s.search.OK++
	}
	for _, src := range u.Action.Sources {
		if src.URL != "" {
			s.search.Sources = append(s.search.Sources, src.URL)
		}
	}
}

// citations records the pages a message's text cites.
func (s *responsesStream) citations(c responses.ResponseOutputMessageContentUnion) {
	for _, a := range c.Annotations {
		if a.Type == "url_citation" && a.URL != "" {
			s.search.Cited = append(s.search.Cited, domain.SearchHit{Title: a.Title, URL: a.URL})
		}
	}
}

// responsesFound is what a reply's search found: the cited pages first,
// for their titles, then the other sources it read. A reply that ran no
// search, or whose every search failed, reports it as the failure; the
// API gives a failed search no error code, so the failure has no class
// for the router to retry on.
func responsesFound(m *llm.Message) app.SearchFound {
	v, _ := m.Extra[responsesSearchKey].(responsesSearch)
	switch {
	case v.Calls == 0:
		return app.SearchFound{Failure: "model did not run web search"}
	case v.OK == 0:
		return app.SearchFound{Failure: "web search did not complete"}
	}
	found := app.SearchFound{
		Hits:    append([]domain.SearchHit(nil), v.Cited...),
		Queries: v.OK,
	}
	for _, u := range v.Sources {
		found.Hits = append(found.Hits, domain.SearchHit{URL: u})
	}
	return found
}
