// Package data stores files objects and space entries on the store seam.
// Its SQL is written once and runs unchanged on both engines.
package data

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"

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

func (s txStore) emitSpaceChanged(owner kernel.OwnerID) error {
	if s.hints == nil {
		return nil
	}
	tx, ok := s.q.(store.Tx)
	if !ok {
		return nil
	}
	b, err := kernel.PrefHint{Owner: owner, Topic: HintTopic}.Encode()
	if err != nil {
		return err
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
	for _, w := range ch.Entries {
		if err := s.writeEntry(w); err != nil {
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
