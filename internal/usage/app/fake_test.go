package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

type stored struct {
	snap domain.Snapshot
	ver  int64
}

type rollupRow struct {
	c   domain.Counts
	tok domain.Tokens
}

// fakeDB is an in-memory Transactor, Repos, Records, Rollups and Views.
// InTx rolls every write back when fn fails and, like store.DB, refuses a
// Tx whose Fenced refs have moved in gens. The before* hooks run once,
// simulating a concurrent commit just before the next write. lostAck makes
// the next fenced commit land but report ErrCommitUnknown, which InTx
// redoes as the store's redo rule does.
type fakeDB struct {
	gens         map[string]int64
	lostAck      bool
	runs         int
	recs         map[domain.RequestID]stored
	rows         map[domain.RollupKey]rollupRow
	applies      int
	txApplies    int
	beforeSave   func(*fakeDB)
	beforeInsert func(*fakeDB)
	insertErr    error
	txErrs       []error // errors returned before executing fn, one per InTx call
	// balances are by owner/channel; balanceErr fails every read.
	balances   map[string]int64
	balanceErr error
}

func newFakeDB() *fakeDB {
	return &fakeDB{gens: map[string]int64{}, recs: map[domain.RequestID]stored{}, rows: map[domain.RollupKey]rollupRow{},
		balances: map[string]int64{}}
}

// fakeTx is the handle fakeDB's InTx hands out.
type fakeTx struct{ store.TxSeal }

func (fakeTx) OnCommit(func())       {}
func (fakeTx) Done() <-chan struct{} { return nil }

// bind is fakeDB's Binder: every Tx sees the one in-memory state.
func (db *fakeDB) bind(store.Tx) Repos { return db }

func (db *fakeDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	if len(db.txErrs) > 0 {
		err := db.txErrs[0]
		db.txErrs = db.txErrs[1:]
		db.runs++
		return err
	}
	fences := store.FencesOf(opts)
	for _, ref := range fences {
		if db.gens[ref.Key] != ref.Gen {
			return fmt.Errorf("%w: fake", store.ErrLeaseLost)
		}
	}
	if err := db.run(ctx, fn); err != nil {
		return err
	}
	if db.lostAck && len(fences) > 0 {
		db.lostAck = false
		return db.run(ctx, fn) // committed, acknowledgement lost: redo
	}
	return nil
}

func (db *fakeDB) run(ctx context.Context, fn func(context.Context, store.Tx) error) error {
	recs, rows, bals := maps.Clone(db.recs), maps.Clone(db.rows), maps.Clone(db.balances)
	db.txApplies = 0
	db.runs++
	if err := fn(ctx, fakeTx{}); err != nil {
		db.recs, db.rows, db.balances = recs, rows, bals
		return err
	}
	return nil
}

func (db *fakeDB) Records() Records   { return db }
func (db *fakeDB) Rollups() Rollups   { return db }
func (db *fakeDB) Balances() Balances { return fakeBalances{db} }

type fakeBalances struct{ db *fakeDB }

func (b fakeBalances) Admit(_ context.Context, owner kernel.OwnerID, channel string, grant int64) (int64, error) {
	if b.db.balanceErr != nil {
		return 0, b.db.balanceErr
	}
	k := string(owner) + "/" + channel
	if v, ok := b.db.balances[k]; ok {
		return v, nil
	}
	b.db.balances[k] = grant
	return grant, nil
}

func (b fakeBalances) Lock(_ context.Context, owner kernel.OwnerID, channel string) (int64, error) {
	if b.db.balanceErr != nil {
		return 0, b.db.balanceErr
	}
	v, ok := b.db.balances[string(owner)+"/"+channel]
	if !ok {
		return 0, store.ErrNotFound
	}
	return v, nil
}

func (b fakeBalances) Charge(_ context.Context, owner kernel.OwnerID, channel string, micro int64) error {
	k := string(owner) + "/" + channel
	if _, ok := b.db.balances[k]; ok {
		b.db.balances[k] -= micro
	}
	return nil
}

func (db *fakeDB) Get(_ context.Context, id domain.RequestID) (*domain.UsageRecord, int64, error) {
	s, ok := db.recs[id]
	if !ok {
		return nil, 0, nil
	}
	r, err := domain.Restore(s.snap)
	return r, s.ver, err
}

func (db *fakeDB) Insert(_ context.Context, r *domain.UsageRecord) error {
	if h := db.beforeInsert; h != nil {
		db.beforeInsert = nil
		h(db)
	}
	if db.insertErr != nil {
		err := db.insertErr
		db.insertErr = nil
		return err
	}
	if _, ok := db.recs[r.ID()]; ok {
		return ErrExists
	}
	db.recs[r.ID()] = stored{r.Snapshot(), 1}
	return nil
}

func (db *fakeDB) Save(_ context.Context, r *domain.UsageRecord, ver int64) error {
	if h := db.beforeSave; h != nil {
		db.beforeSave = nil
		h(db)
	}
	s, ok := db.recs[r.ID()]
	if !ok || s.ver != ver {
		return fmt.Errorf("%w: fake", store.ErrVersionConflict)
	}
	db.recs[r.ID()] = stored{r.Snapshot(), ver + 1}
	return nil
}

func (db *fakeDB) OpenByAttempt(_ context.Context, a domain.AttemptID) ([]Versioned, error) {
	var out []Versioned
	for _, id := range slices.Sorted(maps.Keys(db.recs)) {
		s := db.recs[id]
		if s.snap.Status == domain.StatusOpen && s.snap.Attribution.AttemptID == a {
			r, err := domain.Restore(s.snap)
			if err != nil {
				return nil, err
			}
			out = append(out, Versioned{r, s.ver})
		}
	}
	return out, nil
}

var errTwoApplies = errors.New("fake: Apply called twice in one Tx")

func (db *fakeDB) Apply(_ context.Context, ds []domain.RollupDelta) error {
	if db.txApplies++; db.txApplies > 1 {
		return errTwoApplies
	}
	db.applies++
	db.add(ds)
	return nil
}

// interruptStored commits an Interrupt of id as a concurrent hook would.
func (db *fakeDB) interruptStored(id domain.RequestID) {
	s := db.recs[id]
	r, _ := domain.Restore(s.snap)
	ch, _, _ := r.Interrupt(r.Attribution().AttemptID, time.Time{})
	db.recs[id] = stored{r.Snapshot(), s.ver + 1}
	db.add(domain.RollupDeltas(ch.Transition))
}

func (db *fakeDB) add(ds []domain.RollupDelta) {
	for _, d := range ds {
		r := db.rows[d.Key]
		db.rows[d.Key] = rollupRow{r.c.Add(d.Counts), r.tok.Add(d.Tokens)}
	}
}

func (fakeBalances) Credit(context.Context, domain.CreditSpec, time.Time) (CreditResult, error) {
	panic("unexpected credit")
}
