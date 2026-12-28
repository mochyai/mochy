// Package data stores the inbox (items, questions, presence) on the store
// seam. Its SQL is written once and runs on
// both engines.
package data

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the inbox tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "inbox", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// Store implements app.Reader and binds outer Txs into app.Repos for
// the transactions of the use cases above inbox and of app.Deps.
type Store struct {
	db store.DB
	reader
}

var _ app.Reader = (*Store)(nil)

func New(db store.DB) *Store {
	s := &Store{db: db}
	s.reader = reader{read: func(ctx context.Context, fn func(query.Q) error) error {
		return db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
			q := query.Of(rh)
			return fn(q)
		})
	}}
	return s
}

// Bind returns Repos that all write in tx; facts receives the facts they
// publish in that Tx.
func (s *Store) Bind(tx store.Tx, facts app.FactSink) app.Repos {
	e := s.db.Engine()
	return app.Repos{
		Items:     items{e: e, tx: tx},
		Questions: questions{e: e, q: tx},
		Presence:  presence{q: tx},
		Facts:     facts,
	}
}

// ReadBind returns read-only Repos bound to sn for snapshot queries.
func (s *Store) ReadBind(sn store.Snapshot) app.Repos {
	e := s.db.Engine()
	return app.Repos{
		Questions: questions{e: e, q: sn},
		Presence:  presence{q: sn},
	}
}

// notFound maps the store's missing row onto app.ErrNotFound.
func notFound(err error, what string) error {
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: %s", app.ErrNotFound, what)
	}
	return err
}
