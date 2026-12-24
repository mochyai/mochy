package archtest

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// typedFixture is a module whose packages sit where the layer table puts
// them, each holding one case of the typed rules.
var typedFixture = map[string]string{
	"go.mod": "module example.com/m\n\ngo 1.25\n",
	// conversation (L3) declares; run (L7) implements upward.
	"internal/conversation/app/ports.go": `package app

type Ranker interface{ Rank(tree string) (string, error) }

// Listener is a registration point in the fixture's list.
type Listener interface{ Heard(n int) }

// Deleter is implemented by the composition root below.
type Deleter interface{ Do(id string) error }

// Sized has the same method name and arity as run's sized, other types.
type Sized interface{ Size(n int) int }
`,
	// An unexported type with a pointer receiver still implements.
	"internal/run/app/impl.go": `package app

type ranker struct{}

func (*ranker) Rank(string) (string, error) { return "", nil }

type listener struct{}

func (listener) Heard(int) {}

type sized struct{}

func (sized) Size(n string) int { return 0 }

// Work is a port only work's data Store fills.
type Work interface{ Enqueue(kind string) error }

// Inbox is filled by inbox's data Store and by its app service.
type Inbox interface{ Pending() int }
`,
	"internal/work/data/store.go": `package data

type Store struct{}

func (*Store) Enqueue(string) error { return nil }
`,
	"internal/inbox/data/store.go": `package data

type Store struct{}

func (Store) Pending() int { return 0 }
`,
	"internal/inbox/app/service.go": `package app

type Service struct{}

func (Service) Pending() int { return 0 }
`,
	// An unexported adapter in the composition root; rows answers a port
	// compat declares from conversation's data layer, calls from its app.
	"internal/host/wire/wire.go": `package wire

import (
	"example.com/m/internal/conversation/app"
	"example.com/m/internal/conversation/data"
)

type remover struct{}

func (remover) Do(string) error { return nil }

type rows struct{ conv *data.Store }

func (rows) Rows(string) int { return 0 }

type calls struct{ svc app.Service }

func (calls) Calls(string) int { return 0 }
`,
	"internal/host/compat/kit/kit.go": `package kit

type Rows interface{ Rows(branch string) int }

type Calls interface{ Calls(branch string) int }
`,
	"internal/conversation/data/store.go": `package data

type Store struct{}
`,
	"internal/conversation/app/service.go": `package app

type Service struct{}
`,
	// The identity definition package declares a seam only its data layer
	// implements: an L0 seam, not a data-only port.
	"internal/identity/states.go": `package identity

type States interface{ Take(string) error }
`,
	"internal/identity/data/states.go": `package data

type States struct{}

func (States) Take(string) error { return nil }
`,
	// A test-only package implements without counting.
	"internal/conversation/app/apptest/fake.go": `package apptest

type Fake struct{}

func (Fake) Rank(string) (string, error) { return "", nil }
`,
}

func TestTypedRules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, body := range typedFixture {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ty, err := loadTyped(dir)
	if err != nil {
		t.Fatal(err)
	}
	is := impls(ty)
	points := map[string]string{"conversation/app.Listener": "fixture", "conversation/app.Gone": "fixture"}
	up, seen := upward(is, points)
	cases := []struct {
		rule      string
		got, want []string
	}{
		{"upward", up, []string{"upward: run/app.ranker (L7) implements conversation/app.Ranker (L3)"}},
		{"data-only", dataOnly(is), []string{"data-only: run/app.Work is implemented outside its context only by work/data.Store"}},
		{"adapter", adapters(is), []string{"adapter: host/wire.remover implements conversation/app.Deleter",
			"adapter: host/wire.rows implements host/compat/kit.Rows over conversation/data"}},
	}
	for _, c := range cases {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s = %q, want %q", c.rule, c.got, c.want)
		}
	}
	if !seen["conversation/app.Listener"] || seen["conversation/app.Gone"] {
		t.Errorf("seen = %v, want the registered Listener and not the stale Gone", seen)
	}
}
