package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/domain"
)

// PurposeWebSearch names a search call in usage.
const PurposeWebSearch = "web_search"

// searchInstruction asks the model to search and answer in one brief
// sentence: the hits come only from the provider's structured results,
// never from the reply text, but providers whose grounding attaches to the
// answer (verified live on Gemini) emit zero sources when asked to reply
// only "OK". One brief sentence keeps output small across all formats and
// lets multi-format failover share a single system prompt.
const searchInstruction = "Search the web for the user's query with your web search tool and answer in one brief sentence."

// ErrSearchFailed: the provider answered but reported its search failed.
var ErrSearchFailed = errors.New("model: the provider's search failed")

// NoSearchError: no channel of the model with client key Model can search.
type NoSearchError struct{ Model string }

func (e *NoSearchError) Error() string {
	return fmt.Sprintf("the channels of model %q have no built-in search", e.Model)
}

// SearchRequest is the search a request carries (ModelConfig.Search): the
// domain filters, passed to a provider that takes them. A format's client
// lets one request run one search, since the query is the caller's.
type SearchRequest struct {
	AllowedDomains, BlockedDomains []string
}

// SearchFoundExtra is the reply Extra key under which a client asked to
// search (ModelConfig.Search) reports what the search found, a
// SearchFound. A client asked to search always sets it.
const SearchFoundExtra = "_mochy_search_found"

// SearchFound is what one request's search found. Queries is the count of
// billable provider web search queries executed in this call (0 when no search
// ran or every search failed). Failure is the provider's reason when no search
// it ran succeeded; FailureClass, when non-empty, marks a transient upstream
// search failure (such as too_many_requests or unavailable) that should retry
// and fail over while keeping the request's billed token usage. Empty Hits
// with no Failure is a search that ran and found nothing.
type SearchFound struct {
	Hits         []domain.SearchHit
	Queries      int
	Failure      string
	FailureClass domain.FailureClass
}

// SearchCall is who searches: the owner's route of Model (empty is the
// deployment default), the lease (static LeaseRef or live LeaseSource)
// that fences its usage and the run lineage it is attributed to. A search
// keeps no route state: it is no turn of a branch.
type SearchCall struct {
	Owner             kernel.OwnerID
	Model             domain.ModelID
	Lease             kernel.LeaseSource
	Tree              kernel.TreeID
	Run, Root, Parent kernel.RunID
}

// SearchQuery is one search. The domain filters go to a provider that
// takes them; the caller applies them to the hits (SearchHit.Host).
type SearchQuery struct {
	Text                           string
	AllowedDomains, BlockedDomains []string
}

// Search runs q with the built-in search of c's model: one direct internal
// call (RunInternal's candidate order, retries, failover and usage, under
// PurposeWebSearch) on the model's channels whose format can search. It
// returns every hit, in the provider's order. With none it returns a
// NoSearchError; a search the provider reports failed is ErrSearchFailed.
func (rt *Router) Search(ctx context.Context, c SearchCall, q SearchQuery) ([]domain.SearchHit, error) {
	spec := CallSpec{Owner: c.Owner, Model: c.Model, Thinking: kernel.ThinkingOff, Lease: c.Lease,
		Tree: c.Tree, Run: c.Run, Root: c.Root, Parent: c.Parent,
		Purpose: PurposeWebSearch, Search: &SearchRequest{AllowedDomains: q.AllowedDomains, BlockedDomains: q.BlockedDomains}}
	out, err := rt.RunInternal(ctx, []*llm.Message{llm.UserMessage(q.Text)},
		InternalRun{Spec: spec, Instruction: searchInstruction, Direct: true})
	if err != nil {
		return nil, err
	}
	found, ok := out[len(out)-1].Extra[SearchFoundExtra].(SearchFound)
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: the reply carries no search result", ErrSearchFailed)
	case found.Failure != "":
		return nil, fmt.Errorf("%w: %s", ErrSearchFailed, found.Failure)
	}
	return found.Hits, nil
}

// retryableSearchFailure reports a transient upstream search failure
// carried inside a 200 reply so candidateModel.Generate fails the attempt
// (keeping its token usage) and triggers retry and channel failover.
func retryableSearchFailure(spec CallSpec, out *llm.Message) (domain.FailureClass, error) {
	if spec.Search == nil || out == nil {
		return "", nil
	}
	found, ok := out.Extra[SearchFoundExtra].(SearchFound)
	if !ok || found.Failure == "" || found.FailureClass == "" {
		return "", nil
	}
	return found.FailureClass, fmt.Errorf("%w: %s", ErrSearchFailed, found.Failure)
}

// searchRouteErr maps a failed search route to NoSearchError only when the
// model has no bound channel or no bound channel with a searchable format.
// When a searchable channel exists but is temporarily not ready (disabled,
// missing key, unbound machine), the route error is preserved.
func searchRouteErr(spec CallSpec, in RouteInputs, err error) error {
	if spec.Search == nil || err == nil || in.Model == nil {
		return err
	}
	if errors.Is(err, domain.ErrNoCandidate) || errors.Is(err, domain.ErrNoSearchCandidate) {
		return &NoSearchError{Model: in.Model.ClientKey()}
	}
	return err
}
