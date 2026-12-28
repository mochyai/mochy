package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// errConflict is the soft CAS loss the store reports.
var errConflict = fmt.Errorf("fake: %w", store.ErrVersionConflict)

type itemRow struct {
	snap domain.ItemSnapshot
	ver  int64
}

type questionRow struct {
	snap domain.QuestionSnapshot
	ver  int64
}

// fakeDB is an in-memory Transactor and every Repos port. Do rolls all state
// back when fn fails. Writes counts Saves and inserts, so tests can see a
// replay wrote nothing.
type fakeDB struct {
	items    map[domain.ItemID]itemRow
	qs       map[domain.QuestionID]questionRow
	presence map[domain.PresenceKey]map[string]domain.Lease
	facts    []Fact
	seq      domain.Seq
	writes   int
	// conflicts makes that many next Tx lose a version CAS at their end.
	conflicts int
	// txs counts the Tx InTx opened.
	txs int
}

func newFakeDB() *fakeDB {
	return &fakeDB{items: map[domain.ItemID]itemRow{}, qs: map[domain.QuestionID]questionRow{},
		presence: map[domain.PresenceKey]map[string]domain.Lease{}}
}

func (db *fakeDB) repos() Repos {
	return Repos{Items: fakeItems{db}, Questions: fakeQuestions{db}, Presence: fakePresence{db},
		Facts: fakeFacts{db}}
}

func (db *fakeDB) Do(_ context.Context, fn func(Repos) error) error {
	items, qs, pres := maps.Clone(db.items), maps.Clone(db.qs), maps.Clone(db.presence)
	facts, seq, writes := slices.Clone(db.facts), db.seq, db.writes
	if err := fn(db.repos()); err != nil {
		db.items, db.qs, db.presence = items, qs, pres
		db.facts, db.seq, db.writes = facts, seq, writes
		return err
	}
	return nil
}

// fakeTx is the store.Tx InTx hands out.
type fakeTx struct{ store.TxSeal }

func (fakeTx) OnCommit(func())       {}
func (fakeTx) Done() <-chan struct{} { return nil }

// InTx is Do as a Transactor; deps binds its Tx. The fake records its
// facts itself, so the Listing stays empty and needs no activity store.
func (db *fakeDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	db.txs++
	return db.Do(ctx, func(Repos) error {
		if err := fn(ctx, fakeTx{}); err != nil {
			return err
		}
		if db.conflicts > 0 {
			db.conflicts--
			return errConflict
		}
		return nil
	})
}

func (db *fakeDB) deps() Deps {
	return Deps{Tx: db, Bind: func(store.Tx, FactSink) Repos { return db.repos() }}
}

func (db *fakeDB) question(id domain.QuestionID) domain.Question {
	q, err := domain.RestoreQuestion(db.qs[id].snap)
	if err != nil {
		panic(err)
	}
	return q
}

type fakeItems struct{ db *fakeDB }

func (f fakeItems) InsertIfAbsent(_ context.Context, it domain.Item) (domain.Item, bool, error) {
	for _, row := range f.db.items {
		if row.snap.Owner == it.Owner() && row.snap.Key == it.Key() {
			stored, err := domain.RestoreItem(row.snap)
			return stored, false, err
		}
	}
	f.db.seq++
	s := it.Snapshot()
	s.Seq = f.db.seq
	f.db.items[s.ID] = itemRow{s, 1}
	f.db.writes++
	stored, err := domain.RestoreItem(s)
	return stored, true, err
}

func (f fakeItems) Get(_ context.Context, id domain.ItemID) (domain.Item, int64, error) {
	row, ok := f.db.items[id]
	if !ok {
		return domain.Item{}, 0, ErrNotFound
	}
	it, err := domain.RestoreItem(row.snap)
	return it, row.ver, err
}

func (f fakeItems) Save(_ context.Context, it domain.Item, ver int64) error {
	row, ok := f.db.items[it.ID()]
	if !ok || row.ver != ver {
		return errConflict
	}
	f.db.items[it.ID()] = itemRow{it.Snapshot(), ver + 1}
	f.db.writes++
	return nil
}

func (f fakeItems) NoticeStates(_ context.Context, bs []kernel.BranchID, runs []kernel.RunID) ([]NoticeState, error) {
	var out []NoticeState
	for _, row := range f.db.items {
		s := row.snap
		for _, b := range bs {
			if s.Branch == b && s.State == domain.StatePending && s.Kind == domain.TaskNotice {
				out = append(out, NoticeState{Branch: b, Pending: true, Newest: int64(s.Seq)})
			}
		}
		for _, run := range runs {
			if s.ClaimedBy == run {
				out = append(out, NoticeState{Branch: s.Branch, ClaimedBy: run, Newest: int64(s.Seq)})
			}
		}
	}
	return out, nil
}

func (f fakeItems) Pending(_ context.Context, b kernel.BranchID) ([]VersionedItem, error) {
	var out []VersionedItem
	for _, row := range f.db.items {
		if row.snap.Branch == b && row.snap.State == domain.StatePending {
			it, err := domain.RestoreItem(row.snap)
			if err != nil {
				return nil, err
			}
			out = append(out, VersionedItem{it, row.ver})
		}
	}
	slices.SortFunc(out, func(a, b VersionedItem) int { return int(a.Item.Seq() - b.Item.Seq()) })
	return out, nil
}

func (f fakeItems) HasPending(_ context.Context, b kernel.BranchID) (bool, error) {
	for _, row := range f.db.items {
		if row.snap.Branch == b && row.snap.State == domain.StatePending {
			return true, nil
		}
	}
	return false, nil
}

func (f fakeItems) PendingTurns(ctx context.Context, b kernel.BranchID) ([]VersionedItem, error) {
	all, err := f.Pending(ctx, b)
	return slices.DeleteFunc(all, func(v VersionedItem) bool { return v.Item.Kind() != domain.Turn }), err
}

func (f fakeItems) ForgetBranches(_ context.Context, bs []kernel.BranchID) error {
	maps.DeleteFunc(f.db.items, func(_ domain.ItemID, r itemRow) bool { return slices.Contains(bs, r.snap.Branch) })
	return nil
}

func (f fakeItems) PurgeTerminal(_ context.Context, before time.Time) (int, error) {
	n := len(f.db.items)
	maps.DeleteFunc(f.db.items, func(_ domain.ItemID, r itemRow) bool {
		return r.snap.State != domain.StatePending && r.snap.QueuedAt.Before(before)
	})
	return n - len(f.db.items), nil
}
