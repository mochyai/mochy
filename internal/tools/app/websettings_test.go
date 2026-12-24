//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/app/apptest"
	"github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

// choiceRepo answers every Choice with set and keys.
type choiceRepo struct {
	set  domain.WebSettings
	keys map[string]app.StoredKey
}

func (r choiceRepo) Choice(context.Context, kernel.OwnerID) (domain.WebSettings, map[string]app.StoredKey, error) {
	return r.set, r.keys, nil
}

// keyed is keys of provider and key, by turns.
func keyed(pk ...string) map[string]app.StoredKey {
	m := map[string]app.StoredKey{}
	for i := 0; i+1 < len(pk); i += 2 {
		m[pk[i]] = app.StoredKey{Secret: kernel.NewSecret(pk[i+1])}
	}
	return m
}
func (r choiceRepo) View(context.Context, kernel.OwnerID) (domain.WebSettings, []string, error) {
	return r.set, nil, nil
}
func (r choiceRepo) Update(context.Context, kernel.OwnerID, app.WebUpdate) error { return nil }

// namedSearcher answers with one hit naming it.
type namedSearcher string

func (n namedSearcher) Search(context.Context, web.SearchQuery) ([]web.SearchHit, error) {
	return []web.SearchHit{{Title: string(n), URL: "https://e.x/" + string(n)}}, nil
}

// namedFetcher answers every page with its name.
type namedFetcher string

func (n namedFetcher) Fetch(_ context.Context, r web.FetchRequest) (web.FetchResponse, error) {
	return web.FetchResponse{FinalURL: r.URL, Status: 200, ContentType: "text/plain", Body: []byte("fetched by " + n)}, nil
}

// modelSearches records the calls it searched for; a model in none cannot
// search.
type modelSearches struct {
	calls []modelapp.SearchCall
	none  map[modeldomain.ModelID]bool
}

func (m *modelSearches) For(c modelapp.SearchCall) web.Searcher {
	m.calls = append(m.calls, c)
	if m.none[c.Model] {
		return apptest.NoModelSearch{}.For(c)
	}
	return namedSearcher("model " + string(c.Model))
}

type catalogOf []modelapp.ModelEntry

func (c catalogOf) List(context.Context, kernel.OwnerID) ([]modelapp.ModelEntry, error) {
	return c, nil
}

// hostedAs opens each search and fetch provider named by it and the key it
// was given.
func hostedAs() app.HostedProviders {
	h := app.HostedProviders{
		Search: make(map[string]func(kernel.Secret) (web.Searcher, error), len(domain.SearchProviders)),
		Fetch:  make(map[string]func(kernel.Secret) (web.Fetcher, error), len(domain.FetchProviders)),
	}
	for _, p := range domain.SearchProviders {
		h.Search[p] = func(k kernel.Secret) (web.Searcher, error) { return namedSearcher(p + " key " + k.Reveal()), nil }
	}
	for _, p := range domain.FetchProviders {
		h.Fetch[p] = func(k kernel.Secret) (web.Fetcher, error) { return namedFetcher(p + " key " + k.Reveal()), nil }
	}
	return h
}

type webCase struct {
	repo     choiceRepo
	deploy   app.Deployment
	none     []modeldomain.ModelID
	runModel string
}

// run executes one tool call under c and returns its text and the model
// searches made.
func (c webCase) run(t *testing.T, tool, args string) (string, []modelapp.SearchCall) {
	t.Helper()
	ms := &modelSearches{none: map[modeldomain.ModelID]bool{}}
	for _, m := range c.none {
		ms.none[m] = true
	}
	s, err := app.NewWeb(app.WebDeps{Repo: c.repo, Model: ms, Hosted: hostedAs(), Default: c.deploy, Direct: namedFetcher("direct"),
		Models: catalogOf{{ID: "id-a", Key: "model-a"}, {ID: "id-b", Key: "model-b"}}})
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, app.NewWebTools(s))
	inv := e.inv(tool, args)
	inv.Model, inv.Tree, inv.RootRun, inv.ParentRun = c.runModel, "tree", "root", "parent"
	return text(e.exec(t, inv)), ms.calls
}

const unavailableTail = ". The user can choose a search method in Settings → Web search. WebFetch still works for URLs you already know."

// Who serves a WebSearch call, cell by cell (docs/web-search.md section
// 4): what the user chose, else the deployment's provider, else the
// conversation model; a choice that cannot serve says why and never falls
// back to another backend.
func TestSearchResolution(t *testing.T) {
	t.Parallel()
	deploy := app.Deployment{SearchName: "firecrawl", Search: namedSearcher("deployment")}
	auto, byModel := domain.DefaultWeb, domain.WebSettings{Method: domain.SearchByModel}
	for _, tc := range []struct {
		name  string
		c     webCase
		want  string
		model modeldomain.ModelID // the model searched with, "" for none
	}{
		{"auto uses the deployment's provider", webCase{repo: choiceRepo{set: auto}, deploy: deploy, runModel: "id-a"},
			`"title":"deployment"`, ""},
		{"auto without one uses the conversation model", webCase{repo: choiceRepo{set: auto}, runModel: "id-a"},
			`"title":"model id-a"`, "id-a"},
		{"auto with a conversation model that cannot search", webCase{repo: choiceRepo{set: auto}, runModel: "id-a",
			none: []modeldomain.ModelID{"id-a"}}, `the channels of model \"test-model\" have no built-in search` + unavailableTail, "id-a"},
		{"model search on the conversation's model", webCase{repo: choiceRepo{set: byModel}, deploy: deploy, runModel: "id-a"},
			`"title":"model id-a"`, "id-a"},
		{"a chosen model other than the conversation's is used", webCase{
			repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchByModel, Model: "model-b"}}, deploy: deploy, runModel: "id-a"},
			`"title":"model id-b"`, "id-b"},
		{"a chosen model that was deleted", webCase{
			repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchByModel, Model: "gone"}}, deploy: deploy, runModel: "id-a"},
			`the model \"gone\" chosen for search no longer exists` + unavailableTail, ""},
		{"a chosen model that cannot search", webCase{
			repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchByModel, Model: "model-b"}}, runModel: "id-a",
			none: []modeldomain.ModelID{"id-b"}}, `have no built-in search` + unavailableTail, "id-b"},
		{"the chosen provider with the user's key", webCase{
			repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchByProvider, Provider: "exa"}, keys: keyed("exa", "ek")}, deploy: deploy},
			`"title":"exa key ek"`, ""},
		{"the chosen provider without a key does not fall back", webCase{
			repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchByProvider, Provider: "exa"}}, deploy: deploy},
			`no API key is saved for the search provider \"exa\"` + unavailableTail, ""},
		{"a saved key that does not open", webCase{
			repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchByProvider, Provider: "exa"},
				keys: map[string]app.StoredKey{"exa": {Unreadable: true}}}, deploy: deploy},
			`cannot be opened; save it again` + unavailableTail, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, calls := tc.c.run(t, app.ToolWebSearch, `{"query":"go"}`)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("result %q, want it to contain %q", got, tc.want)
			}
			switch {
			case tc.model == "" && len(calls) > 0:
				t.Fatalf("searched with a model: %+v", calls)
			case tc.model != "" && (len(calls) != 1 || calls[0].Model != tc.model):
				t.Fatalf("model searches %+v, want one with %q", calls, tc.model)
			}
		})
	}
}

// A model search runs on the caller's route under the call's lease,
// attributed to its run and tree.
func TestSearchModelCall(t *testing.T) {
	t.Parallel()
	_, calls := webCase{repo: choiceRepo{set: domain.DefaultWeb}, runModel: "id-a"}.run(t, app.ToolWebSearch, `{"query":"go"}`)
	if len(calls) != 1 {
		t.Fatalf("calls %+v", calls)
	}
	c := calls[0]
	var lease kernel.LeaseRef
	if c.Lease != nil {
		var err error
		if lease, err = c.Lease.CurrentLease(t.Context()); err != nil {
			t.Fatalf("CurrentLease: %v", err)
		}
	}
	if c.Owner != owner || c.Model != "id-a" || c.Run != "run" || c.Root != "root" || c.Parent != "parent" || c.Tree != "tree" ||
		lease.Gen != 1 || lease.Key == "" {
		t.Fatalf("call %+v lease %+v", c, lease)
	}
}

const fetchUnavailableTail = ". The user can choose a fetch method in Settings → Web search."

// Who serves a WebFetch call, cell by cell (docs/web-search.md section
// 5.2), whoever searches: the direct fetcher when chosen; the provider the
// user chose with their key, never another when it has none; on auto the
// deployment's fetch provider, else the direct fetcher.
func TestFetchResolution(t *testing.T) {
	t.Parallel()
	deploy := app.Deployment{SearchName: "brave", Search: namedSearcher("deployment"), FetchName: "jina", Fetch: namedFetcher("deployment")}
	fetchBy := func(p string, keys map[string]app.StoredKey) choiceRepo {
		return choiceRepo{set: domain.WebSettings{Method: domain.SearchAuto, Fetch: domain.FetchByProvider, FetchProvider: p}, keys: keys}
	}
	for _, tc := range []struct {
		name string
		c    webCase
		want string
	}{
		{"auto uses the deployment's fetch provider", webCase{repo: choiceRepo{set: domain.DefaultWeb}, deploy: deploy},
			"fetched by deployment"},
		{"auto without one fetches directly", webCase{repo: choiceRepo{set: domain.DefaultWeb}}, "fetched by direct"},
		{"direct ignores the deployment's provider", webCase{
			repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchAuto, Fetch: domain.FetchDirect}}, deploy: deploy},
			"fetched by direct"},
		{"the chosen provider with the user's key", webCase{repo: fetchBy("jina", keyed("jina", "jk")), deploy: deploy},
			"fetched by jina key jk"},
		{"the chosen provider without a key does not fall back", webCase{repo: fetchBy("tavily", keyed("exa", "ek")), deploy: deploy},
			`no API key is saved for the fetch provider \"tavily\"` + fetchUnavailableTail},
		{"a saved key that does not open", webCase{repo: fetchBy("exa", map[string]app.StoredKey{"exa": {Unreadable: true}}), deploy: deploy},
			`the saved API key of the fetch provider \"exa\" cannot be opened; save it again` + fetchUnavailableTail},
		{"the search provider does not fetch for the user", webCase{
			repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchByProvider, Provider: "firecrawl", Fetch: domain.FetchAuto},
				keys: keyed("firecrawl", "fk")}}, "fetched by direct"},
		{"one key serves a provider chosen for both", webCase{
			repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchByProvider, Provider: "exa", Fetch: domain.FetchByProvider,
				FetchProvider: "exa"}, keys: keyed("exa", "ek")}}, "fetched by exa key ek"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := tc.c.run(t, app.ToolWebFetch, `{"url":"https://e.x/a"}`); !strings.Contains(got, tc.want) {
				t.Fatalf("result %q, want %q", got, tc.want)
			}
		})
	}
}

type staticClock struct{ now time.Time }

func (c staticClock) Now() time.Time                        { return c.now }
func (c staticClock) NewTimer(d time.Duration) kernel.Timer { return wallTimer{time.NewTimer(d)} }

// WebSearch is always in the tool set and its precomputed ToolSnapshot hash is
// identical whatever the deployment's backend, the user's settings, or the
// process startup time, so a request prefix never drifts across restarts or
// month boundaries.
func TestWebSearchDefinitionFixed(t *testing.T) {
	t.Parallel()
	var snaps []wire.ToolSnapshot
	cases := []struct {
		deps app.WebDeps
		now  time.Time
	}{
		{app.WebDeps{Repo: choiceRepo{set: domain.DefaultWeb}}, time.Date(2026, time.January, 15, 0, 0, 0, 0, time.UTC)},
		{app.WebDeps{Repo: choiceRepo{set: domain.WebSettings{Method: domain.SearchByProvider, Provider: "exa", Fetch: domain.FetchDirect},
			keys: keyed("exa", "k")}, Default: app.Deployment{SearchName: "firecrawl", Search: namedSearcher("d"), FetchName: "firecrawl",
			Fetch: namedFetcher("d")}}, time.Date(2027, time.December, 31, 23, 59, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		d := tc.deps
		d.Hosted, d.Model, d.Direct = hostedAs(), &modelSearches{}, namedFetcher("direct")
		s, err := app.NewWeb(d)
		if err != nil {
			t.Fatal(err)
		}
		e := newEnvWith(t, app.Deps{Clock: staticClock{now: tc.now}}, app.NewWebTools(s))
		selected, _ := e.cat.Select(owner, allGroups)
		for _, snap := range selected {
			if snap.Name == app.ToolWebSearch {
				snaps = append(snaps, snap)
			}
		}
	}
	if len(snaps) != 2 || snaps[0].Hash == "" || snaps[0].Hash != snaps[1].Hash || snaps[0].Desc != snaps[1].Desc ||
		string(snaps[0].ParamsJSON) != string(snaps[1].ParamsJSON) {
		t.Fatalf("WebSearch snapshots differed: %+v vs %+v", snaps[0], snaps[1])
	}
}

// NewWeb refuses hosted search or fetch maps that do not match the
// providers a user may choose.
func TestNewWebChecksHosted(t *testing.T) {
	t.Parallel()
	h := hostedAs()
	delete(h.Search, "tavily")
	if _, err := app.NewWeb(app.WebDeps{Hosted: h}); err == nil {
		t.Fatal("a missing search provider was accepted")
	}
	h.Search["bing"] = h.Search["exa"]
	if _, err := app.NewWeb(app.WebDeps{Hosted: h}); err == nil {
		t.Fatal("an unknown search provider was accepted")
	}
	h = hostedAs()
	delete(h.Fetch, "jina")
	if _, err := app.NewWeb(app.WebDeps{Hosted: h}); err == nil {
		t.Fatal("a missing fetch provider was accepted")
	}
	h.Fetch["brave"] = h.Fetch["exa"]
	if _, err := app.NewWeb(app.WebDeps{Hosted: h}); err == nil {
		t.Fatal("a non-fetch provider in Fetch was accepted")
	}
}

// Update stores nothing invalid: settings that fail their check (an
// unknown method, a provider that does not do what it is chosen for, a
// provider method without one) and keys of unknown providers are refused
// before the repository is asked; a key of any provider is stored.
func TestWebUpdateChecks(t *testing.T) {
	t.Parallel()
	repo := &countingRepo{}
	s, err := app.NewWeb(app.WebDeps{Repo: repo, Hosted: hostedAs()})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []app.WebUpdate{
		{Settings: domain.WebSettings{Method: "x", Fetch: domain.FetchAuto}},
		{Settings: domain.WebSettings{Method: domain.SearchAuto, Fetch: "x"}},
		{Settings: domain.WebSettings{Method: domain.SearchByProvider, Provider: "jina", Fetch: domain.FetchAuto}},
		{Settings: domain.WebSettings{Method: domain.SearchAuto, Fetch: domain.FetchByProvider, FetchProvider: "brave"}},
		{Settings: domain.WebSettings{Method: domain.SearchAuto, Fetch: domain.FetchByProvider}},
		{Settings: domain.DefaultWeb, Keys: map[string]kernel.Secret{"bing": kernel.NewSecret("k")}},
	} {
		if _, err := s.Update(t.Context(), owner, u); !errors.Is(err, domain.ErrInvalidWebSettings) {
			t.Fatalf("%+v: err %v", u, err)
		}
	}
	if repo.updates != 0 {
		t.Fatalf("%d updates reached the repository", repo.updates)
	}
	ok := app.WebUpdate{Settings: domain.WebSettings{Method: domain.SearchByProvider, Provider: "brave",
		Fetch: domain.FetchByProvider, FetchProvider: "jina"}, Keys: map[string]kernel.Secret{"brave": kernel.NewSecret("b"), "jina": kernel.NewSecret("j")}}
	if _, err := s.Update(t.Context(), owner, ok); err != nil || repo.updates != 1 {
		t.Fatalf("valid update: err %v, %d updates", err, repo.updates)
	}
}

type countingRepo struct {
	choiceRepo
	updates int
}

func (r *countingRepo) Update(context.Context, kernel.OwnerID, app.WebUpdate) error {
	r.updates++
	return nil
}
