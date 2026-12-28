package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

type receiptKey struct {
	o kernel.OwnerID
	b kernel.BranchID
}

type receiptRec struct {
	snap domain.ReceiptSnapshot
	rev  Rev
}

type treeKey struct {
	o kernel.OwnerID
	t kernel.TreeID
}

type hint struct {
	o kernel.OwnerID
	t kernel.TreeID
}

// fakeStore is an in-memory Transactor, Binder, every Repos port, ListView
// and FeedSubscriber. InTx rolls state back when fn fails and delivers
// Hints only on commit. readErr fails the ListView reads; conflicts makes the
// next n receipt Saves fail; failBump fails every Bump.
type fakeStore struct {
	mu        sync.Mutex
	entries   map[kernel.BranchID]domain.Entry
	receipts  map[receiptKey]receiptRec
	trees     map[treeKey]kernel.Seq
	pending   []hint
	hints     []hint
	conflicts int
	failBump  error
	calls     []string
	readErr   error
	sigs      chan Signal
}

func newFakeStore() *fakeStore {
	return &fakeStore{entries: map[kernel.BranchID]domain.Entry{}, receipts: map[receiptKey]receiptRec{},
		trees: map[treeKey]kernel.Seq{}, sigs: make(chan Signal, 128)}
}

func (s *fakeStore) repos() Repos {
	return Repos{Entries: fakeEntries{s}, Receipts: fakeReceipts{s}, Trees: fakeTrees{s}, Publisher: fakePublisher{s}}
}

// fakeTx is the handle fakeStore's InTx hands out; Bind ignores it.
type fakeTx struct{ store.TxSeal }

func (fakeTx) OnCommit(func())       {}
func (fakeTx) Done() <-chan struct{} { return nil }

func (s *fakeStore) Bind(store.Tx) Repos { return s.repos() }

func (s *fakeStore) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, receipts, trees := maps.Clone(s.entries), maps.Clone(s.receipts), maps.Clone(s.trees)
	s.pending = nil
	if err := fn(ctx, fakeTx{}); err != nil {
		s.entries, s.receipts, s.trees, s.pending = entries, receipts, trees, nil
		return err
	}
	s.hints, s.pending = append(s.hints, s.pending...), nil
	return nil
}

// apply runs Apply in one fake Tx.
func (s *fakeStore) apply(facts ...domain.Fact) error {
	return s.InTx(context.Background(), func(ctx context.Context, tx store.Tx) error {
		return NewApply().Do(ctx, s.Bind(tx), facts)
	})
}

func (s *fakeStore) version(o kernel.OwnerID, t kernel.TreeID) kernel.Seq {
	return s.trees[treeKey{o, t}]
}

func (s *fakeStore) receipt(o kernel.OwnerID, b kernel.BranchID) domain.ReceiptSnapshot {
	return s.receipts[receiptKey{o, b}].snap
}

type fakeEntries struct{ s *fakeStore }

func (f fakeEntries) Get(_ context.Context, b kernel.BranchID) (domain.Entry, bool, error) {
	e, ok := f.s.entries[b]
	return e, ok, nil
}

func (f fakeEntries) ListByTree(_ context.Context, t kernel.TreeID) ([]domain.Entry, error) {
	var out []domain.Entry
	for _, b := range slices.Sorted(maps.Keys(f.s.entries)) {
		if e := f.s.entries[b]; e.Tree == t {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f fakeEntries) Put(_ context.Context, e domain.Entry) error {
	f.s.entries[e.Branch] = e
	return nil
}

func (f fakeEntries) Remove(_ context.Context, o kernel.OwnerID, b kernel.BranchID) error {
	delete(f.s.entries, b)
	delete(f.s.receipts, receiptKey{o, b})
	return nil
}

type fakeReceipts struct{ s *fakeStore }

func (f fakeReceipts) Get(_ context.Context, o kernel.OwnerID, b kernel.BranchID) (domain.ReadReceipt, Rev, error) {
	rec, ok := f.s.receipts[receiptKey{o, b}]
	if !ok {
		return domain.NewReadReceipt(o, b), 0, nil
	}
	r, err := domain.RestoreReadReceipt(rec.snap)
	return r, rec.rev, err
}

func (f fakeReceipts) Save(_ context.Context, r domain.ReadReceipt, expected Rev) error {
	k := receiptKey{r.Owner(), r.Branch()}
	if f.s.conflicts > 0 {
		f.s.conflicts--
		return fmt.Errorf("%w: injected", domain.ErrVersionConflict)
	}
	if f.s.receipts[k].rev != expected {
		return fmt.Errorf("%w: receipt %v", domain.ErrVersionConflict, k)
	}
	f.s.receipts[k] = receiptRec{snap: r.Snapshot(), rev: expected + 1}
	return nil
}

type fakeTrees struct{ s *fakeStore }

func (f fakeTrees) Bump(_ context.Context, o kernel.OwnerID, t kernel.TreeID) (kernel.Seq, error) {
	if f.s.failBump != nil {
		return 0, f.s.failBump
	}
	f.s.trees[treeKey{o, t}]++
	return f.s.trees[treeKey{o, t}], nil
}

func (f fakeTrees) Lock(_ context.Context, o kernel.OwnerID, t kernel.TreeID) (bool, error) {
	_, ok := f.s.trees[treeKey{o, t}]
	return ok, nil
}

func (f fakeTrees) LockForFold(ctx context.Context, o kernel.OwnerID, t kernel.TreeID, _ bool) (bool, error) {
	return f.Lock(ctx, o, t)
}

func (f fakeTrees) CommitFold(ctx context.Context, o kernel.OwnerID, t kernel.TreeID, cs []domain.Change, drop bool) error {
	er := fakeEntries(f)
	for _, c := range cs {
		if c.Removed {
			if err := er.Remove(ctx, o, c.Entry.Branch); err != nil {
				return err
			}
		} else {
			if err := er.Put(ctx, c.Entry); err != nil {
				return err
			}
		}
	}
	if drop {
		return f.Drop(ctx, o, t)
	}
	_, err := f.Bump(ctx, o, t)
	return err
}

func (f fakeTrees) Drop(_ context.Context, o kernel.OwnerID, t kernel.TreeID) error {
	delete(f.s.trees, treeKey{o, t})
	return nil
}

type fakePublisher struct{ s *fakeStore }

func (f fakePublisher) Changed(_ context.Context, o kernel.OwnerID, t kernel.TreeID) error {
	f.s.pending = append(f.s.pending, hint{o, t})
	return nil
}
