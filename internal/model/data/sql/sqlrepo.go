// Package sql stores the model context (channels, catalog models with
// their bindings, the branch chains and channel health) on the store seam. One
// set of SQL serves both engines; only the migrations differ per engine.
package sql

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the model tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "model", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// The owner column holds the owner of an Owner scope and "" for System.
func ownerCol(s domain.Scope) string { return string(s.Owner()) }

func scopeOf(owner string) domain.Scope {
	if owner == "" {
		return domain.SystemScope()
	}
	return domain.OwnerScope(kernel.OwnerID(owner))
}

// read runs fn on one consistent snapshot.
func read(ctx context.Context, db store.DB, fn func(q query.Q) error) error {
	return db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)
		return fn(q)
	})
}

// write runs fn in one transaction.
func write(ctx context.Context, db store.DB, fn func(tx store.Tx) error, opts ...store.TxOption) error {
	return db.InTx(ctx, func(_ context.Context, tx store.Tx) error { return fn(tx) }, opts...)
}

// notFound maps the store's missing row to app.ErrNotFound.
func notFound(err error, what string, id any) error {
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: %s %v", app.ErrNotFound, what, id)
	}
	return err
}

// cas maps a lost version CAS or create-if-absent to app.ErrConflict.
func cas(r query.Result, err error, what string, id any) error {
	if err != nil {
		return err
	}
	if err := query.ExpectOne(r); err != nil {
		if errors.Is(err, store.ErrVersionConflict) {
			return fmt.Errorf("%w: %s %v", app.ErrConflict, what, id)
		}
		return err
	}
	return nil
}
