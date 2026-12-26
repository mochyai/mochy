// Package data stores the conversation context on the store seam: tree,
// branch, node-index and meta rows, and each branch log as a store.Log
// fenced by kernel.WriterKey(branch). Its SQL is written once for both
// engines. AppendMessages is the only place in conversation that
// converts from msg to msg/wire.
package data

import (
	"context"
	"embed"
	"errors"
	"io/fs"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the conversation tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "conversation", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// logTable is the store log holding branch logs, one stream per branch.
const logTable = "conv_log"

// errReadOnly: a write through repositories bound to a read snapshot.
var errReadOnly = errors.New("conversation/sqlstore: write on a read snapshot")

// Store binds the conversation repositories to transactions of one DB.
// reg is the deployment's one Extras registry, used by the message
// functions. snaps caches immutable conv_tool_snapshots rows per Store instance.
type Store struct {
	db    store.DB
	reg   *wire.Registry
	snaps *snapshotCache
}

func New(db store.DB, reg *wire.Registry) *Store {
	return &Store{db: db, reg: reg, snaps: newSnapshotCache(defaultSnapshotCacheSize)}
}

// Bind returns the repositories of tx, for use cases that join a Tx the
// caller opened; facts receives what they publish in that Tx.
func (s *Store) Bind(tx store.Tx, facts app.FactSink) app.Repos {
	return &repos{db: s.db, h: tx, q: query.Of(tx), tx: tx, facts: facts, snaps: s.snaps}
}

// ReadBind returns the read repositories of one snapshot.
func (s *Store) ReadBind(h store.Snapshot) app.Reads {
	return &repos{db: s.db, h: h, q: query.Of(h), snaps: s.snaps}
}

// View runs fn on one read snapshot, for queries outside any Tx.
func (s *Store) View(ctx context.Context, fn func(ctx context.Context, r app.Reads) error) error {
	return s.db.Read(ctx, func(ctx context.Context, h store.Snapshot) error { return fn(ctx, s.ReadBind(h)) })
}

// repos implements app.Repos and app.Reads. tx is nil on a read snapshot.
type repos struct {
	db    store.DB
	h     store.Snapshot
	q     query.Q
	tx    store.Tx
	facts app.FactSink
	snaps *snapshotCache
}

func (r *repos) Trees() app.TreeRepo         { return trees{r} }
func (r *repos) Branches() app.BranchRepo    { return branches{r} }
func (r *repos) Metas() app.MetaRepo         { return metas{r} }
func (r *repos) Leases() app.WriterLeases    { return leases{r} }
func (r *repos) Imports() app.ImportRepo     { return imports{r} }
func (r *repos) Snapshots() app.SnapshotRepo { return snapshots{r} }
func (r *repos) Facts() app.FactSink         { return r.facts }
func (r *repos) Snapshot() store.Snapshot    { return r.h }
func (r *repos) writeTx() (store.Tx, error) {
	if r.tx == nil {
		return nil, errReadOnly
	}
	return r.tx, nil
}
