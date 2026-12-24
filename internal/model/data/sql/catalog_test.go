package sql

import (
	"errors"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestCatalog(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{
		{"BindingsInOrder", catalogBindings},
		{"ScopeIsolation", catalogScopes},
		{"VersionCAS", catalogCAS},
		{"Delete", catalogDelete},
		{"Description", catalogDescription},
	})
}

func catalogBindings(t *testing.T, db store.DB) {
	r := NewCatalog(db)
	scope := domain.OwnerScope(owner())
	m := newModel(t, scope, "gpt")
	if err := r.Save(t.Context(), m); err != nil {
		t.Fatalf("Save empty: %v", err)
	}
	for _, ch := range []domain.ChannelID{"ch_a", "ch_b", "ch_c"} {
		if err := m.Bind(domain.ModelBinding{Channel: ch, Upstream: "up-" + string(ch)}, scope); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Save(t.Context(), m); err != nil {
		t.Fatalf("Save bound: %v", err)
	}
	if err := m.Reorder([]domain.ChannelID{"ch_c", "ch_a", "ch_b"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Unbind("ch_a"); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), m); err != nil {
		t.Fatalf("Save reordered: %v", err)
	}
	got, err := r.Get(t.Context(), scope, m.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !reflect.DeepEqual(got.Snapshot(), m.Snapshot()) || got.Version() != 3 {
		t.Fatalf("Get\n got %+v\nwant %+v", got.Snapshot(), m.Snapshot())
	}
	want := []domain.ModelBinding{{Channel: "ch_c", Upstream: "up-ch_c"}, {Channel: "ch_b", Upstream: "up-ch_b"}}
	if !reflect.DeepEqual(got.Bindings(), want) {
		t.Fatalf("bindings %v, want %v", got.Bindings(), want)
	}
}

func catalogScopes(t *testing.T, db store.DB) {
	r := NewCatalog(db)
	alice := owner()
	own, sys := newModel(t, domain.OwnerScope(alice), "own"), newModel(t, domain.SystemScope(), "sys")
	for _, m := range []*domain.CatalogModel{own, sys} {
		if err := r.Save(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"exact owner", second(r.Get(t.Context(), domain.OwnerScope(alice), own.ID())), nil},
		{"exact system", second(r.Get(t.Context(), domain.SystemScope(), sys.ID())), nil},
		{"system on owner row", second(r.Get(t.Context(), domain.SystemScope(), own.ID())), app.ErrNotFound},
		{"other owner", second(r.Get(t.Context(), domain.OwnerScope(owner()), own.ID())), app.ErrNotFound},
		{"visible system", second(r.GetVisible(t.Context(), owner(), sys.ID())), nil},
		{"invisible other", second(r.GetVisible(t.Context(), owner(), own.ID())), app.ErrNotFound},
		{"missing", second(r.GetVisible(t.Context(), alice, "mdl_none")), app.ErrNotFound},
	}
	for _, tt := range tests {
		if !errors.Is(tt.err, tt.want) || (tt.want == nil) != (tt.err == nil) {
			t.Errorf("%s: err %v, want %v", tt.name, tt.err, tt.want)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func catalogCAS(t *testing.T, db store.DB) {
	r := NewCatalog(db)
	scope := domain.SystemScope()
	m := newModel(t, scope, "cas")
	if err := r.Save(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), newModelWithID(t, m.ID(), scope)); !errors.Is(err, app.ErrConflict) {
		t.Fatalf("duplicate insert: %v, want ErrConflict", err)
	}
	a, _ := r.Get(t.Context(), scope, m.ID())
	b, _ := r.Get(t.Context(), scope, m.ID())
	if err := a.Bind(domain.ModelBinding{Channel: "ch_a", Upstream: "u"}, scope); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if err := b.Bind(domain.ModelBinding{Channel: "ch_b", Upstream: "u"}, scope); err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), b); !errors.Is(err, app.ErrConflict) {
		t.Fatalf("stale save: %v, want ErrConflict", err)
	}
	got, _ := r.Get(t.Context(), scope, m.ID())
	if bs := got.Bindings(); len(bs) != 1 || bs[0].Channel != "ch_a" {
		t.Fatalf("a lost save changed bindings: %v", bs)
	}
}

func newModelWithID(t *testing.T, id domain.ModelID, scope domain.Scope) *domain.CatalogModel {
	t.Helper()
	m, err := domain.NewCatalogModel(id, scope, "dup", caps())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The description is stored on create and on update.
func catalogDescription(t *testing.T, db store.DB) {
	r := NewCatalog(db)
	scope := domain.OwnerScope(owner())
	m := newModel(t, scope, "gpt")
	m.SetDescription("Advanced reasoning model")
	for _, want := range []string{"Advanced reasoning model", "edited"} {
		if err := r.Save(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		got, err := r.Get(t.Context(), scope, m.ID())
		if err != nil || got.Description() != want {
			t.Fatalf("description %q %v, want %q", got.Description(), err, want)
		}
		m = got
		m.SetDescription("edited")
	}
}
