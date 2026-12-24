package sql

import (
	"context"
	"errors"
	"slices"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func TestUnlinked(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{
		{"ModelDeleteKeepsBindingsUnlinked", modelDeleteKeepsBindingsUnlinked},
		{"RoundTripAndDelete", unlinkedRoundTrip},
		{"FormatCascade", formatCascade},
	})
}

func fset(t *testing.T, fs ...domain.Format) domain.FormatSet {
	t.Helper()
	s, err := domain.NewFormatSet(fs)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// twoFormatChannel is a server channel listing openai and anthropic.
func twoFormatChannel(t *testing.T, scope domain.Scope, name string) *domain.Channel {
	t.Helper()
	c, err := domain.NewChannel(domain.ChannelID(uid("ch")), scope, name, "https://api.example.com/v1",
		domain.FormatOpenAI, domain.Location{Kind: egressdomain.LocationServer}, sealedCred("abcd"), nil)
	if err == nil {
		err = c.SetFormats([]domain.Format{domain.FormatOpenAI, domain.FormatAnthropic})
	}
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Old TestModelDeleteKeepsBindingsUnlinked: deleting a catalog model keeps
// its ids in every channel, unlinked, with their formats; an id the
// channel already holds unlinked is kept once, as it was; another owner's
// bindings of a same-named model stay.
func modelDeleteKeepsBindingsUnlinked(t *testing.T, db store.DB) {
	ctx := t.Context()
	chans, cat := NewChannels(db), NewCatalog(db)
	alice, bob := domain.OwnerScope(owner()), domain.OwnerScope(owner())
	openai, anthropic := fset(t, domain.FormatOpenAI), fset(t, domain.FormatAnthropic)
	ch := map[string]*domain.Channel{}
	for _, n := range []string{"plain", "override", "duplicate", "same-id"} {
		ch[n] = twoFormatChannel(t, alice, n)
	}
	ch["bob"] = twoFormatChannel(t, bob, "plain")
	if err := ch["duplicate"].AddUnlinked(domain.UnlinkedBinding{Upstream: "gone", Formats: openai}); err != nil {
		t.Fatal(err)
	}
	for _, c := range ch {
		if err := chans.Save(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	gone, kept, bobs := newModel(t, alice, "gone"), newModel(t, alice, "kept"), newModel(t, bob, "gone")
	bind := func(m *domain.CatalogModel, c *domain.Channel, up string, fs domain.FormatSet) {
		t.Helper()
		if err := m.Bind(domain.ModelBinding{Channel: c.ID(), Upstream: up, Formats: fs}, c.Scope()); err != nil {
			t.Fatal(err)
		}
	}
	bind(gone, ch["plain"], "gone", openai)
	bind(kept, ch["plain"], "kept", openai)
	bind(gone, ch["override"], "vendor/gone-api", anthropic)
	bind(gone, ch["duplicate"], "gone", anthropic)
	bind(gone, ch["duplicate"], "shared-api", openai)
	bind(kept, ch["duplicate"], "shared-api", anthropic)
	bind(gone, ch["same-id"], "gone", openai)
	bind(bobs, ch["bob"], "gone", openai)
	for _, m := range []*domain.CatalogModel{gone, kept, bobs} {
		if err := cat.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	stale, err := chans.Get(ctx, alice, ch["plain"].ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := cat.Delete(ctx, alice, gone.ID(), gone.Version()); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		want []domain.UnlinkedBinding
	}{
		{"plain", []domain.UnlinkedBinding{{Upstream: "gone", Formats: openai}}},
		{"override", []domain.UnlinkedBinding{{Upstream: "vendor/gone-api", Formats: anthropic}}},
		{"duplicate", []domain.UnlinkedBinding{{Upstream: "gone", Formats: openai}, {Upstream: "shared-api", Formats: openai}}},
		{"same-id", []domain.UnlinkedBinding{{Upstream: "gone", Formats: openai}}},
		{"bob", nil},
	} {
		c, err := chans.Get(ctx, ch[tt.name].Scope(), ch[tt.name].ID())
		if err != nil {
			t.Fatal(err)
		}
		if got := c.Unlinked(); !slices.Equal(got, tt.want) {
			t.Errorf("%s unlinked %v, want %v", tt.name, got, tt.want)
		}
	}
	if k, err := cat.Get(ctx, alice, kept.ID()); err != nil || len(k.Bindings()) != 2 {
		t.Fatalf("kept model %v %v", k, err)
	}
	if b, err := cat.Get(ctx, bob, bobs.ID()); err != nil || len(b.Bindings()) != 1 {
		t.Fatalf("bob's model %v %v", b, err)
	}
	if _, err := cat.Get(ctx, alice, gone.ID()); !errors.Is(err, app.ErrNotFound) {
		t.Fatalf("deleted model still found: %v", err)
	}
	// A channel read before the delete would drop the new unlinked id.
	if err := stale.Rename("late"); err != nil {
		t.Fatal(err)
	}
	if err := chans.Save(ctx, stale); !errors.Is(err, app.ErrConflict) {
		t.Fatalf("stale channel save: %v, want ErrConflict", err)
	}
}

// Unlinked ids and endpoints are stored with the channel; deleting the
// channel removes its unlinked ids.
func unlinkedRoundTrip(t *testing.T, db store.DB) {
	ctx := t.Context()
	chans := NewChannels(db)
	scope := domain.OwnerScope(owner())
	c := twoFormatChannel(t, scope, "p")
	ep := domain.Endpoints{domain.FormatAnthropic: {Mode: domain.EndpointFull, URL: "https://relay.test/{model}/messages?v=1"}}
	if err := c.SetEndpoints(ep); err != nil {
		t.Fatal(err)
	}
	if err := chans.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	for _, up := range []string{"vendor/x", "a"} {
		if err := c.AddUnlinked(domain.UnlinkedBinding{Upstream: up}); err != nil {
			t.Fatal(err)
		}
	}
	if err := chans.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := chans.Get(ctx, scope, c.ID())
	if err != nil {
		t.Fatal(err)
	}
	if want := []domain.UnlinkedBinding{{Upstream: "a"}, {Upstream: "vendor/x"}}; !slices.Equal(got.Unlinked(), want) {
		t.Fatalf("unlinked %v, want %v", got.Unlinked(), want)
	}
	if e := got.Endpoints(); len(e) != 1 || e[domain.FormatAnthropic] != ep[domain.FormatAnthropic] {
		t.Fatalf("endpoints %v", e)
	}
	list, err := chans.List(ctx, scope)
	if err != nil || len(list) != 1 || len(list[0].Unlinked()) != 2 {
		t.Fatalf("list %v %v", list, err)
	}
	got.Delete()
	if err := chans.Save(ctx, got); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)

		return q.QueryRow(`SELECT count(*) FROM model_unlinked WHERE channel_id = ?`, string(c.ID())).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("%d unlinked rows left, %v", n, err)
	}
}

// Old TestUnlinkedBindingThroughResetAndFormatCascade and
// TestUpdateProviderAnswersCascadedBindings at the store: narrowing a
// channel's formats narrows its linked and unlinked bindings in the same
// save, and a model read before it conflicts on save.
func formatCascade(t *testing.T, db store.DB) {
	ctx := t.Context()
	chans, cat := NewChannels(db), NewCatalog(db)
	scope := domain.OwnerScope(owner())
	c := twoFormatChannel(t, scope, "p")
	both := fset(t, domain.FormatOpenAI, domain.FormatAnthropic)
	if err := c.AddUnlinked(domain.UnlinkedBinding{Upstream: "loose-id", Formats: both}); err != nil {
		t.Fatal(err)
	}
	if err := chans.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	other := twoFormatChannel(t, scope, "q")
	if err := chans.Save(ctx, other); err != nil {
		t.Fatal(err)
	}
	m := newModel(t, scope, "default")
	for _, b := range []domain.ModelBinding{
		{Channel: c.ID(), Upstream: "a", Formats: fset(t, domain.FormatAnthropic)},
		{Channel: c.ID(), Upstream: "all"},
		{Channel: other.ID(), Upstream: "q", Formats: fset(t, domain.FormatAnthropic)},
	} {
		if err := m.Bind(b, scope); err != nil {
			t.Fatal(err)
		}
	}
	if err := cat.Save(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := c.SetFormats([]domain.Format{domain.FormatOpenAI}); err != nil {
		t.Fatal(err)
	}
	if err := chans.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	openai := fset(t, domain.FormatOpenAI)
	got, err := cat.Get(ctx, scope, m.ID())
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.ModelBinding{{Channel: c.ID(), Upstream: "a", Formats: openai}, {Channel: c.ID(), Upstream: "all"},
		{Channel: other.ID(), Upstream: "q", Formats: fset(t, domain.FormatAnthropic)}}
	if !slices.Equal(got.Bindings(), want) {
		t.Fatalf("bindings %v, want %v", got.Bindings(), want)
	}
	gc, err := chans.Get(ctx, scope, c.ID())
	if err != nil || !slices.Equal(gc.Unlinked(), []domain.UnlinkedBinding{{Upstream: "loose-id", Formats: openai}}) {
		t.Fatalf("unlinked %v %v", gc.Unlinked(), err)
	}
	m.Rename("stale")
	if err := cat.Save(ctx, m); !errors.Is(err, app.ErrConflict) {
		t.Fatalf("stale model save: %v, want ErrConflict", err)
	}

	// A model binding validated against a stale [openai, anthropic] channel
	// snapshot before the channel narrowed to [openai] (where narrowBindings
	// did not bump this model's version because it was not yet bound to c) is
	// still refused inside Catalog.Save's transaction.
	freshModel := newModel(t, scope, "unbound")
	if err := cat.Save(ctx, freshModel); err != nil {
		t.Fatal(err)
	}
	if err := freshModel.Bind(domain.ModelBinding{Channel: c.ID(), Upstream: "late", Formats: fset(t, domain.FormatAnthropic)},
		scope, domain.FormatOpenAI, domain.FormatAnthropic); err != nil {
		t.Fatal(err)
	}
	if err := cat.Save(ctx, freshModel); !errors.Is(err, domain.ErrBindingFormatsNotSubset) {
		t.Fatalf("concurrently narrowed channel save = %v, want ErrBindingFormatsNotSubset", err)
	}
}
