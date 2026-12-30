package app

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	egressdomain "github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// searchEnv is a bind env whose channels have the given formats, in
// order, recording the purpose of every usage row.
func searchEnv(t *testing.T, formats map[domain.ChannelID]domain.Format, order ...domain.ChannelID) (*bindEnv, *[]string) {
	t.Helper()
	e := newBindEnvAt(t, "", domain.FormatAnthropic, order...)
	// Give m1 a ladder whose default is high so the tests prove Search
	// lowers thinking to the model's lowest level instead of using Default.
	e.routes.model.Caps.Thinking = domain.ThinkingSupport{
		Levels:  []kernel.ThinkingLevel{kernel.ThinkingLow, kernel.ThinkingHigh},
		Default: kernel.ThinkingHigh,
	}
	for id, f := range formats {
		c, err := domain.NewChannel(id, domain.OwnerScope(owner), string(id), "https://"+string(id)+".example", f,
			domain.Location{Kind: egressdomain.LocationServer},
			domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k", Payload: []byte("sk-" + id)}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.routes.chans[id] = c.Snapshot()
	}
	var purposes []string
	log := e.usage.log()
	begin := log.Begin
	log.Begin = beginFunc(func(ctx context.Context, in usageapp.BeginInput) error {
		purposes = append(purposes, in.Attribution.Purpose)
		return begin.Do(ctx, in)
	})
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, log, true, noBackoff)
	return e, &purposes
}

func searchCall(e *bindEnv) SearchCall {
	return SearchCall{Owner: owner, Model: "m1", Lease: e.spec.Lease, Run: "run-1", Root: "run-1"}
}

// A search tries only the channels whose format can search, carries the
// query's domain filters, and is charged under its own purpose; every hit
// comes back in the provider's order, for the caller to filter.
func TestSearchUsesSearchableChannels(t *testing.T) {
	t.Parallel()
	e, purposes := searchEnv(t, map[domain.ChannelID]domain.Format{"a": domain.FormatOpenAI}, "a", "b")
	e.chats.found = &SearchFound{Hits: []domain.SearchHit{
		{Title: "1", URL: "https://go.dev/a"}, {Title: "2", URL: "https://other.example/b"},
		{Title: "3", URL: "https://pkg.go.dev/c"}, {Title: "4", URL: "https://r.example/x", Site: "go.dev"},
		{Title: "5", URL: "https://go.dev/d"},
	}}
	hits, err := e.router.Search(context.Background(), searchCall(e),
		SearchQuery{Text: "generics", AllowedDomains: []string{"go.dev"}})
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, h := range hits {
		titles = append(titles, h.Title)
	}
	if !slices.Equal(titles, []string{"1", "2", "3", "4", "5"}) {
		t.Fatalf("hits %+v", hits)
	}
	if ch := e.sender.channels(); !slices.Equal(ch, []string{"b"}) {
		t.Fatalf("sent to %v, want only the channel that can search", ch)
	}
	cfg := e.chats.configs[0]
	if want := (&SearchRequest{AllowedDomains: []string{"go.dev"}}); !reflect.DeepEqual(cfg.Search, want) {
		t.Fatalf("search request %+v, want %+v", cfg.Search, want)
	}
	if cfg.Thinking != kernel.ThinkingLow {
		t.Fatalf("search thinking %q, want %q", cfg.Thinking, kernel.ThinkingLow)
	}
	if in := e.chats.inputs[0]; len(in) != 2 || in[0].Content != searchInstruction || in[1].Content != "generics" {
		t.Fatalf("input %+v", in)
	}
	if !slices.Equal(*purposes, []string{PurposeWebSearch}) {
		t.Fatalf("usage purposes %v", *purposes)
	}
}

// With no channel that can search — or no ready channel at all — the
// search sends nothing and returns a NoSearchError naming the model.
func TestSearchWithoutSearchableChannel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		formats map[domain.ChannelID]domain.Format
		order   []domain.ChannelID
	}{
		{"unsupported formats", map[domain.ChannelID]domain.Format{"a": domain.FormatOpenAI, "b": domain.FormatDeepSeek}, []domain.ChannelID{"a", "b"}},
		{"no channels", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := searchEnv(t, tc.formats, tc.order...)
			_, err := e.router.Search(context.Background(), searchCall(e), SearchQuery{Text: "q"})
			var ns *NoSearchError
			if !errors.As(err, &ns) || ns.Model != "m1" {
				t.Fatalf("err %v, want a NoSearchError naming the model", err)
			}
			if ch := e.sender.channels(); len(ch) != 0 {
				t.Fatalf("sent to %v", ch)
			}
		})
	}
}

// A search the provider reports failed, or a reply without a search
// result, is ErrSearchFailed; a search that found nothing is no hits.
func TestSearchOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		found *SearchFound
		fail  bool
	}{
		{"provider failure", &SearchFound{Failure: "max_uses_exceeded"}, true},
		{"no search result on the reply", nil, true},
		{"nothing found", &SearchFound{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := searchEnv(t, nil, "a")
			e.chats.found = tc.found
			hits, err := e.router.Search(context.Background(), searchCall(e), SearchQuery{Text: "q"})
			if tc.fail != errors.Is(err, ErrSearchFailed) || !tc.fail && (err != nil || len(hits) != 0) {
				t.Fatalf("hits %+v err %v", hits, err)
			}
		})
	}
}

// A delegated subagent run (Run != Root) forwards its ParentRun into
// usage attribution so usage.Begin accepts the search call.
func TestSearchForwardsParentRunLineage(t *testing.T) {
	t.Parallel()
	e, _ := searchEnv(t, nil, "a")
	e.chats.found = &SearchFound{Hits: []domain.SearchHit{{Title: "1", URL: "https://go.dev"}}}
	var got usagedomain.Lineage
	log := e.usage.log()
	begin := log.Begin
	log.Begin = beginFunc(func(ctx context.Context, in usageapp.BeginInput) error {
		attr := in.Attribution
		attr.AttemptID = usagedomain.AttemptIDOf(in.Lease)
		if err := attr.Validate(); err != nil {
			return err
		}
		got = in.Attribution.Lineage
		return begin.Do(ctx, in)
	})
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, log, true, noBackoff)

	c := searchCall(e)
	c.Run, c.Root, c.Parent = "child-run", "root-run", "root-run"
	if _, err := e.router.Search(context.Background(), c, SearchQuery{Text: "q"}); err != nil {
		t.Fatalf("subagent Search failed: %v", err)
	}
	want := usagedomain.Lineage{RunID: "child-run", RootRunID: "root-run", ParentRunID: "root-run"}
	if got != want {
		t.Fatalf("lineage = %+v, want %+v", got, want)
	}
}

// A multi-protocol channel listing a non-searchable format first still
// serves search through its first allowed searchable format and that
// format's endpoint, unless the binding restricts it away; aggregate
// groups pick searchable formats on their sources the same way.
func TestSearchMultiProtocolChannelAndGroup(t *testing.T) {
	t.Parallel()
	t.Run("direct multi-protocol picks searchable format and endpoint", func(t *testing.T) {
		e, _ := searchEnv(t, nil, "relay")
		c, err := domain.NewChannel("relay", domain.OwnerScope(owner), "relay", "https://relay.example/v1", domain.FormatOpenAI,
			domain.Location{Kind: egressdomain.LocationServer},
			domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k", Payload: []byte("sk-relay")}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.SetFormats([]domain.Format{domain.FormatOpenAI, domain.FormatAnthropic, domain.FormatGoogle}); err != nil {
			t.Fatal(err)
		}
		if err := c.SetEndpoints(domain.Endpoints{
			domain.FormatAnthropic: {Mode: domain.EndpointBase, URL: "https://relay.example/claude"},
		}); err != nil {
			t.Fatal(err)
		}
		e.routes.chans["relay"] = c.Snapshot()
		e.chats.found = &SearchFound{Hits: []domain.SearchHit{{Title: "ok", URL: "https://go.dev"}}}

		if _, err := e.router.Search(context.Background(), searchCall(e), SearchQuery{Text: "q"}); err != nil {
			t.Fatalf("multi-protocol search failed: %v", err)
		}
		if len(e.chats.configs) != 1 || e.chats.configs[0].BaseURL != "https://relay.example/claude" {
			t.Fatalf("configs = %+v, want anthropic base URL", e.chats.configs)
		}
	})

	t.Run("binding restricting channel to openai cannot search", func(t *testing.T) {
		e, _ := searchEnv(t, nil, "relay")
		c, err := domain.NewChannel("relay", domain.OwnerScope(owner), "relay", "https://relay.example/v1", domain.FormatOpenAI,
			domain.Location{Kind: egressdomain.LocationServer},
			domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k", Payload: []byte("sk-relay")}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.SetFormats([]domain.Format{domain.FormatOpenAI, domain.FormatAnthropic}); err != nil {
			t.Fatal(err)
		}
		e.routes.chans["relay"] = c.Snapshot()
		onlyOpenAI, err := domain.NewFormatSet([]domain.Format{domain.FormatOpenAI})
		if err != nil {
			t.Fatal(err)
		}
		e.routes.model.Bindings[0].Formats = onlyOpenAI

		_, err = e.router.Search(context.Background(), searchCall(e), SearchQuery{Text: "q"})
		var ns *NoSearchError
		if !errors.As(err, &ns) || ns.Model != "m1" {
			t.Fatalf("err = %v, want NoSearchError", err)
		}
	})

	t.Run("aggregate group selects searchable source format", func(t *testing.T) {
		e, _ := searchEnv(t, nil)
		sys, err := NewSystemChannels([]SystemChannel{
			{
				ID:     "pub",
				Models: []SystemListing{{Model: "m1"}},
				Sources: []SystemChannel{
					{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.example", Key: kernel.NewSecret("k1"),
						Models: []SystemListing{{Model: "m1"}}},
					{ID: "s2", Format: domain.FormatOpenAI, Formats: []domain.Format{domain.FormatOpenAI, domain.FormatGoogle},
						BaseURL: "https://s2.example/v1",
						Endpoints: domain.Endpoints{
							domain.FormatGoogle: {Mode: domain.EndpointBase, URL: "https://s2.example/gemini"},
						},
						Key: kernel.NewSecret("k2"), Models: []SystemListing{{Model: "m1"}}},
				},
			},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSystem(sys), noBackoff)
		e.chats.found = &SearchFound{Hits: []domain.SearchHit{{Title: "ok", URL: "https://go.dev"}}}

		if _, err := e.router.Search(context.Background(), searchCall(e), SearchQuery{Text: "q"}); err != nil {
			t.Fatalf("group search failed: %v", err)
		}
		if len(e.chats.configs) != 1 || e.chats.configs[0].BaseURL != "https://s2.example/gemini" {
			t.Fatalf("group configs = %+v, want s2 google endpoint", e.chats.configs)
		}
	})
}

// A transient upstream search error inside a 200 reply (such as Anthropic's
// too_many_requests) fails the attempt while preserving billed token usage,
// retries, and fails over to the next searchable channel.
func TestSearchTransientErrorFailsOverAndKeepsUsage(t *testing.T) {
	t.Parallel()
	e, _ := searchEnv(t, nil, "a", "b")
	p := domain.DefaultRetryPolicy()
	p.MaxRetries = 1
	p.InitialDelay = 0
	p.MaxDelay = 0
	p.JitterRatio = 0

	var finishes []usageapp.FinishInput
	log := e.usage.log()
	origFinish := log.Finish
	log.Finish = finishFunc(func(ctx context.Context, in usageapp.FinishInput) error {
		finishes = append(finishes, in)
		return origFinish.Do(ctx, in)
	})
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, log, true, WithRetryPolicy(p), WithClock(wallclock.Clock{}))
	e.chats.foundFor = func(cfg ModelConfig) *SearchFound {
		if strings.HasPrefix(cfg.Origin, "a/") {
			return &SearchFound{Failure: "too_many_requests", FailureClass: domain.FailRateLimited}
		}
		return &SearchFound{Hits: []domain.SearchHit{{Title: "from-b", URL: "https://go.dev/b"}}}
	}

	hits, err := e.router.Search(context.Background(), searchCall(e), SearchQuery{Text: "q"})
	if err != nil {
		t.Fatalf("Search failed instead of failing over: %v", err)
	}
	if len(hits) != 1 || hits[0].Title != "from-b" {
		t.Fatalf("hits = %+v, want from-b", hits)
	}
	// Channel a was tried twice (initial + 1 retry), then switched to b.
	if ch := e.sender.channels(); !slices.Equal(ch, []string{"a", "a", "b"}) {
		t.Fatalf("channels tried = %v, want [a a b]", ch)
	}
	if len(finishes) != 3 {
		t.Fatalf("finishes = %d, want 3", len(finishes))
	}
	for i := range 2 {
		if finishes[i].Failure == nil || !finishes[i].Usage.Known || finishes[i].Usage.Input != 3 || finishes[i].Usage.Output != 2 {
			t.Fatalf("failed attempt %d finish = %+v, want failed with real billed usage", i, finishes[i])
		}
	}
	if finishes[2].Failure != nil || !finishes[2].Usage.Known {
		t.Fatalf("winning attempt finish = %+v, want succeeded", finishes[2])
	}
}

// When a searchable channel exists but is temporarily not ready (unbound
// machine or disabled), Search preserves ErrNoReadyCandidate instead of
// misreporting NoSearchError.
func TestSearchPreservesUnavailableSearchableChannel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(*domain.Channel)
	}{
		{"disabled searchable channel", func(c *domain.Channel) {
			if err := c.Disable(); err != nil {
				t.Fatal(err)
			}
		}},
		{"unbound machine searchable channel", func(c *domain.Channel) {
			// Rebuilt below with unbound machine location.
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := searchEnv(t, nil, "a")
			loc := domain.Location{Kind: egressdomain.LocationServer}
			if tc.name == "unbound machine searchable channel" {
				loc = domain.Location{Kind: egressdomain.LocationMachine}
			}
			c, err := domain.NewChannel("a", domain.OwnerScope(owner), "a", "https://a.example", domain.FormatAnthropic,
				loc, domain.Credential{Ref: domain.CredentialRef{Kind: domain.RefSealed, KeyID: "k", Payload: []byte("sk-a")}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			tc.setup(c)
			e.routes.chans["a"] = c.Snapshot()

			_, err = e.router.Search(context.Background(), searchCall(e), SearchQuery{Text: "q"})
			var ns *NoSearchError
			if errors.As(err, &ns) {
				t.Fatalf("got NoSearchError (%v), want ErrNoReadyCandidate", err)
			}
			if !errors.Is(err, domain.ErrNoReadyCandidate) {
				t.Fatalf("err = %v, want ErrNoReadyCandidate", err)
			}
		})
	}
}

type advancingLease struct {
	cur kernel.LeaseRef
}

func (l *advancingLease) CurrentLease(context.Context) (kernel.LeaseRef, error) { return l.cur, nil }

// A SearchCall carrying a live LeaseSource uses the source's latest
// generation on retries/switches and recovers if Begin encounters
// ErrLeaseLost right as the lease advances across a background handoff.
func TestSearchFollowsLeaseSourceAcrossHandoff(t *testing.T) {
	t.Parallel()
	e, _ := searchEnv(t, nil, "a", "b")
	p := domain.DefaultRetryPolicy()
	p.MaxRetries = 0
	g1 := kernel.LeaseRef{Key: "exec:e1", Gen: 1}
	g2 := kernel.LeaseRef{Key: "exec:e1", Gen: 2}
	src := &advancingLease{cur: g1}

	var seen []kernel.LeaseRef
	log := e.usage.log()
	origBegin := log.Begin
	log.Begin = beginFunc(func(ctx context.Context, in usageapp.BeginInput) error {
		seen = append(seen, in.Lease)
		if in.Lease == g1 {
			// Simulate handoff committing right before Begin on g1 runs.
			src.cur = g2
			return store.ErrLeaseLost
		}
		return origBegin.Do(ctx, in)
	})
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, log, true, WithRetryPolicy(p), noBackoff)
	e.chats.found = &SearchFound{Hits: []domain.SearchHit{{Title: "ok", URL: "https://go.dev"}}}

	c := searchCall(e)
	c.Lease = src
	if _, err := e.router.Search(context.Background(), c, SearchQuery{Text: "q"}); err != nil {
		t.Fatalf("Search with advancing LeaseSource failed: %v", err)
	}
	if !slices.Equal(seen, []kernel.LeaseRef{g1, g2}) {
		t.Fatalf("leases seen by Begin = %v, want [%v %v]", seen, g1, g2)
	}
}

// Router.Search bills per-call native search fees alongside token usage and
// freezes the channel's configured price at Begin.
func TestSearchBillsQueriesAndFreezesPrice(t *testing.T) {
	t.Parallel()
	e, _ := searchEnv(t, nil)
	sys, err := NewSystemChannels([]SystemChannel{{
		ID:      "srv",
		Format:  domain.FormatGoogle,
		BaseURL: "https://srv.example",
		Key:     kernel.NewSecret("k-srv"),
		Models: []SystemListing{{
			Model: "m1",
			Price: Price{
				Input:  1.0,
				Output: 5.0,
				Search: 0.01,
			},
		}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	var begun usageapp.BeginInput
	var finished usageapp.FinishInput
	log := e.usage.log()
	origBegin, origFinish := log.Begin, log.Finish
	log.Begin = beginFunc(func(ctx context.Context, in usageapp.BeginInput) error {
		begun = in
		return origBegin.Do(ctx, in)
	})
	log.Finish = finishFunc(func(ctx context.Context, in usageapp.FinishInput) error {
		finished = in
		return origFinish.Do(ctx, in)
	})

	at := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, log, true,
		WithSystem(sys), WithClock(logicalclock.New(at)), noBackoff)
	e.chats.found = &SearchFound{
		Hits:    []domain.SearchHit{{Title: "ok", URL: "https://go.dev"}},
		Queries: 2,
	}

	if _, err := e.router.Search(context.Background(), searchCall(e), SearchQuery{Text: "q"}); err != nil {
		t.Fatalf("Search: %v", err)
	}
	wantPrice := usagedomain.Price{
		Input:  usagedomain.ToMicro(1.0),
		Output: usagedomain.ToMicro(5.0),
		Search: usagedomain.ToMicro(0.01),
	}
	if !begun.Attribution.Price.Equal(wantPrice) {
		t.Fatalf("frozen Begin price = %+v, want %+v", begun.Attribution.Price, wantPrice)
	}
	if finished.Usage.Searches != 2 || finished.Usage.Input != 3 || finished.Usage.Output != 2 {
		t.Fatalf("finished usage = %+v, want input=3 output=2 searches=2", finished.Usage)
	}
	// Token cost: ceil((3*1_000_000 + 2*5_000_000) / 1_000_000) = 13 micro-credits;
	// Search cost: 2 * 10_000 = 20_000 micro-credits -> total 20_013 micro-credits.
	if got, want := begun.Attribution.Price.Cost(finished.Usage), int64(20_013); got != want {
		t.Fatalf("billed cost = %d micro-credits, want %d", got, want)
	}

	// Cancel race: if context cancels right as the upstream search reply lands,
	// failed settlement must still record the executed search queries.
	ctx, cancel := context.WithCancel(context.Background())
	e.chats.foundFor = func(ModelConfig) *SearchFound {
		cancel()
		return &SearchFound{
			Hits:    []domain.SearchHit{{Title: "late", URL: "https://go.dev"}},
			Queries: 2,
		}
	}
	finished = usageapp.FinishInput{}
	if _, err := e.router.Search(ctx, searchCall(e), SearchQuery{Text: "q"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Search err = %v, want context.Canceled", err)
	}
	if finished.Failure == nil || !finished.Failure.Cancelled || finished.Usage.Searches != 2 || finished.Usage.Input != 3 {
		t.Fatalf("canceled settlement = %+v, want cancelled with input=3 searches=2", finished)
	}
}
