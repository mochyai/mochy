// Package web is the tools-owned port for web search and HTTP fetch
// (seam tools.Web). Providers live in sibling packages (tools/web/httpfetch,
// one package per hosted backend); host selects them in main and injects the
// dial guard into the direct fetcher. Every search provider and the direct
// fetcher run the webtest contract suite.
//
// Guarantees every provider keeps:
//   - Safe for concurrent use; calls share no mutable state.
//   - One call is one upstream attempt. A Fetch redirect chain counts as one
//     attempt. Providers never retry.
//   - After ctx is cancelled or expires the call returns promptly, closes its
//     connections and leaves no goroutine behind. The returned error is not
//     wrapped in Error and satisfies errors.Is(err, ctx.Err()).
//   - Stateless: no persistent state, no dependence on process identity.
package web

import (
	"context"
	"net"
	"slices"
	"strings"
)

// Searcher runs one web search. Hits number at most q.Limit and keep the
// backend's relevance order. An empty Text or Limit <= 0 is KindInvalid and
// sends no request; a failed or malformed upstream response is KindUpstream.
// AllowedDomains and BlockedDomains are passed to the backend, which
// filters by them; the caller never sets both.
type Searcher interface {
	Search(ctx context.Context, q SearchQuery) ([]SearchHit, error)
}

type SearchQuery struct {
	Text           string
	Limit          int
	AllowedDomains []string
	BlockedDomains []string
}

// Admits reports whether a result on host passes q's domain filters: under
// one of AllowedDomains when any is given, and under none of
// BlockedDomains. A host is under a domain when it is the domain or a
// subdomain of it; case, surrounding space and a leading dot of a domain
// do not matter. A backend that cannot filter by domain itself applies
// this to its results.
func (q SearchQuery) Admits(host string) bool {
	host = strings.ToLower(host)
	under := func(domains []string) bool {
		return slices.ContainsFunc(domains, func(d string) bool {
			d = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), ".")
			return d != "" && (host == d || strings.HasSuffix(host, "."+d))
		})
	}
	return (len(q.AllowedDomains) == 0 || under(q.AllowedDomains)) && !under(q.BlockedDomains)
}

type SearchHit struct {
	Title, URL, Snippet string
	// Site is the page's host when URL does not name it (e.g. a provider's
	// redirect link); empty means URL's own host.
	Site string
}

// Fetcher fetches one page. The caller has checked the URL; which hosts
// may be reached is the provider's to enforce.
//
// The direct fetcher runs one HTTP(S) GET and follows a bounded number of
// redirects. Every connection, including each redirect hop, goes through
// the DialFunc injected at construction; Transport.Proxy is nil and
// HTTP(S)_PROXY is never read. The request carries no credentials, cookies
// or custom headers. Too many redirects is KindUpstream. A hosted backend
// fetches on its own side: it reaches only its configured endpoint and
// answers with the page's extracted content and metadata.
//
// Any page answer, 4xx and 5xx included, is returned as a FetchResponse; a
// failed or malformed backend answer is KindUpstream. A scheme other than
// http or https, or MaxBytes <= 0, is KindInvalid and sends nothing. A body
// longer than MaxBytes is cut to MaxBytes with Truncated set, not an error.
type Fetcher interface {
	Fetch(ctx context.Context, r FetchRequest) (FetchResponse, error)
}

type FetchRequest struct {
	URL      string
	MaxBytes int64
}

// FetchResponse is a fetched page. Body holds the raw bytes from the
// direct fetcher, whose content extraction belongs to tools, or a hosted
// backend's extracted text; Title and Favicon are what a hosted backend
// reports of the page, empty from the direct fetcher.
type FetchResponse struct {
	FinalURL    string
	Status      int
	ContentType string
	Body        []byte
	Truncated   bool
	Title       string
	Favicon     string
}

// DialFunc is injected by host and is the only way out to the network; a
// proxy, when configured, is composed into it. A refused dial returns an
// error implementing interface{ Blocked() bool }, which providers map to
// KindBlocked.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)
