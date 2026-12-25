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

// Bind returns files' rows bound to s (a store.Tx or read-only store.Snapshot);
// it is app.Binder's Rows.
func Bind(s store.Snapshot) app.Store { return txStore{q: s} }

type txStore struct{ q store.Snapshot }

var _ app.Store = txStore{}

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
func (s txStore) LockOwnerNamespace(engine store.Engine, owner kernel.OwnerID) error {
	if engine != store.EnginePG {
		return nil
	}
	_, err := query.Of(s.q).Exec(`SELECT pg_advisory_xact_lock(hashtext('files:' || ?)::bigint)`, string(owner))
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
