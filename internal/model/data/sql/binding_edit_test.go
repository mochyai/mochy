package sql

import (
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestBindingEdit(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{{"RenameAndRelink", renameAndRelink}, {"Race", bindingEditRace}})
}

func renameAndRelink(t *testing.T, db store.DB) {
	ctx := t.Context()
	scope := domain.OwnerScope(owner())
	channels, models, settings := NewChannels(db), NewCatalog(db), app.NewSettings(NewSettings(db))
	ch := twoFormatChannel(t, scope, "my channel")
	if err := ch.AddUnlinked(domain.UnlinkedBinding{Upstream: "taken"}); err != nil {
		t.Fatal(err)
	}
	if err := channels.Save(ctx, ch); err != nil {
		t.Fatal(err)
	}
	m, n := newModel(t, scope, "first"), newModel(t, scope, "second")
	for _, up := range []string{"old", "other"} {
		if err := m.Bind(domain.ModelBinding{Channel: ch.ID(), Upstream: up}, scope); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.Bind(domain.ModelBinding{Channel: ch.ID(), Upstream: "busy"}, scope); err != nil {
		t.Fatal(err)
	}
	ref := func(up string) domain.BindingRef { return domain.BindingRef{Channel: ch.ID(), Upstream: up} }
	m.SetPriority(domain.Priority{Enabled: true, Order: []domain.BindingRef{ref("vendor/new"), ref("other"), ref("old")}})
	for _, model := range []*domain.CatalogModel{m, n} {
		if err := models.Save(ctx, model); err != nil {
			t.Fatal(err)
		}
	}
	side := func(id domain.ModelID, version int, up string) app.BindingSide {
		return app.BindingSide{Model: id, Version: version, Upstream: up}
	}
	format := fset(t, domain.FormatAnthropic)
	edit := func(a, b app.BindingSide) error {
		return settings.ReplaceBinding(ctx, scope.Owner(), app.BindingEdit{Channel: ch.ID(), From: a, To: b, Formats: format})
	}
	from, to := side(m.ID(), 1, "old"), side(m.ID(), 1, "vendor/new")
	for _, up := range []string{"taken", "other", "busy"} {
		if err := edit(from, side(m.ID(), 1, up)); !errors.Is(err, domain.ErrDuplicateBinding) {
			t.Fatalf("%q: %v", up, err)
		}
	}
	if err := edit(from, side(n.ID(), 9, "unused")); !errors.Is(err, app.ErrConflict) {
		t.Fatalf("stale target: %v", err)
	}
	if err := edit(side(m.ID(), 1, "missing"), to); !errors.Is(err, domain.ErrBindingNotFound) {
		t.Fatalf("missing source: %v", err)
	}
	read := func(id domain.ModelID) *domain.CatalogModel {
		t.Helper()
		v, err := models.Get(ctx, scope, id)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := read(m.ID()); v.Version() != 1 || !slices.Equal(v.Bindings(), m.Bindings()) || !slices.Equal(v.Priority().Order, m.Priority().Order) {
		t.Fatalf("failed edits leaked: %+v", v)
	}
	if err := edit(from, to); err != nil {
		t.Fatal(err)
	}
	v := read(m.ID())
	if v.Version() != 2 || !v.Priority().Enabled || !slices.Equal(v.Priority().Order, []domain.BindingRef{ref("other"), ref("vendor/new")}) ||
		!slices.Equal(v.Bindings(), []domain.ModelBinding{{Channel: ch.ID(), Upstream: "vendor/new", Formats: format}, {Channel: ch.ID(), Upstream: "other"}}) || v.TryOrder(nil)[0].Upstream != "other" {
		t.Fatalf("rename changed order or format: %+v", v)
	}
	if err := edit(side(m.ID(), 2, "vendor/new"), side(n.ID(), 1, "relinked")); err != nil {
		t.Fatal(err)
	}
	if err := edit(side(n.ID(), 2, "relinked"), side("", 1, "relinked")); err != nil {
		t.Fatal(err)
	}
	if err := edit(side("", 2, "relinked"), side("", 2, "unlinked/new")); err != nil {
		t.Fatal(err)
	}
	c, err := channels.Get(ctx, scope, ch.ID())
	if err != nil || c.Version() != 3 || !slices.Equal(c.Unlinked(), []domain.UnlinkedBinding{{Upstream: "taken"}, {Upstream: "unlinked/new", Formats: format}}) {
		t.Fatalf("unlinked: %+v %v", c, err)
	}
	if err := edit(side("", 3, "unlinked/new"), side(m.ID(), 3, "linked")); err != nil {
		t.Fatal(err)
	}
	c, err = channels.Get(ctx, scope, ch.ID())
	if err != nil || c.Version() != 4 || len(c.Unlinked()) != 1 || read(m.ID()).Bindings()[1].Upstream != "linked" || len(read(n.ID()).Bindings()) != 1 {
		t.Fatalf("link: %+v %v", c, err)
	}
}

func bindingEditRace(t *testing.T, db store.DB) {
	ctx := t.Context()
	scope := domain.OwnerScope(owner())
	ch := twoFormatChannel(t, scope, "race")
	if err := NewChannels(db).Save(ctx, ch); err != nil {
		t.Fatal(err)
	}
	models := NewCatalog(db)
	settings := app.NewSettings(NewSettings(db))
	var edits []app.BindingEdit
	for _, up := range []string{"one", "two"} {
		m := newModel(t, scope, up)
		if err := m.Bind(domain.ModelBinding{Channel: ch.ID(), Upstream: up}, scope); err != nil {
			t.Fatal(err)
		}
		if err := models.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
		edits = append(edits, app.BindingEdit{Channel: ch.ID(), From: app.BindingSide{Model: m.ID(), Version: 1, Upstream: up}, To: app.BindingSide{Model: m.ID(), Version: 1, Upstream: "same"}})
	}
	result := make(chan error, 2)
	start := make(chan struct{})
	for _, edit := range edits {
		go func() { <-start; result <- settings.ReplaceBinding(ctx, scope.Owner(), edit) }()
	}
	close(start)
	a, b := <-result, <-result
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, domain.ErrDuplicateBinding) {
		t.Fatalf("expected one winner, got %v and %v", a, b)
	}
}
