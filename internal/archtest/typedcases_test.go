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
	// An unexported adapter in the composition root.
	"internal/host/wire/wire.go": `package wire

type remover struct{}

func (remover) Do(string) error { return nil }
`,
	// An L0 seam package (identity root) implemented by a higher context's
	// data layer is an L0 seam, not a data-only port or upward violation.
	"internal/identity/states.go": `package identity

type States interface{ Take(string) error }
`,
	"internal/work/data/states.go": `package data

type States struct{}

func (States) Take(string) error { return nil }
`,
	// An L0 structured context's app port (identity/app) may be satisfied by
	// a foundational L0 package (store/app), but NOT by a structured L0 peer
	// (egress/app), a higher context (files/app), or exclusively another unit's
	// data layer (egress/data).
	"internal/identity/app/ports.go": `package app

type Feed interface{ Sub(string) error }
type PeerPort interface{ Ping(string) error }
type HigherPort interface{ SaveAvatar(string) error }
type DataOnlyPort interface{ Lookup(string) error }
`,
	"internal/store/app/feed.go": `package app

type Feed struct{}

func (Feed) Sub(string) error { return nil }
`,
	"internal/egress/app/peer.go": `package app

type Peer struct{}

func (Peer) Ping(string) error { return nil }
`,
	"internal/egress/data/lookup.go": `package data

type Lookup struct{}

func (Lookup) Lookup(string) error { return nil }
`,
	"internal/files/app/avatars.go": `package app

type Avatars struct{}

func (Avatars) SaveAvatar(string) error { return nil }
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
		{"upward", up, []string{
			"upward: run/app.ranker (L7) implements conversation/app.Ranker (L3)",
			"upward: egress/data.Lookup (L0) implements identity/app.DataOnlyPort (L0)",
			"upward: files/app.Avatars (L2) implements identity/app.HigherPort (L0)",
			"upward: egress/app.Peer (L0) implements identity/app.PeerPort (L0)",
		}},
		{"data-only", dataOnly(is), []string{
			"data-only: identity/app.DataOnlyPort is implemented outside its context only by egress/data.Lookup",
			"data-only: run/app.Work is implemented outside its context only by work/data.Store",
		}},
		{"adapter", adapters(is), []string{"adapter: host/wire.remover implements conversation/app.Deleter"}},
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
