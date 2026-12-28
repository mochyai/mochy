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
	"internal/tools/app/apptest/fake.go": `package apptest

type Fake struct{}

func (Fake) Rank(string) (string, error) { return "", nil }
`,
	// Generic type instantiated with string implements conversation/app.Ranker
	// (upward) and a generic interface in conversation/app.
	"internal/conversation/app/generic.go": `package app

type GenericPort[T any] interface{ Emit(v T) error }

// Hook is an unregistered upward callback; RegHook is registered.
type Hook func(string) error
type RegHook func(string) error
`,
	"internal/run/app/generic.go": `package app

import conv "example.com/m/internal/conversation/app"

type GenericRanker[T any] struct{}

func (*GenericRanker[T]) Rank(string) (string, error) { return "", nil }
func (*GenericRanker[T]) Emit(T) error                { return nil }

// FactoryBox is never instantiated directly in an expression ident; it is only
// returned via a generic factory call MakeBox[bool]().
type FactoryBox[T any] struct{}

func (*FactoryBox[T]) Rank(string) (string, error) { return "", nil }
func MakeBox[T any]() *FactoryBox[T]               { return &FactoryBox[T]{} }

var _ = (*GenericRanker[string])(nil)
var _ conv.GenericPort[int] = (*GenericRanker[int])(nil)
var _ = MakeBox[bool]()

func OnEvent(string) error { return nil }
func MakeHook() conv.Hook  { return OnEvent }
func MakeReg() conv.RegHook { return OnEvent }

func RegisterLocal() {
	cb := func(string) error { return nil }
	_ = []conv.Hook{cb}
}

func ForwardParam(h conv.Hook) {
	_ = []conv.Hook{h}
}
`,
	"internal/host/wire/callbacks.go": `package wire

import (
	conv "example.com/m/internal/conversation/app"
	runapp "example.com/m/internal/run/app"
)

func wireHooks() ([]conv.Hook, []conv.RegHook) {
	return []conv.Hook{runapp.OnEvent, runapp.MakeHook()}, []conv.RegHook{runapp.MakeReg()}
}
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
	cbPoints := map[string]string{"conversation/app.RegHook": "fixture", "conversation/app.GoneHook": "fixture"}
	cbs, cbSeen := upwardCallbacks(ty.callbacks, cbPoints)
	cases := []struct {
		rule      string
		got, want []string
	}{
		{"upward", up, []string{
			"upward: run/app.GenericRanker[int] (L7) implements conversation/app.GenericPort[int] (L3)",
			"upward: run/app.FactoryBox[bool] (L7) implements conversation/app.Ranker (L3)",
			"upward: run/app.GenericRanker[int] (L7) implements conversation/app.Ranker (L3)",
			"upward: run/app.GenericRanker[string] (L7) implements conversation/app.Ranker (L3)",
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
		{"callbacks", cbs, []string{
			"upward callback: run/app (L7) wired into conversation/app.Hook (L3)",
			"upward callback: run/app (L7) wired into conversation/app.Hook (L3)",
			"upward callback: run/app (L7) wired into conversation/app.Hook (L3)",
			"upward callback: run/app (L7) wired into conversation/app.Hook (L3)",
		}},
	}
	for _, c := range cases {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s = %q, want %q", c.rule, c.got, c.want)
		}
	}
	if !seen["conversation/app.Listener"] || seen["conversation/app.Gone"] {
		t.Errorf("seen = %v, want the registered Listener and not the stale Gone", seen)
	}
	if !cbSeen["conversation/app.RegHook"] || cbSeen["conversation/app.GoneHook"] {
		t.Errorf("cbSeen = %v, want the registered RegHook and not the stale GoneHook", cbSeen)
	}
}

// TestTypedRulesCrossOS verifies that build-tagged violations (e.g. Windows-only
// adapters and OS-specific data-only ports) are caught regardless of host OS,
// and that a non-data implementation on Linux cannot mask a data-only port on
// Windows because each OS is evaluated in its own type universe.
func TestTypedRulesCrossOS(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/cross\n\ngo 1.26.0\n",
		"internal/conversation/app/ports.go": `package app
type Closer interface{ CloseIt() error }
`,
		"internal/host/wire/win_windows.go": `//go:build windows

package wire

type winAdapter struct{}

func (winAdapter) CloseIt() error { return nil }
`,
		"internal/host/wire/unix_linux.go": `//go:build !windows

package wire

var ok = 1
`,
		"internal/run/app/port.go": `package app
type Repo interface{ Save() error }
`,
		"internal/work/data/store.go": `package data
type Store struct{}
func (Store) Save() error { return nil }
`,
		"internal/work/app/svc_linux.go": `//go:build linux

package app
type Svc struct{}
func (Svc) Save() error { return nil }
`,
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := checkTypedAcrossOS(dir, []string{"linux", "windows"}, map[string]string{}, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	wantAdapters := []string{"adapter: host/wire.winAdapter implements conversation/app.Closer [windows]"}
	if !slices.Equal(sum.adapters, wantAdapters) {
		t.Errorf("adapters = %q, want %q", sum.adapters, wantAdapters)
	}
	wantDataOnly := []string{"data-only: run/app.Repo is implemented outside its context only by work/data.Store [windows]"}
	if !slices.Equal(sum.dataOnly, wantDataOnly) {
		t.Errorf("dataOnly = %q, want %q", sum.dataOnly, wantDataOnly)
	}
}

func TestExecenvGuardRules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/ex\n\ngo 1.26.0\n",
		"internal/execenv/seam.go": `package execenv

type World interface{ ID() string }
type FS interface{ Read() error }
type Searcher interface{ Grep() error }
type Terminal interface{ Close() error }
`,
		"internal/environment/app/wrap.go": `package app

import "example.com/ex/internal/execenv"

type concreteWorld struct{}

func (*concreteWorld) ID() string { return "ok" }

type otherIface interface{ Extra() }

// Allowed: concrete unwrap and named execenv struct fields.
type goodWrap struct {
	fs execenv.FS
}

func allowedConcrete(w execenv.World) *concreteWorld {
	cw, _ := w.(*concreteWorld)
	return cw
}

// Forbidden: anonymous embedding of execenv interfaces, aliases, or composed interfaces.
type fsAlias = execenv.FS

type composedSearcher interface {
	execenv.Searcher
}

type badEmbedFS struct {
	execenv.FS
}

type badEmbedWorld struct {
	execenv.World
}

type badEmbedAlias struct {
	fsAlias
}

type badEmbedComposed struct {
	composedSearcher
}

// Forbidden: runtime assertions to execenv interfaces (including aliases/composed)
// or from execenv interfaces to any interface.
func badAsserts(x any, w execenv.World, f execenv.FS) {
	_, _ = x.(execenv.Searcher)
	_, _ = f.(execenv.Searcher)
	_, _ = w.(otherIface)
	_, _ = x.(fsAlias)
	_, _ = x.(composedSearcher)
	switch v := f.(type) {
	case execenv.Searcher:
		_ = v
	case otherIface:
		_ = v
	}
}
`,
	}
	for name, body := range files {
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
	want := []string{
		"execenv assertion: environment/app/wrap.go:47 asserts to execenv.Searcher",
		"execenv assertion: environment/app/wrap.go:48 asserts to execenv.Searcher",
		"execenv assertion: environment/app/wrap.go:49 asserts execenv.World to interface app.otherIface",
		"execenv assertion: environment/app/wrap.go:50 asserts to execenv.FS",
		"execenv assertion: environment/app/wrap.go:51 asserts to execenv.Searcher",
		"execenv assertion: environment/app/wrap.go:53 asserts to execenv.Searcher",
		"execenv assertion: environment/app/wrap.go:55 asserts execenv.FS to interface app.otherIface",
		"execenv embedding: environment/app/wrap.go:29 anonymously embeds execenv.FS",
		"execenv embedding: environment/app/wrap.go:33 anonymously embeds execenv.World",
		"execenv embedding: environment/app/wrap.go:37 anonymously embeds execenv.FS",
		"execenv embedding: environment/app/wrap.go:41 anonymously embeds execenv.Searcher",
	}
	if !slices.Equal(ty.execenvViolations, want) {
		t.Fatalf("execenvViolations = %q,\nwant %q", ty.execenvViolations, want)
	}
}
