// Package data stores files objects and space entries on the store seam.
// Its SQL is written once and runs unchanged on both engines.
package data

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the files tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "files", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// HintTopic is the pref hint topic published when an owner's file space
// namespace (entries or folders) changes.
const HintTopic = "space"

// Bind returns files' rows bound to s (a store.Tx or read-only store.Snapshot);
// it is app.Binder's Rows.
func Bind(s store.Snapshot) app.Store { return txStore{q: s} }

// Binder returns an app.Binder Rows function over db whose write methods
// publish HintTopic on commit when file space entries or folders change.
func Binder(db store.DB) func(store.Snapshot) app.Store {
	if db == nil {
		return Bind
	}
	hints := db.Hints()
	if hints == nil {
		return Bind
	}
	return func(s store.Snapshot) app.Store { return txStore{q: s, hints: hints} }
}

type txStore struct {
	q     store.Snapshot
	hints store.Hints
}

var _ app.Store = txStore{}

const maxHintPaths = 32

func upsertScope(dir domain.Path) string {
	if dir.IsRoot() {
		return "."
	}
	return dir.String()
}

// deleteEntryScope marks a single-entry deletion or move-out in dir. The "/."
// suffix is rejected by domain.ParsePath, so it can never collide with a real
// directory name; it tells clients that dir and its ancestors (whose implicit
// folder may have emptied) are affected, without invalidating descendants.
func deleteEntryScope(dir domain.Path) string {
	if dir.IsRoot() {
		return "."
	}
	return dir.String() + "/."
}

func subtreeScope(dir domain.Path) string {
	if dir.IsRoot() {
		return "."
	}
	return dir.String() + "/"
}

func coveredBySubtree(subtrees map[string]struct{}, dir string, strictAncestor bool) bool {
	if !strictAncestor {
		if _, ok := subtrees[dir]; ok {
			return true
		}
	}
	for {
		i := strings.LastIndexByte(dir, '/')
		if i < 0 {
			return false
		}
		dir = dir[:i]
		if _, ok := subtrees[dir]; ok {
			return true
		}
	}
}

func normalizeScopes(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	subtrees := make(map[string]struct{}, len(raw))
	entryDeletes := make(map[string]struct{}, len(raw))
	for _, s := range raw {
		switch {
		case strings.HasSuffix(s, "/"):
			subtrees[strings.TrimSuffix(s, "/")] = struct{}{}
		case strings.HasSuffix(s, "/."):
			entryDeletes[strings.TrimSuffix(s, "/.")] = struct{}{}
		}
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if s == "" {
			continue
		}
		if base, isSubtree := strings.CutSuffix(s, "/"); isSubtree {
			if coveredBySubtree(subtrees, base, true) {
				continue
			}
		} else if base, isDelete := strings.CutSuffix(s, "/."); isDelete {
			if coveredBySubtree(subtrees, base, false) {
				continue
			}
		} else {
			if coveredBySubtree(subtrees, s, false) {
				continue
			}
			if _, covered := entryDeletes[s]; covered {
				continue
			}
		}
		out = append(out, s)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 || len(out) > maxHintPaths {
		return nil
	}
	return out
}

func (s txStore) emitSpaceChanged(owner kernel.OwnerID, scopes ...string) error {
	if s.hints == nil {
		return nil
	}
	tx, ok := s.q.(store.Tx)
	if !ok {
		return nil
	}
	hint := kernel.PrefHint{
		Owner: owner,
		Topic: HintTopic,
		Paths: normalizeScopes(scopes),
	}
	b, err := hint.Encode()
	if err != nil {
		return err
	}
	if len(b) > store.MaxHintBytes && len(hint.Paths) > 0 {
		hint.Paths = nil
		b, err = hint.Encode()
		if err != nil {
			return err
		}
	}
	if err := s.hints.Publish(tx, kernel.PrefTopic, b); err != nil {
		return fmt.Errorf("files: publish space hint: %w", err)
	}
	return nil
}

// Apply writes ch's rows in order: objects, entries, dropped objects.
// Reclaim is app's to queue.
func (s txStore) Apply(ch app.Changes) error {
	for _, w := range ch.Objects {
		if err := s.writeObject(w); err != nil {
			return err
		}
	}
	var owners []kernel.OwnerID
	var byOwner map[kernel.OwnerID][]string
	for _, w := range ch.Entries {
		scope, changed, err := s.writeEntry(w)
		if err != nil {
			return err
		}
		if changed {
			if byOwner == nil {
				byOwner = make(map[kernel.OwnerID][]string, 1)
			}
			if _, exists := byOwner[w.Owner]; !exists {
				owners = append(owners, w.Owner)
			}
			byOwner[w.Owner] = append(byOwner[w.Owner], scope)
		}
	}
	for _, owner := range owners {
		if err := s.emitSpaceChanged(owner, byOwner[owner]...); err != nil {
			return err
		}
	}
	for _, r := range ch.DropObjects {
		if err := s.dropObject(r); err != nil {
			return err
		}
	}
	return nil
}

// LockOwnerNamespace acquires owner's transaction-scoped advisory lock on PG
// and is a no-op on SQLite (which serializes write transactions via BEGIN IMMEDIATE).
func (s txStore) LockOwnerNamespace(owner kernel.OwnerID) error {
	q := query.Of(s.q)
	if q.Engine() != store.EnginePG {
		return nil
	}
	_, err := q.Exec(`SELECT pg_advisory_xact_lock(hashtext('files:' || ?)::bigint)`, string(owner))
	return err
}

// soft maps the store's soft results to the files errors.
func soft(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("%w: %v", domain.ErrNotFound, err)
	case errors.Is(err, store.ErrVersionConflict):
		return fmt.Errorf("%w: %v", domain.ErrVersionConflict, err)
	}
	return err
}
