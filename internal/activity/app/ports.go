// Package app holds the activity use cases (folding a writer's changes in
// its own transaction, read marks, list, search, the account stream) and
// the ports activity/data implements. It holds store handles and
// passes them on; it runs no SQL (D-r3-2).
package app

import (
	"context"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Transactor opens the read marks' own transaction; store.DB is one. fn
// failing or panicking rolls it back, and Hints registered through
// Repos.Publisher are delivered only after commit. A writer does not use
// it: it binds its own Tx and calls Apply (D-r3-3).
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error
}

// Binder returns the Repos of tx, valid only while tx lives; the data
// layer's Store.Bind is one (D-r3-3).
type Binder func(tx store.Tx) Repos

// ReadBinder returns read-only Repos bound to a snapshot; the data layer's
// Store.BindRead is one.
type ReadBinder func(sn store.Snapshot) Repos

// Repos are bound to one Tx, valid only while it lives (D-int-26).
type Repos struct {
	Entries   EntryRepo
	Receipts  ReceiptRepo
	Trees     TreeRepo
	Publisher TreePublisher
}

// Rev is a receipt's CAS token, bumped by every Save.
type Rev uint64

// EntryRepo holds every branch's row, listed or not: the leaf rule reads
// the whole tree.
type EntryRepo interface {
	Get(ctx context.Context, b kernel.BranchID) (domain.Entry, bool, error)
	ListByTree(ctx context.Context, t kernel.TreeID) ([]domain.Entry, error)
	Put(ctx context.Context, e domain.Entry) error
	// Remove deletes the Entry and its ReadReceipt.
	Remove(ctx context.Context, o kernel.OwnerID, b kernel.BranchID) error
}

type ReceiptRepo interface {
	// Get returns NewReadReceipt(o, b) and rev 0 when there is no row.
	Get(ctx context.Context, o kernel.OwnerID, b kernel.BranchID) (domain.ReadReceipt, Rev, error)
	Save(ctx context.Context, r domain.ReadReceipt, expected Rev) error
}

// TreeRepo is each tree's version row, the last lock of the writer's Tx.
type TreeRepo interface {
	// Lock takes the tree's version row lock until commit, before the tree
	// is read, so concurrent writers and receipt updates of one tree run one
	// after the other, and reports whether the row exists. A tree without a
	// row yet has no committed entries and is only created by Apply.
	Lock(ctx context.Context, o kernel.OwnerID, t kernel.TreeID) (bool, error)
	// LockForFold serializes tree folding on PostgreSQL (SELECT ... FOR UPDATE)
	// and skips the query on SQLite when needExistence is false, since SQLite's
	// single writer already serializes every writer Tx.
	LockForFold(ctx context.Context, o kernel.OwnerID, t kernel.TreeID, needExistence bool) (bool, error)
	// CommitFold applies the fold's entry changes and bumps (or drops) the tree
	// version row; on PostgreSQL up to one batch executes in a single CTE.
	CommitFold(ctx context.Context, o kernel.OwnerID, t kernel.TreeID, cs []domain.Change, drop bool) error
	// Bump adds one to the tree's version with UPDATE … SET v = v + 1,
	// creating the row at 1; the row lock holds until commit.
	Bump(ctx context.Context, o kernel.OwnerID, t kernel.TreeID) (kernel.Seq, error)
	// Drop deletes the tree's row; it is idempotent.
	Drop(ctx context.Context, o kernel.OwnerID, t kernel.TreeID) error
}

// TreePublisher registers a Hint in the bound Tx; it is delivered after
// commit and dropped on rollback. Hints may be lost or merged.
type TreePublisher interface {
	Changed(ctx context.Context, o kernel.OwnerID, t kernel.TreeID) error
}

// ListView reads committed rows outside a transaction; each call is one
// snapshot, so a tree's rows and its version are read together.
type ListView interface {
	All(ctx context.Context, o kernel.OwnerID) (domain.Snapshot, error)
	// Page reads up to limit trees in keyset order (pinned DESC,
	// last_activity_at DESC, tree DESC), strictly after cursor when set.
	Page(ctx context.Context, o kernel.OwnerID, after *domain.TreeCursor, limit int) (domain.Snapshot, error)
	// Trees reads the owner's named trees; a tree with no row is absent.
	Trees(ctx context.Context, o kernel.OwnerID, ts []kernel.TreeID) ([]domain.TreeView, error)
	Stamps(ctx context.Context, o kernel.OwnerID) ([]domain.TreeStamp, error)
	Search(ctx context.Context, o kernel.OwnerID, q string, limit int) ([]domain.ListItem, error)
}

// FeedSubscriber gives each subscriber a buffer of one with non-blocking,
// merging sends: Changed signals merge into one set of trees, and Pref
// merged with Changed becomes Resync. When the underlying subscription
// recovers every subscriber gets Resync. The channel closes when ctx ends.
type FeedSubscriber interface {
	Subscribe(ctx context.Context, o kernel.OwnerID) <-chan Signal
}

type SignalKind uint8

const (
	SignalChanged SignalKind = iota + 1
	SignalPref
	SignalResync
)

// Signal wakes a stream; Trees is set for SignalChanged, Topic for
// SignalPref.
type Signal struct {
	Kind  SignalKind
	Trees []kernel.TreeID
	Topic string
}

// PrefTopicAll tells the client to re-read every preference.
const PrefTopicAll = "*"
