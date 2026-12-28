package loop

import (
	"context"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// Stores are what the attempt's writes go through (D-r4-17): one store Tx
// each, calling the lower contexts' in-Tx writes directly.
type Stores struct {
	Tx store.Transactor
	// Leases checks, in a writer Tx, that an adopted call's lease still
	// holds.
	Leases store.Leases
	Clock  kernel.Clock
	// Away is frozen into every question RecordResults asks. The RunConfig
	// carries no away policy here, so one policy holds for every run.
	Away inboxdomain.AwayPolicy

	Conversation *convapp.Service
	Exec         *execapp.Service
	Inbox        *inboxapp.Service
	// Questions asks a result's question in the round commit.
	Questions *inboxapp.Questions
	Work      *workapp.Queue
	Models    *modelapp.Router
	// Claim claims, in the moving Tx, the item of a call that went to the
	// background running in this process's memory.
	Claim workapp.ClaimLocal
	// Activity is the list every writer Tx folds its changes into last.
	Activity actapp.Binder
	// WorldHolds binds sandbox world hold operations to background-handoff Txs.
	WorldHolds func(store.Tx) envapp.TxHolds
}

// InTx runs fn in one Tx of s.Tx with the Tx's Listing, its list changes
// folded last.
func (s Stores) InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx, l *actapp.Listing) error, opts ...store.TxOption) error {
	return s.Tx.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		l := s.Activity.Begin(tx)
		if err := fn(ctx, tx, l); err != nil {
			return err
		}
		return l.Flush(ctx)
	}, opts...)
}

// CutTx runs fn, which cuts the stream of lease's attempt, in one Tx of
// s.Tx Fenced by lease, under execution's CutTx: a lost stream CAS reruns
// it, and the chunks its tries held settle when it fails for good.
func (s Stores) CutTx(ctx context.Context, lease kernel.LeaseRef, fn func(ctx context.Context, tx store.Tx, l *actapp.Listing) error, opts ...store.TxOption) error {
	opts = append(opts, store.Fenced(lease))
	return s.Exec.CutTx(ctx, lease, func() error { return s.InTx(ctx, fn, opts...) })
}

// conv is conversation's Repos of l's Tx, its facts going to l.
func (s Stores) conv(l *actapp.Listing) convapp.Repos {
	return s.Conversation.Bind(l.Tx(), convapp.Listed{List: l, Clock: s.Clock})
}

// inbox is inbox's Repos of l's Tx, its facts going to l.
func (s Stores) inbox(l *actapp.Listing) inboxapp.Repos {
	return s.Inbox.Bind(l.Tx(), inboxapp.Listed{List: l})
}

// AppendAtHead appends nodes to b at its head under lease, which the
// caller acquired in l's Tx, so no other writer moves the head meanwhile.
func (s Stores) AppendAtHead(ctx context.Context, l *actapp.Listing, b kernel.BranchID, lease kernel.LeaseRef, nodes []wire.Node) (kernel.Seq, error) {
	entries := NodeEntries(nodes)
	stored := make([]wire.Entry, len(entries))
	for i, e := range entries {
		stored[i] = wire.SanitizedEntry(e)
	}
	_, head, err := convapp.NewAppendEntries().DoAtHead(ctx, s.conv(l), b, &lease, stored)
	return head, err
}

// AppendEntries appends entries to b after expected through the listed
// Repos of l's Tx: the MessageCommitted goes to the listing too. Each is
// stored sanitized (wire.SanitizedEntry); the caller's entries are left
// alone. It returns the entries as committed, with their refs.
func (s Stores) AppendEntries(ctx context.Context, l *actapp.Listing, b kernel.BranchID, expected kernel.Seq, lease *kernel.LeaseRef, entries []wire.Entry) ([]wire.Committed, kernel.Seq, error) {
	stored := make([]wire.Entry, len(entries))
	for i, e := range entries {
		stored[i] = wire.SanitizedEntry(e)
	}
	return convapp.NewAppendEntries().Do(ctx, s.conv(l), b, expected, lease, stored)
}

// NodeEntries is nodes as log entries.
func NodeEntries(nodes []wire.Node) []wire.Entry {
	out := make([]wire.Entry, len(nodes))
	for i, n := range nodes {
		out[i] = n
	}
	return out
}
