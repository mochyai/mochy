package app_test

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

var spaceUUIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type countedTx struct {
	inner app.Transactor
	calls atomic.Int64
}

func (c *countedTx) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	c.calls.Add(1)
	return c.inner.InTx(ctx, fn, opts...)
}

func (c *countedTx) Engine() store.Engine { return c.inner.Engine() }

func TestSpaceID(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		tx := &countedTx{inner: f.db}
		sp := app.NewSpace(tx, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)

		id1, err := sp.SpaceID(f.ctx, user.Owner)
		must(t, err)
		if !spaceUUIDRe.MatchString(id1) {
			t.Fatalf("SpaceID = %q, want canonical UUID v4", id1)
		}
		if got := tx.calls.Load(); got != 1 {
			t.Fatalf("first SpaceID opened %d tx, want 1", got)
		}

		// Second call hits the per-Space immutable cache with zero SQL.
		id2, err := sp.SpaceID(f.ctx, user.Owner)
		must(t, err)
		if id2 != id1 {
			t.Fatalf("cached SpaceID = %q, want %q", id2, id1)
		}
		if got := tx.calls.Load(); got != 1 {
			t.Fatalf("cached SpaceID opened %d total tx, want 1", got)
		}

		// A fresh Space instance reads the same persisted UUID and caches it.
		tx2 := &countedTx{inner: f.db}
		sp2 := app.NewSpace(tx2, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)
		peerID, err := sp2.SpaceID(f.ctx, user.Owner)
		must(t, err)
		if peerID != id1 {
			t.Fatalf("peer SpaceID = %q, want %q", peerID, id1)
		}
		peerID2, err := sp2.SpaceID(f.ctx, user.Owner)
		must(t, err)
		if peerID2 != id1 || tx2.calls.Load() != 1 {
			t.Fatalf("peer cached SpaceID = %q (tx=%d), want %q (tx=1)", peerID2, tx2.calls.Load(), id1)
		}

		// Distinct owners receive distinct UUIDs.
		otherID, err := sp.SpaceID(f.ctx, other.Owner)
		must(t, err)
		if !spaceUUIDRe.MatchString(otherID) || otherID == id1 {
			t.Fatalf("other owner SpaceID = %q (u1=%q)", otherID, id1)
		}
	})
}

// A failed or uncertain commit must not populate the Space cache because
// caching is deferred strictly to tx.OnCommit.
func TestSpaceIDNoCacheOnCommitFault(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		tx := &countedTx{inner: f.db}
		sp := app.NewSpace(tx, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)

		// Rollback fault (commit did not land): cache stays empty.
		ctxFail := f.fault.At(f.ctx, 1, errors.New("rollback fault"), false, nil)
		if _, err := sp.SpaceID(ctxFail, "u-rollback"); err == nil {
			t.Fatal("expected rollback fault error")
		}
		id1, err := sp.SpaceID(f.ctx, "u-rollback")
		must(t, err)
		if !spaceUUIDRe.MatchString(id1) {
			t.Fatalf("SpaceID after rollback = %q", id1)
		}
		if tx.calls.Load() != 2 {
			t.Fatalf("tx count after rollback + retry = %d, want 2", tx.calls.Load())
		}
		// Now cached: third call issues zero SQL.
		id1Cached, err := sp.SpaceID(f.ctx, "u-rollback")
		must(t, err)
		if id1Cached != id1 || tx.calls.Load() != 2 {
			t.Fatalf("after cache = %q (tx=%d), want %q (tx=2)", id1Cached, tx.calls.Load(), id1)
		}

		// Commit-unknown fault (row committed in DB, but OnCommit must not run):
		// cache stays empty, and the retry reads back the exact row that committed.
		ctxUnknown := f.fault.At(f.ctx, 1, errors.New("commit unknown"), true, nil)
		if _, err := sp.SpaceID(ctxUnknown, "u-unknown"); err == nil {
			t.Fatal("expected commit-unknown error")
		}
		id2, err := sp.SpaceID(f.ctx, "u-unknown")
		must(t, err)
		if !spaceUUIDRe.MatchString(id2) {
			t.Fatalf("SpaceID after commit-unknown = %q", id2)
		}
		if tx.calls.Load() != 4 {
			t.Fatalf("tx count after commit-unknown + retry = %d, want 4", tx.calls.Load())
		}
		peer := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)
		peerID, err := peer.SpaceID(f.ctx, "u-unknown")
		must(t, err)
		if peerID != id2 {
			t.Fatalf("peer read = %q, want %q", peerID, id2)
		}
	})
}

// TestSpaceIDConcurrentPG verifies that 16 concurrent goroutines reading an
// owner's SpaceID for the first time converge on the exact same UUID with
// zero conflict errors, both across distinct Space instances (multi-instance)
// and on a single shared Space instance.
func TestSpaceIDConcurrentPG(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	matrix.Run(t, []store.Migrations{filesdata.Migrations(), testMigrations}, func(t *testing.T, db store.DB) {
		f := newFx(t, db, nil)
		const workers = 16

		t.Run("distinct_instances", func(t *testing.T) {
			const owner kernel.OwnerID = "race-distinct"
			spaces := make([]*app.Space, workers)
			for i := range spaces {
				spaces[i] = app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)
			}
			ids := make([]string, workers)
			errs := make([]error, workers)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range workers {
				wg.Go(func() {
					<-start
					ids[i], errs[i] = spaces[i].SpaceID(f.ctx, owner)
				})
			}
			close(start)
			wg.Wait()

			want := ids[0]
			for i := range workers {
				if errs[i] != nil {
					t.Fatalf("worker %d err = %v", i, errs[i])
				}
				if !spaceUUIDRe.MatchString(ids[i]) {
					t.Fatalf("worker %d id = %q, want UUID v4", i, ids[i])
				}
				if ids[i] != want {
					t.Fatalf("worker %d id = %q, want %q", i, ids[i], want)
				}
			}
		})

		t.Run("shared_instance", func(t *testing.T) {
			const owner kernel.OwnerID = "race-shared"
			tx := &countedTx{inner: f.db}
			sp := app.NewSpace(tx, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)
			ids := make([]string, workers)
			errs := make([]error, workers)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range workers {
				wg.Go(func() {
					<-start
					ids[i], errs[i] = sp.SpaceID(f.ctx, owner)
				})
			}
			close(start)
			wg.Wait()

			want := ids[0]
			for i := range workers {
				if errs[i] != nil {
					t.Fatalf("worker %d err = %v", i, errs[i])
				}
				if !spaceUUIDRe.MatchString(ids[i]) {
					t.Fatalf("worker %d id = %q, want UUID v4", i, ids[i])
				}
				if ids[i] != want {
					t.Fatalf("worker %d id = %q, want %q", i, ids[i], want)
				}
			}
			before := tx.calls.Load()
			cached, err := sp.SpaceID(f.ctx, owner)
			must(t, err)
			if cached != want || tx.calls.Load() != before {
				t.Fatalf("post-race cached = %q (tx %d->%d), want %q", cached, before, tx.calls.Load(), want)
			}
		})

		if c := redos.Counts(); c.Total() != 0 {
			t.Errorf("concurrent SpaceID caused transaction redos: %+v", c)
		}
	}, matrix.Wrap(redos.Wrap))
}
