package app

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

// errLeaseLost stands in for store.ErrLeaseLost.
var errLeaseLost = errors.New("fake: lease lost")

type fbranch struct {
	row     domain.BranchRow
	view    domain.WriteView
	log     []wire.RawEntry
	epoch   int64
	deleted bool
	// lastAt is the branch's last log event, for Recent. The fake has no
	// clock: a genesis is its row's time, an append the row's time plus a
	// counter that follows the writes' order.
	lastAt time.Time
}

type flease struct {
	gen    int64
	holder string
	held   bool
}

type fnode struct {
	ref    wire.NodeRef
	closed bool
	no     int64
	role   wire.Role
}

type state struct {
	trees     map[kernel.TreeID]domain.Tree
	branches  map[kernel.BranchID]fbranch
	nodes     map[kernel.NodeID]fnode
	metas     map[kernel.BranchID]domain.MetaSnapshot
	leases    map[string]flease
	imports   map[[3]string]domain.ImportReceipt
	quota     map[kernel.OwnerID]fquota
	snapshots map[string]wire.ToolSnapshot
	facts     []wire.Fact
	lastNo    int64
	lastEvent int64
}

type fquota struct {
	started time.Time
	used    int
}

func (s state) clone() state {
	return state{trees: maps.Clone(s.trees), branches: maps.Clone(s.branches), nodes: maps.Clone(s.nodes),
		metas: maps.Clone(s.metas), leases: maps.Clone(s.leases), imports: maps.Clone(s.imports),
		quota: maps.Clone(s.quota), snapshots: maps.Clone(s.snapshots), facts: s.facts[:len(s.facts):len(s.facts)], lastNo: s.lastNo,
		lastEvent: s.lastEvent}
}

// fake is an in-memory store: Do copies the state, runs fn on the copy
// and keeps it only when fn succeeds.
type fake struct {
	mu sync.Mutex
	st state
	// Injected failures, consumed one per call.
	metaConflicts int
	forkRaces     int
	failAppends   map[int]error
	appends       int
	// views counts WriteView reads, lastNodeAt LastNodeAt reads.
	views      int
	lastNodeAt int
}

func newFake() *fake {
	return &fake{st: state{trees: map[kernel.TreeID]domain.Tree{}, branches: map[kernel.BranchID]fbranch{},
		nodes: map[kernel.NodeID]fnode{}, metas: map[kernel.BranchID]domain.MetaSnapshot{},
		leases: map[string]flease{}, imports: map[[3]string]domain.ImportReceipt{},
		quota: map[kernel.OwnerID]fquota{}, snapshots: map[string]wire.ToolSnapshot{}}, failAppends: map[int]error{}}
}

func (f *fake) Do(ctx context.Context, fn func(Repos) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	tx := &repos{f: f, st: f.st.clone()}
	if err := fn(tx); err != nil {
		return err
	}
	f.st = tx.st
	return nil
}

// fakeTx is the store.Tx InTx hands out: the Repos of the copy.
type fakeTx struct {
	store.TxSeal
	r *repos
}

func (fakeTx) OnCommit(func())       {}
func (fakeTx) Done() <-chan struct{} { return nil }

// InTx is Do as a Transactor; deps binds its Tx. The fake records its
// facts itself, so the Listing stays empty and needs no activity store.
func (f *fake) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	return f.Do(ctx, func(r Repos) error { return fn(ctx, fakeTx{r: r.(*repos)}) })
}

func (f *fake) deps(c kernel.Clock) Deps {
	return Deps{Tx: f, Bind: func(tx store.Tx, _ FactSink) Repos { return tx.(fakeTx).r }, Clock: c}
}

// read runs fn on the committed state without a Tx.
func (f *fake) read() *repos { return &repos{f: f, st: f.st} }

func (f *fake) facts() []wire.Fact {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st.facts
}

type repos struct {
	f  *fake
	st state
}

func (r *repos) Trees() TreeRepo          { return trees{r} }
func (r *repos) Branches() BranchRepo     { return branches{r} }
func (r *repos) Metas() MetaRepo          { return metas{r} }
func (r *repos) Leases() WriterLeases     { return leases{r} }
func (r *repos) Imports() ImportRepo      { return imports{r} }
func (r *repos) Purges() PurgeRepo        { return nil }
func (r *repos) Snapshots() SnapshotRepo  { return snapshots{r} }
func (r *repos) Snapshot() store.Snapshot { return nil }
func (r *repos) Facts() FactSink          { return facts{r} }

type snapshots struct{ *repos }

func (r snapshots) Put(_ context.Context, snaps []wire.ToolSnapshot, _ time.Time) error {
	for _, s := range snaps {
		if _, exists := r.st.snapshots[s.Hash]; !exists {
			r.st.snapshots[s.Hash] = s
		}
	}
	return nil
}

func (r snapshots) Get(_ context.Context, hashes []string) (map[string]wire.ToolSnapshot, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	out := make(map[string]wire.ToolSnapshot, len(hashes))
	for _, h := range hashes {
		if s, ok := r.st.snapshots[h]; ok {
			out[h] = s
		}
	}
	return out, nil
}

type trees struct{ *repos }

func (r trees) Get(_ context.Context, id kernel.TreeID) (domain.Tree, error) {
	t, ok := r.st.trees[id]
	if !ok || t.Deleted() {
		return domain.Tree{}, domain.ErrTreeNotFound
	}
	return t, nil
}

func (r trees) LockOf(context.Context, kernel.BranchID) error { return nil }

func (r trees) Insert(_ context.Context, t domain.Tree) (bool, error) {
	if _, ok := r.st.trees[t.ID()]; ok {
		return false, nil
	}
	r.st.trees[t.ID()] = t
	return true, nil
}

// MarkDeleted drops the tree's import receipts and keeps its row, so its id
// stays taken as in the SQL store.
func (r trees) MarkDeleted(_ context.Context, id kernel.TreeID, at time.Time) error {
	if t, ok := r.st.trees[id]; ok {
		if _, err := t.Delete(at); err != nil && !errors.Is(err, domain.ErrTreeDeleted) {
			return err
		}
		r.st.trees[id] = t
	}
	for k, rc := range r.st.imports {
		if rc.Tree == id {
			delete(r.st.imports, k)
		}
	}
	return nil
}

// imports keeps receipts by (owner, source, key) and one counter per owner.
type imports struct{ *repos }

func receiptKey(owner kernel.OwnerID, source, key string) [3]string {
	return [3]string{string(owner), source, key}
}

func (r imports) Find(_ context.Context, owner kernel.OwnerID, source, key string) (domain.ImportReceipt, bool, error) {
	rc, ok := r.st.imports[receiptKey(owner, source, key)]
	return rc, ok, nil
}

func (r imports) Insert(_ context.Context, rc domain.ImportReceipt) (bool, error) {
	k := receiptKey(rc.Owner, rc.Key.Source(), rc.Key.Key())
	if _, ok := r.st.imports[k]; ok {
		return false, nil
	}
	r.st.imports[k] = rc
	return true, nil
}

func (r imports) Take(_ context.Context, owner kernel.OwnerID, now time.Time, window time.Duration, limit int) (bool, error) {
	q, ok := r.st.quota[owner]
	switch {
	case !ok || !q.started.After(now.Add(-window)):
		q = fquota{started: now, used: 1}
	case q.used < limit:
		q.used++
	default:
		return false, nil
	}
	r.st.quota[owner] = q
	return true, nil
}
