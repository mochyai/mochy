package app_test

import (
	"errors"
	"slices"
	"testing"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

func noDefaults() deployCfg { return deployCfg{} }

func createChannel(t *testing.T, e *compatEnv, o kernel.OwnerID, key string, loc domain.Location) app.ChannelView {
	t.Helper()
	v, err := e.channels.Create(t.Context(), app.CreateChannelInput{Scope: domain.OwnerScope(o), Name: "ch " + key,
		BaseURL: "https://" + key + ".example", Format: domain.FormatOpenAI, Location: loc, ClientKey: key,
		Key: app.Key{Plain: kernel.NewSecret("sk-" + key + "-9999")}})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

var server = domain.Location{Kind: egressdomain.LocationServer}

func bind(t *testing.T, e *compatEnv, o kernel.OwnerID, m app.ModelView, ch domain.ChannelID, up string) app.ModelView {
	t.Helper()
	v, err := e.catalog.BindUpstream(t.Context(), domain.OwnerScope(o), m.ID, m.Version,
		domain.ModelBinding{Channel: ch, Upstream: up})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// code:model#74 and model row 69: key and name required, a duplicate key
// conflicts, context_window absent keeps, 0 clears, -1 is invalid.
func TestCatalogCreateAndUpdate(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		for _, in := range []app.CreateModelInput{{Scope: scope, Name: "n"}, {Scope: scope, Key: "k"},
			{Scope: scope, Key: "k", Name: "n", ContextWindow: -1}} {
			if _, err := e.catalog.CreateModel(ctx, in); !errors.Is(err, app.ErrInvalid) {
				t.Fatalf("CreateModel(%+v) = %v, want ErrInvalid", in, err)
			}
		}
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "openai/gpt-4", Name: "GPT",
			ContextWindow: 8192})
		if err != nil || m.Key != "openai/gpt-4" || m.ContextWindow != 8192 {
			t.Fatalf("create = %+v %v", m, err)
		}
		if _, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "openai/gpt-4", Name: "x"}); !errors.Is(err, app.ErrConflict) {
			t.Fatalf("duplicate key: %v", err)
		}
		other := newOwner()
		if _, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: domain.OwnerScope(other),
			Key: "openai/gpt-4", Name: "x"}); err != nil {
			t.Fatalf("same key for another owner: %v", err)
		}
		name, zero, neg := "GPT-4", 0, -1
		m, err = e.catalog.UpdateModel(ctx, app.UpdateModelInput{Scope: scope, ID: m.ID, Version: m.Version, Name: &name})
		if err != nil || m.ContextWindow != 8192 || m.Name != "GPT-4" {
			t.Fatalf("absent window: %+v %v", m, err)
		}
		m, err = e.catalog.UpdateModel(ctx, app.UpdateModelInput{Scope: scope, ID: m.ID, Version: m.Version, ContextWindow: &zero})
		if err != nil || m.ContextWindow != 0 {
			t.Fatalf("window 0: %+v %v", m, err)
		}
		if _, err := e.catalog.UpdateModel(ctx, app.UpdateModelInput{Scope: scope, ID: m.ID, Version: m.Version,
			ContextWindow: &neg}); !errors.Is(err, app.ErrInvalid) || !errors.Is(err, domain.ErrInvalidWindow) {
			t.Fatalf("window -1: %v", err)
		}
		got, err := e.settings.ModelByKey(ctx, o, "openai/gpt-4")
		if err != nil || got.ContextWindow != 0 || got.Name != "GPT-4" {
			t.Fatalf("stored = %+v %v", got, err)
		}
	})
}

// Reorder must list exactly the owner's models; a missing or extra id is
// ErrInvalid and changes nothing.
func TestCatalogReorder(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		for _, k := range []string{"a", "b", "c"} {
			if _, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: domain.OwnerScope(o), Key: k, Name: k}); err != nil {
				t.Fatal(err)
			}
		}
		if got := listKeys(t, e, o); !slices.Equal(got, []string{"a", "b", "c"}) {
			t.Fatalf("creation order = %v", got)
		}
		for _, bad := range [][]string{{"c", "a"}, {"c", "a", "b", "d"}, {"c", "a", "a"}} {
			if err := e.settings.ReorderModels(ctx, o, bad); !errors.Is(err, app.ErrInvalid) {
				t.Fatalf("ReorderModels(%v) = %v", bad, err)
			}
		}
		if err := e.settings.ReorderModels(ctx, o, []string{"c", "a", "b"}); err != nil {
			t.Fatal(err)
		}
		if got := listKeys(t, e, o); !slices.Equal(got, []string{"c", "a", "b"}) {
			t.Fatalf("after reorder = %v", got)
		}
		if _, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: domain.OwnerScope(o), Key: "d", Name: "d"}); err != nil {
			t.Fatal(err)
		}
		if got := listKeys(t, e, o); !slices.Equal(got, []string{"c", "a", "b", "d"}) {
			t.Fatalf("new model goes last: %v", got)
		}
	})
}

// Model row 64 over the store: two upstream ids of one channel are both
// kept; deleting A keeps B. Deleting the channel removes its bindings.
func TestTwoUpstreamsStored(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		ch := createChannel(t, e, o, "prov-1", server)
		m, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "gpt-4", Name: "GPT"})
		if err != nil {
			t.Fatal(err)
		}
		m = bind(t, e, o, m, ch.ID, "api-a")
		m = bind(t, e, o, m, ch.ID, "api-b")
		got, _ := e.settings.ModelByKey(ctx, o, "gpt-4")
		if len(got.Bindings) != 2 {
			t.Fatalf("bindings = %+v", got.Bindings)
		}
		m, err = e.catalog.UnbindUpstream(ctx, scope, m.ID, m.Version, domain.BindingRef{Channel: ch.ID, Upstream: "api-a"})
		if err != nil {
			t.Fatal(err)
		}
		got, _ = e.settings.ModelByKey(ctx, o, "gpt-4")
		if len(got.Bindings) != 1 || got.Bindings[0].Upstream != "api-b" {
			t.Fatalf("after deleting A = %+v", got.Bindings)
		}
		if err := e.channels.Delete(ctx, scope, ch.ID, ch.Version); err != nil {
			t.Fatal(err)
		}
		if got, _ = e.settings.ModelByKey(ctx, o, "gpt-4"); len(got.Bindings) != 0 {
			t.Fatalf("channel delete kept bindings %+v", got.Bindings)
		}
	})
}

// Model row 72: with the model's priority enabled, the second binding of
// one channel listed first is the first candidate.
func TestPriorityOverride(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		ch := createChannel(t, e, o, "prov-1", server)
		m, _ := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "gpt-4", Name: "GPT"})
		m = bind(t, e, o, m, ch.ID, "api-1")
		m = bind(t, e, o, m, ch.ID, "api-2")
		first := func() string {
			p, err := e.router.Preview(ctx, o, m.ID, "", "")
			if err != nil {
				t.Fatal(err)
			}
			return p.Candidates[0].Upstream
		}
		if got := first(); got != "api-1" {
			t.Fatalf("without override first = %s", got)
		}
		prio := domain.Priority{Enabled: true, Order: []domain.BindingRef{{Channel: ch.ID, Upstream: "api-2"}}}
		var err error
		if m, err = e.catalog.UpdateModel(ctx, app.UpdateModelInput{Scope: scope, ID: m.ID, Version: m.Version,
			Priority: &prio}); err != nil {
			t.Fatal(err)
		}
		if got := first(); got != "api-2" {
			t.Fatalf("with override first = %s", got)
		}
	})
}

// Old capability.go: undeclared input modalities accept image; declared
// [text] rejects it. The run reads the rule off the input modalities
// Capabilities reports, so a stored model must report them as declared.
func TestImageModality(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		undeclared, _ := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "u", Name: "u"})
		caps := undeclared.Caps
		caps.Modalities.In = []domain.Modality{domain.ModalityText}
		textOnly, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "t", Name: "t", Caps: caps})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			id   domain.ModelID
			want bool
		}{{undeclared.ID, true}, {textOnly.ID, false}} {
			got, err := e.catalog.Capabilities(ctx, o, c.id)
			in := domain.Capabilities{Modalities: domain.Modalities{In: got.In}}
			if err != nil || in.AcceptsImage() != c.want {
				t.Fatalf("Capabilities(%s).In = %v %v, want accepts image %v", c.id, got.In, err, c.want)
			}
		}
	})
}
