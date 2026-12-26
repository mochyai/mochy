// Package data implements the work port Items on the store seam and the
// migrations. Other contexts reach Items' in-Tx commands through
// work/app.Queue. Its SQL is written once; engine differences go through
// query.Pick.
package data

import (
	"context"
	"embed"
	"io/fs"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the work tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "work", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// Options wire the kinds and hooks the host registers.
type Options struct {
	Kinds app.KindLookup
	// Hooks run on the ends work makes itself (AttemptEnded.ByWork), and on
	// every end of a kind without an Own entry.
	Hooks []app.AttemptEndHook
	// Own is a kind's own attempt end: it replaces Hooks on the ends the
	// kind's handler returned, so that owner's reactions are its own
	// composition rather than work's hook chain.
	Own      map[domain.KindName]app.AttemptEndHook
	Terminal map[domain.KindName]app.TerminalHook
}

// Store implements app.Items.
type Store struct {
	db     store.DB
	opts   Options
	hookMu sync.Mutex
	sealed atomic.Bool
}

var _ app.Items = (*Store)(nil)

// New returns the work store on db. Hook slices and maps in opts are cloned
// defensively so callers cannot mutate store internals after construction;
// startup callers may register additional hooks via Register* before Seal.
func New(db store.DB, opts Options) *Store {
	cloned := Options{
		Kinds:    opts.Kinds,
		Hooks:    slices.Clone(opts.Hooks),
		Own:      make(map[domain.KindName]app.AttemptEndHook, len(opts.Own)),
		Terminal: make(map[domain.KindName]app.TerminalHook, len(opts.Terminal)),
	}
	maps.Copy(cloned.Own, opts.Own)
	maps.Copy(cloned.Terminal, opts.Terminal)
	return &Store{db: db, opts: cloned}
}

// Seal marks startup hook registration complete so subsequent Register* calls
// fail fast. It is idempotent and safe for concurrent calls.
func (s *Store) Seal() {
	if s.sealed.Load() {
		return
	}
	s.hookMu.Lock()
	s.sealed.Store(true)
	s.hookMu.Unlock()
}

func (s *Store) ensureSealed() {
	if s.sealed.Load() {
		return
	}
	s.Seal()
}

// RegisterAttemptEnd appends attempt-end hooks during startup before the store
// is sealed. It panics on a nil hook or if called after Seal.
func (s *Store) RegisterAttemptEnd(hooks ...app.AttemptEndHook) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	if s.sealed.Load() {
		panic("work/data: RegisterAttemptEnd called after store sealed")
	}
	for i, h := range hooks {
		if h == nil {
			panic("work/data: nil AttemptEndHook at index " + itoa(i))
		}
	}
	s.opts.Hooks = append(s.opts.Hooks, hooks...)
}

// RegisterOwnAttemptEnd registers a kind's own attempt-end hook during startup
// before the store is sealed. It panics on empty kind, nil hook, duplicate
// kind, or if called after Seal.
func (s *Store) RegisterOwnAttemptEnd(kind domain.KindName, hook app.AttemptEndHook) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	if s.sealed.Load() {
		panic("work/data: RegisterOwnAttemptEnd called after store sealed")
	}
	if kind == "" {
		panic("work/data: RegisterOwnAttemptEnd called with empty kind")
	}
	if hook == nil {
		panic("work/data: RegisterOwnAttemptEnd called with nil hook for " + string(kind))
	}
	if _, dup := s.opts.Own[kind]; dup {
		panic("work/data: duplicate Own AttemptEndHook for " + string(kind))
	}
	s.opts.Own[kind] = hook
}

// RegisterTerminal registers a kind's terminal hook during startup before the
// store is sealed. It panics on empty kind, nil hook, duplicate kind, or if
// called after Seal.
func (s *Store) RegisterTerminal(kind domain.KindName, hook app.TerminalHook) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	if s.sealed.Load() {
		panic("work/data: RegisterTerminal called after store sealed")
	}
	if kind == "" {
		panic("work/data: RegisterTerminal called with empty kind")
	}
	if hook == nil {
		panic("work/data: RegisterTerminal called with nil hook for " + string(kind))
	}
	if _, dup := s.opts.Terminal[kind]; dup {
		panic("work/data: duplicate TerminalHook for " + string(kind))
	}
	s.opts.Terminal[kind] = hook
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// attemptTable is the attempt log.
const attemptTable = "work_attempts"

func (s *Store) inTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error) error {
	return s.db.InTx(ctx, fn)
}

func (s *Store) read(ctx context.Context, fn func(h store.Snapshot) error) error {
	return s.db.Read(ctx, func(_ context.Context, h store.Snapshot) error { return fn(h) })
}

// forUpdate locks the selected item rows on PG; SQLite has one writer.
func (s *Store) forUpdate() string { return query.Pick(s.db.Engine(), " FOR UPDATE", "") }

// inJSON is a subquery of the strings in the next argument, a JSON array.
func (s *Store) inJSON() string {
	return query.Pick(s.db.Engine(),
		"(SELECT jsonb_array_elements_text(CAST(? AS jsonb)))",
		"(SELECT value FROM json_each(?))")
}
