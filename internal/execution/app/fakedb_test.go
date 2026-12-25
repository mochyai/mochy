package app

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type execRow struct {
	snap    domain.Snapshot
	version Version
	handle  []byte
}

type stopKey struct {
	owner kernel.OwnerID
	id    kernel.ExecID
}

type streamRow struct {
	fence  string
	chunks []domain.Chunk
}

type leaseRow struct {
	gen  int64
	held bool
}

// fakeState is everything one fake Tx can change; Do works on a copy and
// installs it only on success, so a failed fn rolls back.
type fakeState struct {
	execs   map[kernel.ExecID]execRow
	stops   map[stopKey]domain.EarlyStop
	streams map[kernel.ExecID]streamRow
	leases  map[string]leaseRow
	voided  []workdomain.ItemID
	woken   []workdomain.ItemID
	wokenAt []time.Time
	wakeErr error // what WakeTx returns; nothing is woken then
	started map[workdomain.ItemID]bool
	facts   []domain.ExecutionEnded
}

func (s *fakeState) clone() *fakeState {
	c := &fakeState{
		execs: maps.Clone(s.execs), stops: maps.Clone(s.stops),
		streams: map[kernel.ExecID]streamRow{},
		leases:  maps.Clone(s.leases),
		voided:  slices.Clone(s.voided), woken: slices.Clone(s.woken), wokenAt: slices.Clone(s.wokenAt), wakeErr: s.wakeErr,
		started: maps.Clone(s.started), facts: slices.Clone(s.facts),
	}
	for k, v := range s.streams {
		c.streams[k] = streamRow{fence: v.fence, chunks: slices.Clone(v.chunks)}
	}
	return c
}

// fakeDB is a Transactor: one InTx at a time, no retry of its own (the
// Service retries a lost CAS); bind is its Binder. Do is the tests' own
// shorthand, retrying as the Service does.
type fakeDB struct {
	mu    sync.Mutex
	st    *fakeState
	tail  *fakeTail
	fails int // Do calls left that fail with errInjected after fn
	early int // Do calls left that fail with errInjected before fn, as a failing first read
	lost  int // Do calls left that commit but report ErrCommitUnknown
	// onSave, when set, runs in the Tx before each execution row is saved.
	onSave func(kernel.ExecID)
	// onAppend, when set, runs in Stream.Append before writing chunks.
	onAppend func(kernel.ExecID)
	// hinted, when set, runs once after the next writing commit's Hints
	// went out and before its OnCommit callbacks.
	hinted func()
	heads  atomic.Int64 // stream Head reads
	ranges atomic.Int64 // stream ReadRange reads
}

var errInjected = errors.New("injected commit failure")

func newFakeDB() *fakeDB {
	return &fakeDB{
		st: &fakeState{
			execs: map[kernel.ExecID]execRow{}, stops: map[stopKey]domain.EarlyStop{},
			streams: map[kernel.ExecID]streamRow{},
			leases:  map[string]leaseRow{},
		},
		tail: newFakeTail(),
	}
}

func (db *fakeDB) Do(ctx context.Context, fn func(u Unit) error) error {
	return db.doAs(fn, false)
}

// flushDo is Do as the batcher's flush, whose commit wakes own readers
// (Tail.SubscribeStream).
func (db *fakeDB) flushDo(fn func(u Unit) error) error { return db.doAs(fn, true) }

func (db *fakeDB) doAs(fn func(u Unit) error, flush bool) error {
	var err error
	for range 4 {
		if err = db.onceAs(fn, flush); !errors.Is(err, ErrConflict) && !errors.Is(err, store.ErrSeqConflict) {
			return err
		}
	}
	return err
}

func (db *fakeDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	return db.once(func(u Unit) error { return fn(ctx, u.Tx()) })
}

func (db *fakeDB) bind(tx store.Tx) Unit { return tx.(fakeTx).u }

func (db *fakeDB) once(fn func(u Unit) error) error { return db.onceAs(fn, false) }

func (db *fakeDB) onceAs(fn func(u Unit) error, flush bool) error {
	db.mu.Lock()
	if db.early > 0 {
		db.early--
		db.mu.Unlock()
		return errInjected
	}
	u := &fakeUnit{st: db.st.clone(), heads: &db.heads, ranges: &db.ranges, done: make(chan struct{}), onSave: db.onSave, onAppend: db.onAppend}
	defer close(u.done)
	err := fn(u)
	if err == nil && db.fails > 0 {
		db.fails--
		err = errInjected
	}
	// Stores hint only on writes; a read-only Tx wakes no follower.
	wrote := err == nil && !reflect.DeepEqual(db.st, u.st)
	if err == nil {
		db.st = u.st
	}
	if err == nil && db.lost > 0 {
		db.lost--
		err = store.ErrCommitUnknown
	}
	var hinted func()
	if wrote && err == nil {
		hinted, db.hinted = db.hinted, nil
	}
	db.mu.Unlock()
	if err != nil {
		return err
	}
	// As the store's afterCommit: the Hints go out before the callbacks.
	if wrote {
		db.tail.notify(flush)
	}
	if hinted != nil {
		hinted()
	}
	for _, f := range u.commit {
		f()
	}
	return nil
}

// view reads the committed state.
func (db *fakeDB) view(f func(st *fakeState)) {
	db.mu.Lock()
	defer db.mu.Unlock()
	f(db.st)
}

// expire lets another holder Acquire key, as the DB clock would.
func (db *fakeDB) expire(key string) {
	db.view(func(st *fakeState) {
		l := st.leases[key]
		l.held = false
		st.leases[key] = l
	})
}

type fakeTx struct {
	store.TxSeal
	u *fakeUnit
}

func (t fakeTx) OnCommit(fn func())    { t.u.OnCommit(fn) }
func (t fakeTx) Done() <-chan struct{} { return t.u.done }

type fakeUnit struct {
	st       *fakeState
	commit   []func()
	heads    *atomic.Int64
	ranges   *atomic.Int64
	done     chan struct{} // closed when once returns, as a Tx's Done
	onSave   func(kernel.ExecID)
	onAppend func(kernel.ExecID)
}

func (u *fakeUnit) Executions() ExecutionRepo { return fakeExecs{u} }
func (u *fakeUnit) EarlyStops() EarlyStopRepo { return fakeStops{u} }
func (u *fakeUnit) Stream() StreamLog         { return fakeStream{u} }
func (u *fakeUnit) Purges() PurgeStore        { return fakePurges{u} }

// Runs: the fake keeps no run rows; execution/app's own tests start no run.
func (u *fakeUnit) Runs() RunRepo     { return nil }
func (u *fakeUnit) Tx() store.Tx      { return fakeTx{u: u} }
func (u *fakeUnit) OnCommit(f func()) { u.commit = append(u.commit, f) }

type fakePurges struct{ u *fakeUnit }

func (p fakePurges) PurgeStreams(_ context.Context, endedBefore time.Time, limit int) (int, error) {
	n := 0
	for id, r := range p.u.st.execs {
		_, hasStream := p.u.st.streams[id]
		ended := r.snap.State == domain.StateEnded || r.snap.State == domain.StateDelivered
		if n == limit || !hasStream || !ended || r.snap.EndedAt.After(endedBefore) {
			continue
		}
		delete(p.u.st.streams, id)
		n++
	}
	return n, nil
}

func (p fakePurges) PurgeBranches(context.Context, []kernel.BranchID) (int, error) { return 0, nil }

// PurgeStops: the fake keeps no stop dates; the age rule is data's.
func (p fakePurges) PurgeStops(context.Context, time.Duration, int) (int, error) { return 0, nil }
