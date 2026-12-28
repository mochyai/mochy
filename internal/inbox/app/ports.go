// Package app holds the inbox use cases: transaction fragments that join
// the Tx of a context above, standalone commands, queries and jobs that
// open their own through Deps, and the versioned facts inbox publishes.
package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// ErrNotFound is a missing row, or one owned by someone else (D-inbox-19).
var ErrNotFound = errors.New("inbox: not found")

// Repos are bound to one Tx by inbox/data.Bind(tx, facts).
type Repos struct {
	Items     ItemRepo
	Questions QuestionRepo
	Presence  PresenceRepo
	Facts     FactSink
}

// VersionedItem and VersionedQuestion carry the version Save compares.
type VersionedItem struct {
	Item    domain.Item
	Version int64
}

type VersionedQuestion struct {
	Question domain.Question
	Version  int64
}

// ItemRepo dedupes on (owner, idem_key) and assigns Seq from an
// auto-increment column. Get returns ErrNotFound; Save is a version CAS.
type NoticeState struct {
	Branch    kernel.BranchID
	ClaimedBy kernel.RunID
	Pending   bool
	Newest    int64
}

type ItemRepo interface {
	// NoticeStates reads pending task notices and the claim watermark of runs.
	NoticeStates(ctx context.Context, bs []kernel.BranchID, runs []kernel.RunID) ([]NoticeState, error)
	InsertIfAbsent(ctx context.Context, it domain.Item) (stored domain.Item, inserted bool, err error)
	Get(ctx context.Context, id domain.ItemID) (domain.Item, int64, error)
	Save(ctx context.Context, it domain.Item, version int64) error
	// Pending lists the branch's Pending Items in Seq order.
	Pending(ctx context.Context, b kernel.BranchID) ([]VersionedItem, error)
	// HasPending reports whether b has at least one Pending Item (Turn or TaskNotice).
	HasPending(ctx context.Context, b kernel.BranchID) (bool, error)
	// PendingTurns lists the branch's Pending Turns in Seq order.
	PendingTurns(ctx context.Context, b kernel.BranchID) ([]VersionedItem, error)
	ForgetBranches(ctx context.Context, bs []kernel.BranchID) error
	PurgeTerminal(ctx context.Context, before time.Time) (int, error)
}

// QuestionRepo is unique on (run_id, tool_call_id); a row is what was
// asked, and Kind and Subject never change once written. Get and GetByCall
// return ErrNotFound. Save rewrites the away clock and Engaged by a version
// CAS. The listings return every question asked, in ask order unless said
// otherwise: whether one is pending is its question execution's state,
// which the caller reads.
type QuestionRepo interface {
	InsertIfAbsent(ctx context.Context, q domain.Question) (domain.Question, bool, error)
	Get(ctx context.Context, id domain.QuestionID) (domain.Question, int64, error)
	GetByCall(ctx context.Context, run kernel.RunID, toolCall string) (domain.Question, int64, error)
	Save(ctx context.Context, q domain.Question, version int64) error
	// ByBranch matches Branch==b or RootBranch==b.
	ByBranch(ctx context.Context, b kernel.BranchID) ([]VersionedQuestion, error)
	ByRun(ctx context.Context, run kernel.RunID) ([]VersionedQuestion, error)
	ByRootRun(ctx context.Context, o kernel.OwnerID, root kernel.RunID) ([]VersionedQuestion, error)
	ByIDs(ctx context.Context, ids []domain.QuestionID) ([]VersionedQuestion, error)
	// ByWireCall lists the questions the model's call wire asked on b or
	// under root branch b, newest first: a provider may reuse an id.
	ByWireCall(ctx context.Context, b kernel.BranchID, wire string) ([]VersionedQuestion, error)
	// Approvals lists o's approvals of subject on b, newest first, ties on
	// asked_at to the larger id.
	Approvals(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, subject string) ([]VersionedQuestion, error)
	ForgetBranches(ctx context.Context, bs []kernel.BranchID) error
}

// PresenceRepo keeps one lease per client. Get returns NewPresence(key)
// when there is no row. Put keeps a stored lease with a newer seq, so two
// reports of one client need no CAS.
type PresenceRepo interface {
	Get(ctx context.Context, o kernel.OwnerID, root kernel.RunID) (domain.Presence, error)
	Put(ctx context.Context, k domain.PresenceKey, l domain.Lease) error
	PurgeExpired(ctx context.Context, before time.Time) (int, error)
}

// FactSink receives inbox's facts in the current Tx; Listed turns them
// into the list changes of that Tx.
type FactSink interface {
	Publish(ctx context.Context, f Fact) error
}

// Reader reads a consistent snapshot through store.DB.Read, filtered by the
// row Owner. It serves display and queries, never wake decisions.
type Reader interface {
	Queue(ctx context.Context, o kernel.OwnerID, b kernel.BranchID) ([]domain.Item, error)
	// ItemByID returns o's item id by primary key, ErrNotFound when there is none.
	ItemByID(ctx context.Context, o kernel.OwnerID, id domain.ItemID) (domain.Item, error)
	// Item is o's item seq on b, ErrNotFound when there is none.
	Item(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, seq domain.Seq) (domain.Item, error)
	// Turns lists o's Turns on b for the client: the one under key, or the
	// pending ones then the latest settled ones within a size budget.
	Turns(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, key domain.IdempotencyKey) ([]domain.Item, error)
}

// Clock is the kernel.Clock subset commands use; time goes to domain as a
// parameter so replay can use a logical clock.
type Clock interface {
	Now() time.Time
}
