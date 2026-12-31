package webtool

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

// Names of the web tools.
const (
	ToolWebSearch = domain.ToolWebSearch
	ToolWebFetch  = "WebFetch"
)

const maxFetchBytes = 10 << 20 // 910e189 internal/tools/firecrawl.go:30-33

// NewWebTools returns WebFetch and WebSearch. Both are always registered
// and their definitions are static and name no backend or startup date, so
// every deployment, process and restart sees the same bytes; who serves a
// call is resolved by s per call.
func NewWebTools(s *Web) []toolrt.Tool {
	return []toolrt.Tool{webFetch(s), webSearch(s)}
}

// webTool is a tool whose result is external content: every result it
// returns carries the source web:<exec> as an external provenance marker, and
// may carry display metadata.
type webTool struct {
	info   *llm.ToolInfo
	traits tool.Traits
	run    func(ctx context.Context, sc toolrt.Scope, args string) (text string, display json.RawMessage, err error)
}

func (t webTool) Info(context.Context) (*llm.ToolInfo, error) { return t.info, nil }
func (t webTool) Traits() tool.Traits                         { return t.traits }

// InvokableRun runs only with a Scope; without one it does nothing.
func (t webTool) InvokableRun(ctx context.Context, args string, opts ...llm.ToolOption) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", toolbase.ErrNoScope
	}
	text, _, err := t.run(ctx, sc, args)
	return text, err
}

var (
	_ llm.InvokableTool      = webTool{}
	_ toolbase.SettledRunner = webTool{}
)

// RunSettled is Catalog.run for a webTool. An error result carries no
// source: its text is ours, not the page's.
func (t webTool) RunSettled(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
	text, display, err := t.run(ctx, sc, args)
	if err != nil {
		return toolbase.Settle(ctx, err)
	}
	if err := context.Cause(ctx); err != nil && !toolbase.Stopped(ctx) {
		return toolrt.Outcome{}, err
	}
	o := toolbase.TextOutcome(text)
	o.Display, o.Sources = display, []wire.SourceID{webSource(sc.Exec)}
	return o, nil
}

// webTraits are a web tool's: rerun on takeover, and a slow call goes to
// the background, where it runs on in this process (old
// tools/background.go: WebFetch and WebSearch move after 2 minutes or on
// send-now, never start there).
func webTraits() tool.Traits {
	t := toolbase.Pure(toolbase.GroupWeb, tool.Yes, tool.Needs{})
	t.Yieldable = tool.Yes
	return t
}

// webSource names the content one call brought in. The exec is derived
// from the call, so a rerun names the same source.
func webSource(exec kernel.ExecID) wire.SourceID { return wire.SourceID("web:" + string(exec)) }

const webSearchDesc = `- Allows you to search the web and use the results to inform responses
- Provides up-to-date information for current events and recent data
- Returns a title and URL for each result, plus a snippet when available.
- Use this tool for accessing information beyond your knowledge cutoff
- Searches are performed automatically within a single API call

## Citations

After the punctuation of the sentence you are supporting, cite the page directly as ` + "`[short source title](https://example.com/page)`" + `. Use a separate link for each source. Avoid search result pages and bare URLs. Keep citations out of code blocks, off standalone lines, and near the related statements.

Cite web sources for factual claims drawn from your search. Prefer primary or authoritative sources. Use sources from different domains when different perspectives would help.

Usage notes:
  - Domain filtering is supported to include or block specific websites
  - allowed_domains and blocked_domains are mutually exclusive

IMPORTANT - Use the correct year in search queries:
  - Use the current year from the conversation context when searching for recent information, documentation, or current events.
  - Example: If the user asks for "latest React docs", search for "React documentation" with the current year, NOT last year`

type searchArgs struct {
	Query          string   `json:"query"`
	AllowedDomains []string `json:"allowed_domains"`
	BlockedDomains []string `json:"blocked_domains"`
}

func webSearch(s *Web) toolrt.Tool {
	return webTool{
		info: toolbase.Info(ToolWebSearch, webSearchDesc, map[string]*llm.ParameterInfo{
			"query":           toolbase.Str("The search query to use"),
			"allowed_domains": toolbase.Strs("Only include search results from these domains"),
			"blocked_domains": toolbase.Strs("Never include search results from these domains"),
		}, "query"),
		traits: webTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (string, json.RawMessage, error) {
			var a searchArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return "", nil, err
			}
			if err := domain.CheckSearch(a.Query, a.AllowedDomains, a.BlockedDomains); err != nil {
				return "", nil, err
			}
			searcher, err := s.searcher(ctx, sc)
			if err != nil {
				return "", nil, err
			}
			hits, err := searcher.Search(ctx, web.SearchQuery{Text: a.Query, Limit: domain.SearchHits,
				AllowedDomains: a.AllowedDomains, BlockedDomains: a.BlockedDomains})
			var we *web.Error
			if errors.As(err, &we) && we.Kind == web.KindUnavailable {
				reason := err.Error()
				if we.Err != nil {
					reason = we.Err.Error()
				}
				return "", nil, &SearchUnavailable{Reason: reason}
			}
			if err != nil {
				return "", nil, err
			}
			out := make([]domain.SearchHit, len(hits))
			dispHits := make([]domain.WebSearchDisplayHit, len(hits))
			for i, h := range hits {
				out[i] = domain.SearchHit{Title: h.Title, URL: h.URL, Snippet: h.Snippet}
				dispHits[i] = domain.WebSearchDisplayHit{Title: h.Title, URL: h.URL, Snippet: h.Snippet, Site: h.Site}
			}
			disp := tool.EncodeDisplay(domain.DisplayKeyWebSearch, domain.NewWebSearchDisplay(a.Query, dispHits), tool.MaxDisplayBytes)
			return domain.SearchText(a.Query, out), disp, nil
		},
	}
}

const webFetchDesc = `Fetch a public HTTP(S) URL and extract its readable content as Markdown.
- Fails on private, localhost, or authenticated URLs (cookies, logins, VPNs).
- The URL must be fully formed; HTTP is automatically upgraded to HTTPS.`

type fetchArgs struct {
	URL string `json:"url"`
}

func webFetch(s *Web) toolrt.Tool {
	return webTool{
		info:   toolbase.Info(ToolWebFetch, webFetchDesc, map[string]*llm.ParameterInfo{"url": toolbase.Str("The URL to fetch content from")}, "url"),
		traits: webTraits(),
		run: func(ctx context.Context, sc toolrt.Scope, args string) (string, json.RawMessage, error) {
			var a fetchArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return "", nil, err
			}
			u, err := domain.FetchURL(a.URL)
			if err != nil {
				return "", nil, err
			}
			f, err := s.fetcher(ctx, sc.Owner)
			if err != nil {
				return "", nil, err
			}
			r, err := f.Fetch(ctx, web.FetchRequest{URL: u, MaxBytes: maxFetchBytes})
			if err != nil {
				return "", nil, err
			}
			return fetchedPage(r)
		},
	}
}

// fetchMeta is the display-only web_fetch metadata of a fetched page: what
// the card shows, never the model (5c7889d toolmeta.WebFetchMeta).
type fetchMeta struct {
	Title   string `json:"title,omitempty"`
	URL     string `json:"url,omitempty"`
	Host    string `json:"host,omitempty"`
	Favicon string `json:"favicon,omitempty"`
}

// fetchedPage is the text of a response, HTML as markdown, and its
// web_fetch metadata: the title and favicon a hosted backend reports, else
// those read from the HTML. Other text passes through and anything else
// is refused. As the old WebFetch (910e189 internal/tools/web_fetch.go:
// 103-140) an error status still gives the body; its code heads the text.
func fetchedPage(r web.FetchResponse) (string, json.RawMessage, error) {
	mt, _, _ := mime.ParseMediaType(r.ContentType) // keep parsed mt even when parameter parsing fails; empty mt falls through as plain text
	meta := fetchMeta{URL: r.FinalURL, Title: r.Title, Favicon: r.Favicon}
	if u, err := url.Parse(r.FinalURL); err == nil {
		meta.Host = u.Hostname()
	}
	body := string(r.Body)
	switch {
	case mt == "text/html" || mt == "application/xhtml+xml":
		p := readHTML(body, r.FinalURL)
		body, meta.Title, meta.Favicon = p.markdown, cmp.Or(meta.Title, p.title), cmp.Or(meta.Favicon, p.favicon)
	case strings.HasPrefix(mt, "text/") || mt == "application/json" || mt == "application/xml" || mt == "":
	default:
		return "", nil, fmt.Errorf("%s is %s, which is not text", r.FinalURL, mt)
	}
	if !utf8.ValidString(body) {
		body = strings.ToValidUTF8(body, "�")
	}
	if r.Truncated {
		body += domain.PageCutMark
	}
	if r.Status >= 400 {
		body = fmt.Sprintf("%s answered HTTP %d.\n\n%s", r.FinalURL, r.Status, body)
	}
	display, err := json.Marshal(map[string]fetchMeta{"web_fetch": meta})
	return body, display, err
}
