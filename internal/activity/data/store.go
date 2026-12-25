// Package data keeps the activity projection on the store seam: every
// branch's row, read receipts, one version row per tree, and the
// activity.tree Hint published in the writing Tx. Its SQL is written once
// for both engines; only the migrations differ.
package data

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sync"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the activity tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "activity", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// TreeTopic is the Hint of a committed change of one tree: {owner, tree}.
const TreeTopic = "activity.tree"

type treeHint struct {
	Owner kernel.OwnerID `json:"owner"`
	Tree  kernel.TreeID  `json:"tree"`
}

// Store implements app.ListView and app.FeedSubscriber on one DB; its Bind
// is the app.Binder.
type Store struct {
	db store.DB

	subMu sync.Mutex
	hub   *subHub
}

var (
	_ app.Binder         = (*Store)(nil).Bind
	_ app.ReadBinder     = (*Store)(nil).BindRead
	_ app.ListView       = (*Store)(nil)
	_ app.FeedSubscriber = (*Store)(nil)
)

func New(db store.DB) *Store { return &Store{db: db} }

// Bind returns the Repos of tx; they live no longer than tx. A writer's
// Tx is bound here for app.Apply.
func (s *Store) Bind(tx store.Tx) app.Repos {
	return app.Repos{Entries: entries{query.Of(tx)}, Receipts: receipts{query.Of(tx)}, Trees: trees{q: query.Of(tx), e: s.db.Engine()},
		Publisher: publisher{tx: tx, hints: s.db.Hints()}}
}

// BindRead returns read-only Repos bound to snapshot sn.
func (s *Store) BindRead(sn store.Snapshot) app.Repos {
	return app.Repos{Entries: entries{query.Of(sn)}, Receipts: receipts{query.Of(sn)}, Trees: trees{q: query.Of(sn), e: s.db.Engine()}}
}

type publisher struct {
	tx    store.Tx
	hints store.Hints
}

func (p publisher) Changed(_ context.Context, o kernel.OwnerID, t kernel.TreeID) error {
	b, err := json.Marshal(treeHint{Owner: o, Tree: t})
	if err != nil {
		return err
	}
	if err := p.hints.Publish(p.tx, TreeTopic, b); err != nil {
		return fmt.Errorf("activity: publish tree hint: %w", err)
	}
	return nil
}
