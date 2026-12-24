package data_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	syncatomic "sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// stormModel is what the storm's workers have seen commit, for the checks
// afterwards. Every change to it follows a commit that returned nil.
type stormModel struct {
	mu        sync.Mutex
	order     []kernel.BranchID // every branch ever created, in creation order
	nodes     map[kernel.BranchID][]kernel.NodeID
	parent    map[kernel.BranchID]kernel.BranchID
	tombstone map[kernel.BranchID]bool
	locks     map[kernel.BranchID]*sync.Mutex // one append at a time per branch, as a writer lease has
	races     int
}

func (m *stormModel) add(b, parent kernel.BranchID, nodes ...kernel.NodeID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.order = append(m.order, b)
	m.nodes[b] = append([]kernel.NodeID(nil), nodes...)
	m.parent[b] = parent
	m.locks[b] = &sync.Mutex{}
}

// pick is a branch for a worker to act on: mostly a live one, so operations
// land, and now and then any branch ever created, so the refusals of a
// deleted one are exercised too.
func (m *stormModel) pick(rng *rand.Rand) kernel.BranchID {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rng.IntN(10) > 0 {
		var live []kernel.BranchID
		for _, b := range m.order {
			if !m.tombstone[b] {
				live = append(live, b)
			}
		}
		if len(live) > 0 {
			return live[rng.IntN(len(live))]
		}
	}
	return m.order[rng.IntN(len(m.order))]
}

// snapshot is the branches and their state when it is taken.
func (m *stormModel) snapshot() (order []kernel.BranchID, dead map[kernel.BranchID]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dead = make(map[kernel.BranchID]bool, len(m.tombstone))
	for b := range m.tombstone {
		dead[b] = true
	}
	return append([]kernel.BranchID(nil), m.order...), dead
}

// Fifty workers fork, append to and delete the branches of one tree, five
// hundred operations in all, against PG. Whatever order the commits land
// in, afterwards every branch's log is contiguous and holds exactly the
// nodes whose appends returned nil, the parent links are a forest, a
// branch's child epoch counts its children (every fork moved it once), exactly
// the branches the deletes reported are tombstoned, and no operation that
// began after a branch was reported deleted succeeded on it. No operation may
// be redone for a deadlock: the locks of fork, append and delete are taken in
// one order. The workers rarely land a fork between a delete's read and its
// tombstones, so the fence that turns that into ErrForkRace is
// TestForkDeleteInterleavePG's, which orders the two. PG only.
func TestForkDeleteAppendStormPG(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("needs concurrent writers")
		}
		f := newFixture(db, "storm")
		tree, main, keep := f.tree("t"), f.branch("main"), f.branch("keep")
		first := f.grow(t, tree, main, "m1", "m2", "m3")
		f.fork(t, main, first[0], keep)
		l := f.acquire(t, keep)
		kept := f.node("keep1")
		if _, err := f.append(keep, 1, &l, user(kept, "k")); err != nil {
			t.Fatal(err)
		}
		f.release(t, l)

		m := &stormModel{nodes: map[kernel.BranchID][]kernel.NodeID{}, parent: map[kernel.BranchID]kernel.BranchID{},
			tombstone: map[kernel.BranchID]bool{}, locks: map[kernel.BranchID]*sync.Mutex{}}
		m.add(main, "", first...)
		m.add(keep, main, kept)
		var seq syncatomic.Int64
		counts := map[string]*syncatomic.Int64{"append": {}, "fork": {}, "delete": {}, "refused": {}}

		const workers, ops = 50, 10
		var wg sync.WaitGroup
		for w := range workers {
			wg.Go(func() {
				rng := rand.New(rand.NewPCG(uint64(w), 1))
				for range ops {
					b := m.pick(rng)
					var op string
					var err error
					switch n := rng.IntN(10); {
					case n < 4:
						op, err = "append", f.stormAppend(m, b, f.node(fmt.Sprintf("s%d", seq.Add(1))))
					case n < 8:
						op, err = "fork", f.stormFork(m, b, rng, f.branch(fmt.Sprintf("c%d", seq.Add(1))))
					default:
						op, err = "delete", f.stormDelete(m, b, keep)
					}
					switch {
					case err == nil:
						counts[op].Add(1)
					case tolerated(err):
						counts["refused"].Add(1)
					default:
						t.Errorf("%s of %s: %v", op, b, err)
					}
				}
			})
		}
		wg.Wait()
		t.Logf("committed %d appends, %d forks, %d deletes; %d refused; %d fork races retried; redos %+v",
			counts["append"].Load(), counts["fork"].Load(), counts["delete"].Load(), counts["refused"].Load(), m.races, redos.Counts())
		if c := redos.Counts(); c.Total() != 0 {
			t.Errorf("an operation was redone: %+v, want none", c)
		}
		f.checkStorm(t, m)
	}, matrix.Wrap(redos.Wrap))
}

// tolerated is what a worker is told when the tree changed under it: the
// branch is gone, or the node it meant to fork at is on no path now.
func tolerated(err error) bool {
	return errors.Is(err, domain.ErrBranchDeleted) || errors.Is(err, domain.ErrBranchNotFound) ||
		errors.Is(err, domain.ErrTreeDeleted) || errors.Is(err, domain.ErrTreeNotFound) ||
		errors.Is(err, domain.ErrForkPointInvalid)
}

func (f *fixture) stormAppend(m *stormModel, b kernel.BranchID, n kernel.NodeID) error {
	m.mu.Lock()
	lock := m.locks[b]
	m.mu.Unlock()
	lock.Lock()
	defer lock.Unlock()
	_, deadBefore := m.snapshot()
	ctx := context.Background()
	held, done := f.db.Process().Hold(ctx, kernel.WriterKey(b))
	defer done()
	err := f.atomic().Do(held, func(r app.Repos) error {
		lease, err := r.Leases().Acquire(held, kernel.WriterKey(b))
		if err != nil {
			return err
		}
		v, err := r.Branches().WriteView(held, b)
		if err != nil {
			return err
		}
		if _, _, err := app.NewAppendEntries().Do(held, r, b, v.Head, &lease, []wire.Entry{user(n, "x")}); err != nil {
			return err
		}
		return r.Leases().Release(held, lease)
	})
	if err != nil {
		return err
	}
	if deadBefore[b] {
		return fmt.Errorf("append to %s succeeded after the branch was reported deleted", b)
	}
	m.mu.Lock()
	m.nodes[b] = append(m.nodes[b], n)
	m.mu.Unlock()
	return nil
}

func (f *fixture) stormFork(m *stormModel, parent kernel.BranchID, rng *rand.Rand, child kernel.BranchID) error {
	m.mu.Lock()
	ns := m.nodes[parent]
	m.mu.Unlock()
	if len(ns) == 0 {
		return domain.ErrForkPointInvalid
	}
	at := ns[rng.IntN(len(ns))]
	_, deadBefore := m.snapshot()
	err := f.atomic().Do(context.Background(), func(r app.Repos) error {
		_, _, err := app.NewForkBranch().Do(context.Background(), r, app.ForkInput{Owner: "owner", Parent: parent, At: at,
			Kind: wire.BranchUser, Child: child, Run: "run", Time: t0})
		return err
	})
	if err != nil {
		return err
	}
	if deadBefore[parent] {
		return fmt.Errorf("fork of %s succeeded after the branch was reported deleted", parent)
	}
	m.add(child, parent)
	return nil
}

// stormDelete deletes b, as a caller does: a fork that raced it is a rerun.
func (f *fixture) stormDelete(m *stormModel, b, keep kernel.BranchID) error {
	if b == keep {
		return domain.ErrBranchDeleted
	}
	ctx := context.Background()
	var del app.Deletion
	for range 200 {
		err := f.atomic().Do(ctx, func(r app.Repos) (err error) {
			_, del, err = deleteIn(ctx, r, b, nil)
			return err
		})
		if errors.Is(err, app.ErrForkRace) {
			m.mu.Lock()
			m.races++
			m.mu.Unlock()
			continue
		}
		if err != nil {
			return err
		}
		m.mu.Lock()
		for _, x := range del.Branches {
			m.tombstone[x] = true
		}
		m.mu.Unlock()
		return nil
	}
	return errors.New("delete lost 200 races to forks")
}

// checkStorm reads the store back and compares it with what committed.
func (f *fixture) checkStorm(t *testing.T, m *stormModel) {
	t.Helper()
	type row struct {
		parent        string
		head, epoch   int64
		deleted       bool
		logs, maxSeq  int64
		nodes, childN int64
	}
	rows := map[kernel.BranchID]*row{}
	err := f.db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)
		rs, err := q.Query(`SELECT b.id, b.parent, b.head, b.child_epoch, b.deleted,
				(SELECT COUNT(*) FROM conv_log l WHERE l.key = b.id),
				(SELECT COALESCE(MAX(l.seq), 0) FROM conv_log l WHERE l.key = b.id),
				(SELECT COUNT(*) FROM conv_log l WHERE l.key = b.id AND l.type = 'node'),
				(SELECT COUNT(*) FROM conv_branches c WHERE c.parent = b.id)
			FROM conv_branches b WHERE b.tree = ?`, string(f.tree("t")))
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var id string
			r := &row{}
			if err := rs.Scan(&id, &r.parent, &r.head, &r.epoch, &r.deleted, &r.logs, &r.maxSeq, &r.nodes, &r.childN); err != nil {
				return err
			}
			rows[kernel.BranchID(id)] = r
		}
		return rs.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(rows) != len(m.order) {
		t.Errorf("%d branch rows, %d branches committed", len(rows), len(m.order))
	}
	for _, b := range m.order {
		r, ok := rows[b]
		if !ok {
			t.Errorf("%s committed but has no row", b)
			continue
		}
		if r.logs != r.head || r.maxSeq != r.head {
			t.Errorf("%s: head %d, %d log entries, last seq %d: the log is not contiguous", b, r.head, r.logs, r.maxSeq)
		}
		if want := int64(len(m.nodes[b])); r.nodes != want {
			t.Errorf("%s: %d nodes in the log, %d appends committed (a write was lost or doubled)", b, r.nodes, want)
		}
		if r.epoch != r.childN {
			t.Errorf("%s: child epoch %d, %d children: a fork did not move the epoch, or moved it twice", b, r.epoch, r.childN)
		}
		if r.deleted != m.tombstone[b] {
			t.Errorf("%s: deleted %v in the store, %v by the deletes that returned", b, r.deleted, m.tombstone[b])
		}
		want := m.parent[b]
		if kernel.BranchID(r.parent) != want {
			t.Errorf("%s: parent %q, want %q", b, r.parent, want)
		}
		for x, steps := b, 0; x != ""; steps++ {
			if steps > len(rows) {
				t.Errorf("%s: the parent links loop", b)
				break
			}
			p, ok := rows[x]
			if !ok {
				t.Errorf("%s: ancestor %s has no row", b, x)
				break
			}
			x = kernel.BranchID(p.parent)
		}
	}
}
