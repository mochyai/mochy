package anthropic

import (
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/packages/param"
	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// claudeSearchKey is where a search reply keeps what its web searches
// returned, one entry per result block in order; only claudeFound reads
// it (redundantExtras).
const claudeSearchKey = "anthropic-search"

// claudeSearchResult is one web_search_tool_result block: the pages it
// found (the page content is encrypted and not kept), or its error code.
type claudeSearchResult struct {
	Hits      []domain.SearchHit
	ErrorCode string
}

func claudeSearchOf(c anthropic.WebSearchToolResultBlockContentUnion) claudeSearchResult {
	r := claudeSearchResult{ErrorCode: string(c.ErrorCode)}
	for _, p := range c.OfWebSearchResultBlockArray {
		r.Hits = append(r.Hits, domain.SearchHit{Title: p.Title, URL: p.URL})
	}
	return r
}

// claudeWebSearch is the web_search tool of s, allowed one search. The
// tool takes allowed or blocked domains, not both; given both it gets the
// allowed ones, and the caller drops the blocked hits itself. tool_choice
// stays unforced: current Claude Opus and Sonnet models reject a forced
// tool_choice, as they reject thinking disabled, so Router.Search asks
// for ThinkingOff and claudeThinking picks the lowest legal level.
func claudeWebSearch(s *app.SearchRequest) *anthropic.WebSearchTool20250305Param {
	w := &anthropic.WebSearchTool20250305Param{MaxUses: param.NewOpt(int64(1)), AllowedDomains: s.AllowedDomains}
	if len(s.AllowedDomains) == 0 {
		w.BlockedDomains = s.BlockedDomains
	}
	return w
}

// claudeFound is what a reply's web searches found: the pages of each
// search that succeeded, in order. A reply with no web_search_tool_result
// block at all never ran a search (distinct from an empty result block,
// which searched and found nothing); when every search failed, transient
// error codes are classified so the router retries and fails over.
func claudeFound(m *llm.Message) app.SearchFound {
	results, _ := m.Extra[claudeSearchKey].([]claudeSearchResult)
	if len(results) == 0 {
		return app.SearchFound{Failure: "model did not run web search"}
	}
	var (
		found     app.SearchFound
		succeeded bool
		codes     []string
	)
	for _, r := range results {
		if r.ErrorCode != "" {
			if !slices.Contains(codes, r.ErrorCode) {
				codes = append(codes, r.ErrorCode)
			}
			continue
		}
		succeeded = true
		found.Queries++
		found.Hits = append(found.Hits, r.Hits...)
	}
	if !succeeded {
		found.Failure = strings.Join(codes, ", ")
		found.FailureClass = claudeSearchFailureClass(codes)
	}
	return found
}

func claudeSearchFailureClass(codes []string) domain.FailureClass {
	if slices.Contains(codes, "too_many_requests") {
		return domain.FailRateLimited
	}
	if slices.Contains(codes, "unavailable") {
		return domain.FailUnavailable
	}
	return ""
}
