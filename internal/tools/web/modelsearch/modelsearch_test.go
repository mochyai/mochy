package modelsearch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

// The hits the query admits come back in order, each matched by its site
// (a redirect link by the site the provider names), cut to the limit.
func TestWebHits(t *testing.T) {
	hits := []modeldomain.SearchHit{
		{Title: "1", URL: "https://go.dev/a", Snippet: "s1"}, {Title: "2", URL: "https://other.example/b"},
		{Title: "3", URL: "https://pkg.go.dev/c"}, {Title: "4", URL: "https://redirect.example/x", Site: "go.dev"},
		{Title: "5", URL: "https://go.dev/d"},
	}
	got := webHits(hits, web.SearchQuery{Limit: 3, AllowedDomains: []string{"go.dev"}})
	var titles []string
	for _, h := range got {
		titles = append(titles, h.Title)
	}
	if !slices.Equal(titles, []string{"1", "3", "4"}) ||
		got[0].Snippet != "s1" || got[0].Site != "" ||
		got[2].URL != "https://redirect.example/x" || got[2].Site != "go.dev" {
		t.Fatalf("hits %+v", got)
	}
	if got := webHits(hits, web.SearchQuery{Limit: 10, BlockedDomains: []string{"go.dev"}}); len(got) != 1 || got[0].Title != "2" {
		t.Fatalf("blocked: %+v", got)
	}
	if got := webHits(nil, web.SearchQuery{Limit: 3}); got == nil || len(got) != 0 {
		t.Fatalf("no hits: %#v", got)
	}
}

// NoSearchError (even wrapped) becomes KindUnavailable with its own
// message; other failures are KindUpstream; cancellation is bare.
func TestClassifyError(t *testing.T) {
	ctx := context.Background()
	ns := &modelapp.NoSearchError{Model: "deepseek-chat"}
	var we *web.Error
	if err := classifyError(ctx, fmt.Errorf("bind model: %w", ns)); !errors.As(err, &we) ||
		we.Kind != web.KindUnavailable || we.Err.Error() != ns.Error() {
		t.Fatalf("no search: %v", err)
	}
	if err := classifyError(ctx, modelapp.ErrSearchFailed); !errors.As(err, &we) || we.Kind != web.KindUpstream {
		t.Fatalf("upstream: %v", err)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if err := classifyError(canceled, errors.New("aborted")); !errors.Is(err, context.Canceled) || errors.As(err, &we) {
		t.Fatalf("canceled: %v", err)
	}
}
