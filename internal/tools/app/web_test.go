//go:build darwin || linux

package app_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/app/apptest"
	"github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

func TestWebTools(t *testing.T) {
	t.Parallel()
	e := newEnv(t, allTools(fakeSearcher{}))
	for _, tc := range []struct {
		name, tool, args string
		isError          bool
		contains         string
	}{
		{"search", app.ToolWebSearch, `{"query":"go"}`, false, `Web search results for query: "go"` + "\n\nLinks: [" +
			`{"title":"go","url":"https://e.x/a","snippet":"s"},`},
		{"search asks for ten hits", app.ToolWebSearch, `{"query":"go"}`, false, `"url":"https://e.x/j"`},
		{"search empty", app.ToolWebSearch, `{"query":" "}`, true, errText("Missing query")},
		{"search both filters", app.ToolWebSearch, `{"query":"go","allowed_domains":["a.com"],"blocked_domains":["b.com"]}`, true,
			errText("Cannot specify both allowed_domains and blocked_domains in the same request")},
		{"fetch html", app.ToolWebFetch, `{"url":"https://e.x/html"}`, false, "# Title\n\nFish & chips"},
		{"fetch json", app.ToolWebFetch, `{"url":"https://e.x/json"}`, false, `{"a":1}`},
		{"fetch binary", app.ToolWebFetch, `{"url":"https://e.x/png"}`, true, "not text"},
		{"fetch 404 keeps the body", app.ToolWebFetch, `{"url":"https://e.x/404"}`, false, "answered HTTP 404.\n\nno such page, try /docs"},
		{"fetch blocked", app.ToolWebFetch, `{"url":"https://e.x/blocked"}`, true, "blocked"},
		{"fetch literal private IP", app.ToolWebFetch, `{"url":"http://127.0.0.1/"}`, true,
			errText(`Invalid URL "http://127.0.0.1/". Private/loopback addresses are not allowed.`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := e.inv(tc.tool, tc.args)
			inv.World = nil // web tools need no world
			o := e.exec(t, inv)
			wantText(t, o, tc.isError, tc.contains)
			if tc.name == "fetch html" && (strings.Contains(text(o), "x()") || strings.Contains(text(o), "p{}")) {
				t.Fatalf("script or style leaked: %q", text(o))
			}
		})
	}
}

// recording passes calls on and keeps what they were asked.
type recording struct {
	fakeSearcher
	fakeFetcher
	queries []web.SearchQuery
	urls    []string
}

func (r *recording) Search(ctx context.Context, q web.SearchQuery) ([]web.SearchHit, error) {
	r.queries = append(r.queries, q)
	if q.Text == "nothing" {
		return nil, nil
	}
	return r.fakeSearcher.Search(ctx, q)
}

func (r *recording) Fetch(ctx context.Context, q web.FetchRequest) (web.FetchResponse, error) {
	r.urls = append(r.urls, q.URL)
	return r.fakeFetcher.Fetch(ctx, q)
}

func recordingEnv(t *testing.T) (*env, *recording) {
	r := &recording{}
	g := generalTools(app.GeneralDeps{})
	return newEnv(t, append(g, apptest.WebTools(r, r)...)), r
}

// Port of web_test.go TestValidateWebSearchInput, TestNewWebSearchTool
// and TestFirecrawlSearchFormatsHits: the old input (query, one of the
// domain filters, no limit) reaches the backend as given, ten hits asked;
// bad input sends nothing; no hits reads "No links found."; the result
// is external content.
func TestWebSearch(t *testing.T) {
	t.Parallel()
	e, r := recordingEnv(t)
	for _, args := range []string{`{"query":""}`, `{"query":"x","allowed_domains":["a.com"],"blocked_domains":["b.com"]}`} {
		if o := e.exec(t, e.inv(app.ToolWebSearch, args)); !o.IsError || o.Sources != nil {
			t.Fatalf("%s: %q sources %v", args, text(o), o.Sources)
		}
	}
	if len(r.queries) != 0 {
		t.Fatalf("invalid input reached the backend: %+v", r.queries)
	}
	inv := e.inv(app.ToolWebSearch, `{"query":"golang generics","allowed_domains":["go.dev"]}`)
	o := e.exec(t, inv)
	if o.IsError {
		t.Fatalf("result %q display %s", text(o), o.Display)
	}
	var disp struct {
		WebSearch *domain.WebSearchDisplay `json:"web_search"`
	}
	if err := json.Unmarshal(o.Display, &disp); err != nil || disp.WebSearch == nil {
		t.Fatalf("expected structured web_search display, got %s (err=%v)", o.Display, err)
	}
	if disp.WebSearch.Query != "golang generics" ||
		disp.WebSearch.ResultCount != 10 || len(disp.WebSearch.Results) != 10 {
		t.Fatalf("unexpected web_search display: %+v", disp.WebSearch)
	}
	if !slices.Equal(o.Sources, []wire.SourceID{wire.SourceID("web:" + inv.Exec)}) {
		t.Fatalf("sources %v", o.Sources)
	}
	want := web.SearchQuery{Text: "golang generics", Limit: 10, AllowedDomains: []string{"go.dev"}}
	if len(r.queries) != 1 || !reflect.DeepEqual(r.queries[0], want) {
		t.Fatalf("backend got %+v, want %+v", r.queries, want)
	}
	e.exec(t, e.inv(app.ToolWebSearch, `{"query":"x","blocked_domains":["b.com"]}`))
	if q := r.queries[1]; q.AllowedDomains != nil || !slices.Equal(q.BlockedDomains, []string{"b.com"}) {
		t.Fatalf("blocked filter %+v", q)
	}
	wantExact(t, e.exec(t, e.inv(app.ToolWebSearch, `{"query":"nothing"}`)), false,
		"Web search results for query: \"nothing\"\n\nNo links found.")
	info := webInfo(t, e, app.ToolWebSearch)
	params, _ := info.ParamsOneOf.ToJSONSchema()
	if strings.Contains(info.Desc, "{{CURRENT_MONTH_YEAR}}") ||
		!strings.Contains(info.Desc, "Use the current year from the conversation context") ||
		strings.Contains(info.Desc, "Outputs over") || strings.Contains(info.Desc, "move to the background") || params.Properties.Len() != 3 ||
		!slices.Equal(params.Required, []string{"query"}) {
		t.Fatalf("description or schema: %v %+v", params.Required, info.Desc)
	}
}

type redirectSearcher struct{}

func (redirectSearcher) Search(_ context.Context, _ web.SearchQuery) ([]web.SearchHit, error) {
	return []web.SearchHit{{
		Title:   "Redirect Docs",
		URL:     "https://redirect.example/x",
		Snippet: "s",
		Site:    "docs.example.com",
	}}, nil
}

// Redirect hits keep their resolved Site host in display metadata while keeping
// the model-facing Links JSON free of display-only fields.
func TestWebSearchRedirectSiteDisplayOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t, append(generalTools(app.GeneralDeps{}), apptest.WebTools(redirectSearcher{}, fakeFetcher{})...))
	o := e.exec(t, e.inv(app.ToolWebSearch, `{"query":"docs"}`))
	if o.IsError {
		t.Fatalf("unexpected error result: %q", text(o))
	}
	var disp struct {
		WebSearch *domain.WebSearchDisplay `json:"web_search"`
	}
	if err := json.Unmarshal(o.Display, &disp); err != nil || disp.WebSearch == nil {
		t.Fatalf("expected structured web_search display, got %s (err=%v)", o.Display, err)
	}
	if len(disp.WebSearch.Results) != 1 || disp.WebSearch.Results[0].Site != "docs.example.com" {
		t.Fatalf("unexpected web_search display results: %+v", disp.WebSearch.Results)
	}
	modelText := text(o)
	if !strings.Contains(modelText, `"url":"https://redirect.example/x"`) {
		t.Fatalf("missing redirect URL in model text: %q", modelText)
	}
	if strings.Contains(modelText, `"site"`) {
		t.Fatalf("model-facing Links JSON leaked site field: %q", modelText)
	}
}

// Port of web_test.go TestValidateWebFetchURL, TestDoWebFetch and
// TestWebFetchOutputFormatMessageExcludesMetadata: http is upgraded to
// https; an over-long, unparseable or credentialed URL is refused before
// anything is fetched; the page comes back as markdown, and its title,
// final URL, host and favicon go to the display only, never the model.
func TestWebFetch(t *testing.T) {
	t.Parallel()
	e, r := recordingEnv(t)
	for _, tc := range []struct{ url, want string }{
		{"https://e.x/" + strings.Repeat("a", domain.MaxFetchURL), errText("URL exceeds maximum length of 2000 characters")},
		{"://nope", errText(`Invalid URL. The URL provided could not be parsed.`)},
		{"https://user:pass@e.x/", errText(`Invalid URL "https://user:xxxxx@e.x/". URLs with embedded credentials are not allowed.`)},
	} {
		args, _ := json.Marshal(map[string]string{"url": tc.url})
		wantExact(t, e.exec(t, e.inv(app.ToolWebFetch, string(args))), true, tc.want)
	}
	if len(r.urls) != 0 {
		t.Fatalf("an invalid URL was fetched: %v", r.urls)
	}
	inv := e.inv(app.ToolWebFetch, `{"url":"http://e.x/docs/page"}`)
	o := e.exec(t, inv)
	if !slices.Equal(r.urls, []string{"https://e.x/docs/page"}) {
		t.Fatalf("fetched %v, want the https URL", r.urls)
	}
	wantExact(t, o, false, "See [the docs](https://e.x/a).")
	if string(o.Display) != `{"web_fetch":{"title":"The Page","url":"https://e.x/docs/page","host":"e.x","favicon":"https://e.x/fav.ico"}}` {
		t.Fatalf("display %s", o.Display)
	}
	if !slices.Equal(o.Sources, []wire.SourceID{wire.SourceID("web:" + inv.Exec)}) {
		t.Fatalf("sources %v", o.Sources)
	}
	// Metadata the page lacks is left out; host and URL are always there.
	o = e.exec(t, e.inv(app.ToolWebFetch, `{"url":"https://e.x/json"}`))
	if string(o.Display) != `{"web_fetch":{"url":"https://e.x/json","host":"e.x"}}` {
		t.Fatalf("display %s", o.Display)
	}
	if o = e.exec(t, e.inv(app.ToolWebFetch, `{"url":"https://e.x/png"}`)); o.Display != nil || o.Sources != nil {
		t.Fatalf("a refused page carries display %s sources %v", o.Display, o.Sources)
	}
	// A hosted backend's page passes through as it came, with the title
	// and favicon it reported.
	o = e.exec(t, e.inv(app.ToolWebFetch, `{"url":"https://e.x/hosted"}`))
	wantExact(t, o, false, "# Hosted\n\nmain content")
	if string(o.Display) != `{"web_fetch":{"title":"Hosted","url":"https://e.x/hosted/","host":"e.x","favicon":"https://e.x/h.ico"}}` {
		t.Fatalf("display %s", o.Display)
	}
	info := webInfo(t, e, app.ToolWebFetch)
	if !strings.Contains(info.Desc, "HTTP is automatically upgraded to HTTPS") ||
		strings.Contains(info.Desc, "MCP") || strings.Contains(info.Desc, "gh CLI") ||
		strings.Contains(info.Desc, "Outputs over") || strings.Contains(info.Desc, "move to the background") {
		t.Fatalf("description %q", info.Desc)
	}
}

// A WebFetch call that still carries the old tool's prompt argument gets the
// page, whole and unprocessed, and the backend is asked for the URL alone:
// nothing summarizes it (the old tool's prompt argument, commits-2#37).
func TestWebFetchIgnoresPrompt(t *testing.T) {
	t.Parallel()
	e, r := recordingEnv(t)
	plain := e.exec(t, e.inv(app.ToolWebFetch, `{"url":"https://e.x/page"}`))
	withPrompt := e.exec(t, e.inv(app.ToolWebFetch, `{"url":"https://e.x/page","prompt":"summarize this in one line"}`))
	wantExact(t, withPrompt, false, text(plain))
	if !strings.Contains(text(withPrompt), "See [the docs](https://e.x/a).") {
		t.Fatalf("result %q is not the page", text(withPrompt))
	}
	if !slices.Equal(r.urls, []string{"https://e.x/page", "https://e.x/page"}) {
		t.Fatalf("fetched %v, want the page twice", r.urls)
	}
}

func webInfo(t *testing.T, e *env, name string) *llm.ToolInfo {
	t.Helper()
	snaps, _ := e.cat.Select(owner, tool.Selection{Groups: []string{app.GroupWeb}})
	for _, s := range snaps {
		if s.Name == name {
			info, err := toolrt.ToolInfoOf(s)
			if err != nil {
				t.Fatal(err)
			}
			return info
		}
	}
	t.Fatalf("no %s", name)
	return nil
}

// With no deployment backend and every user on auto, a search falls to the
// conversation model; one whose channels cannot search answers with what
// the user and the model can do, and the tool stays in the set.
func TestSearchWithoutBackend(t *testing.T) {
	t.Parallel()
	e := newEnv(t, allTools(nil))
	wantExact(t, e.exec(t, e.inv(app.ToolWebSearch, `{"query":"go"}`)), true,
		errText(`Web search is unavailable: the channels of model "test-model" have no built-in search. `+
			"The user can choose a search method in Settings → Web search. WebFetch still works for URLs you already know."))
}

// The old WebFetch read up to 10MiB (910e189 internal/tools/firecrawl.go:
// 30-33): a 3MB page comes back whole.
func TestFetchReadsTenMiB(t *testing.T) {
	t.Parallel()
	e := newEnv(t, allTools(fakeSearcher{}))
	o := e.exec(t, e.inv(app.ToolWebFetch, `{"url":"https://e.x/big"}`))
	if o.IsError || o.Spill == nil || o.Spill.Bytes != 3<<20 {
		t.Fatalf("IsError %v spill %+v, want the whole 3MiB saved", o.IsError, o.Spill)
	}
}
