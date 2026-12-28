// Package data stores the execution context (executions, their streams and
// early stops) on the store seam, and holds the process's
// StreamBatcher. Its SQL is written once for both engines.
package data

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the execution tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "execution", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// streamTable is the store log of execution streams.
const streamTable = "execution_stream"

// Store implements app.Tail; its Bind is the app.Binder.
type Store struct {
	db    store.DB
	batch *Batcher
	// flusher names this process's batcher in its flush Hints, so its own
	// readers tell those apart (SubscribeStream).
	flusher []byte
}

var (
	_ app.Binder = (*Store)(nil).Bind
	_ app.Tail   = (*Store)(nil)
)

// New returns the store of one process; o configures its batcher, zero
// values taking the defaults. It cannot fail since ChildTTL went (D-r2-1);
// the error stays for its callers.
func New(db store.DB, o BatchOptions) (*Store, error) {
	s := &Store{db: db, flusher: []byte(rand.Text())}
	s.batch = newBatcher(s, o)
	return s, nil
}

// Batcher is the process's StreamBatcher; host runs its Run loop.
func (s *Store) Batcher() *Batcher { return s.batch }

// Bind returns the Unit of tx, for composite transactions and handlers
// that already run in one.
func (s *Store) Bind(tx store.Tx) app.Unit { return &unit{s: s, tx: tx} }

// ByIDsAt reads executions by ID inside a caller's read-only snapshot.
func (s *Store) ByIDsAt(_ context.Context, sn store.Snapshot, ids []kernel.ExecID) ([]*domain.Execution, error) {
	return byIDsQuery(query.Of(sn), ids)
}

// Subscribe turns the store's Hints on keys, and its resync, into a
// one-slot wake-up channel.
func (s *Store) Subscribe(ctx context.Context, keys ...string) (<-chan struct{}, func()) {
	ctx, cancel := context.WithCancel(ctx)
	hints := s.db.Hints().Subscribe(ctx, keys...)
	wake := make(chan struct{}, 1)
	go func() {
		for range hints {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}()
	return wake, cancel
}

// SubscribeStream is Subscribe on id's stream, this process's batcher
// flushes split out to own.
func (s *Store) SubscribeStream(ctx context.Context, id kernel.ExecID) (<-chan struct{}, <-chan struct{}, func()) {
	ctx, cancel := context.WithCancel(ctx)
	hints := s.db.Hints().Subscribe(ctx, app.StreamTopic(id))
	wake, own := make(chan struct{}, 1), make(chan struct{}, 1)
	go func() {
		for h := range hints {
			ch := wake
			if h.Topic != store.ResyncTopic && bytes.Equal(h.Payload, s.flusher) {
				ch = own
			}
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}()
	return wake, own, cancel
}

type unit struct {
	s  *Store
	tx store.Tx
}

func (u *unit) Executions() app.ExecutionRepo { return execRepo{u} }
func (u *unit) EarlyStops() app.EarlyStopRepo { return stopRepo{u} }
func (u *unit) Stream() app.StreamLog         { return streamLog{streamReads{u.s.db, u.tx}, u} }
func (u *unit) Tx() store.Tx                  { return u.tx }
func (u *unit) OnCommit(f func())             { u.tx.OnCommit(f) }

func (u *unit) hint(topic string) error { return u.s.db.Hints().Publish(u.tx, topic, nil) }

// mapErr names store results in the app's terms; the store error stays
// wrapped for errors.Is.
func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("%w: %w", app.ErrNotFound, err)
	case errors.Is(err, store.ErrVersionConflict):
		return fmt.Errorf("%w: %w", app.ErrConflict, err)
	}
	return err
}
