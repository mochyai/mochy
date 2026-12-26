// Package app holds the usage use cases (one type each) and the ports they
// consume.
package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// ErrExists is what Records.Insert returns for an existing RequestID; the
// Tx stays usable.
var ErrExists = errors.New("usage: record exists")

// ErrInvalidQuery reports query arguments outside the documented bounds.
var ErrInvalidQuery = errors.New("usage: invalid query")

// ErrNotFound: the caller has no usage of the run or tree asked for; the
// answer is the same for another owner's and for one that does not exist.
var ErrNotFound = errors.New("usage: not found")

// Transactor aliases store.Transactor for callers that open the use cases'
// own transaction (an error from fn rolls back).
type Transactor = store.Transactor

// Binder returns the repositories bound to tx; usage/data.Bind is one.
type Binder func(tx store.Tx) Repos

// inTx runs fn in one Tx of t with the Repos b binds to it.
func inTx(ctx context.Context, t Transactor, b Binder, fn func(context.Context, Repos) error, opts ...store.TxOption) error {
	return t.InTx(ctx, func(ctx context.Context, tx store.Tx) error { return fn(ctx, b(tx)) }, opts...)
}

// Repos are the repositories bound to one Tx.
type Repos interface {
	Records() Records
	Rollups() Rollups
	Balances() Balances
}

// Balances are each owner's balance on a metered channel, in
// micro-credits: the grant less the charges of the owner's records there,
// kept inline with them. Lock order: after the rollup rows.
type Balances interface {
	Credit(context.Context, domain.CreditSpec, time.Time) (CreditResult, error)
	// Admit returns the owner's balance on channel, granting grant on the
	// first read, and locks the row for the rest of the Tx.
	Admit(ctx context.Context, owner kernel.OwnerID, channel string, grant int64) (int64, error)
	// Lock reads an existing balance under the transaction's writer lock.
	// Returns store.ErrNotFound without creating a first-use grant.
	Lock(ctx context.Context, owner kernel.OwnerID, channel string) (int64, error)
	// Charge takes micro off the balance; without one there is nothing to
	// take, and nothing happens.
	Charge(ctx context.Context, owner kernel.OwnerID, channel string, micro int64) error
}

// Versioned is a record with the version it was read at.
type Versioned struct {
	Record  *domain.UsageRecord
	Version int64
}

type Records interface {
	// Get returns (nil, 0, nil) when there is no record.
	Get(ctx context.Context, id domain.RequestID) (*domain.UsageRecord, int64, error)
	// Insert returns ErrExists on a duplicate key; the Tx stays usable.
	Insert(ctx context.Context, r *domain.UsageRecord) error
	// Save is a CAS on expectedVersion; a mismatch returns the soft
	// store.ErrVersionConflict.
	Save(ctx context.Context, r *domain.UsageRecord, expectedVersion int64) error
	// OpenByAttempt returns the Open records of a in RequestID order.
	OpenByAttempt(ctx context.Context, a domain.AttemptID) ([]Versioned, error)
}

// Rollups is called at most once per Tx. It merges deltas by key, then
// upserts additively in key order, and fails only on storage errors. Lock
// order: lease row, usage_records by RequestID, view rows by key.
type Rollups interface {
	Apply(ctx context.Context, ds []domain.RollupDelta) error
}

// Views read committed data in a store.DB.Read snapshot, filtered by
// Owner except SiteHourly.
type Views interface {
	OwnerHourly(ctx context.Context, o kernel.OwnerID, from, to time.Time) ([]HourRow, error)
	Tree(ctx context.Context, o kernel.OwnerID, t kernel.TreeID) ([]TreeRow, error)
	// Run reads one Self or Lineage row; a missing row is zero totals.
	Run(ctx context.Context, o kernel.OwnerID, r kernel.RunID, s domain.Scope) (RunTotals, error)
	// Subtree sums the Self rows of r and its descendants along ParentRunID.
	Subtree(ctx context.Context, o kernel.OwnerID, r kernel.RunID) (RunTotals, error)
	// HasRun reports whether o has a Self row of r: a run of o's that made
	// a request.
	HasRun(ctx context.Context, o kernel.OwnerID, r kernel.RunID) (bool, error)
	// RunRequests counts by status the records of r's requests for
	// purpose, every attempt of a logical request on its own.
	RunRequests(ctx context.Context, o kernel.OwnerID, r kernel.RunID, purpose string) (domain.Counts, error)
	// SiteHourly sums every owner's hourly rows in [from, to) per owner and
	// catalog model; only the admin's site summary reads across owners.
	SiteHourly(ctx context.Context, from, to time.Time) ([]SiteRow, error)
	Requests(ctx context.Context, o kernel.OwnerID, f Filter, c Cursor, limit int) ([]RequestRow, Cursor, error)
	// PositiveCreditedChannels lists channel IDs where o has at least one recorded
	// credit receipt and a current positive balance. When sn is non-nil it reads
	// from sn instead of opening a read transaction.
	PositiveCreditedChannels(ctx context.Context, sn store.Snapshot, o kernel.OwnerID) ([]string, error)
}

// Failure is a failed request; nil means it completed.
type Failure struct{ Cancelled bool }

// HourRow is one OwnerHourlyRollup row.
type HourRow struct {
	Hour           time.Time
	CatalogModelID string
	ChannelID      string
	Counts         domain.Counts
	Tokens         domain.Tokens
}

// SiteRow is one owner's sums for one catalog model.
type SiteRow struct {
	Owner          kernel.OwnerID
	CatalogModelID string
	Counts         domain.Counts
	Tokens         domain.Tokens
}

// TreeRow is one TreeRollup row.
type TreeRow struct {
	CatalogModelID string
	Counts         domain.Counts
	Tokens         domain.Tokens
}

// RunTotals are the totals of a run in one Scope.
type RunTotals struct {
	Counts domain.Counts
	Tokens domain.Tokens
}

// RequestRow is one usage record as listed.
type RequestRow = domain.Snapshot

// Filter narrows ListRequests to StartedAt in [From, To) and the optional
// fields that are set. Desc orders newest first instead of oldest first.
type Filter struct {
	From, To  time.Time
	Purpose   string
	TreeID    kernel.TreeID
	RunID     kernel.RunID
	ChannelID string
	Desc      bool
}

// Cursor continues a listing after the last row returned, in
// (StartedAt, RequestID) order (descending when Filter.Desc is set); the
// zero Cursor starts at the beginning and a zero NextCursor means no more
// rows.
type Cursor struct {
	StartedAt time.Time
	RequestID domain.RequestID
}
