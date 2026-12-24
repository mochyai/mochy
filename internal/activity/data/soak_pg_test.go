package data_test

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

const (
	soakEnv     = "MOCHY_ACTIVITY_SOAK"
	soakTrees   = 200
	soakWriters = 4
	soakReaders = 50
)

// soakWindow is how long the writers run: a minute in the nightly, shorter
// only when someone asks for a smoke run through the environment.
func soakWindow(t *testing.T) time.Duration {
	t.Helper()
	v := os.Getenv(soakEnv + "_SECONDS")
	if v == "" {
		return time.Minute
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		t.Fatalf("%s_SECONDS=%q: %v", soakEnv, v, err)
	}
	return d
}

// A feed under a sustained workload stays exact: four writers commit to two
// hundred trees for the window while fifty clients follow, a third of each
// client's sessions stalling like a hidden page and the rest reconnecting
// like a reloaded one. When the writers stop, one resync is enough for
// every live client to hold the store's final version of every tree —
// nothing behind, nothing invented.
//
// PG only: the point is concurrent writers and commit-order notifications;
// SQLite's one writer and in-process bus cannot show either.
func TestEveryLiveFollowerReachesTheFinalSnapshot(t *testing.T) {
	t.Parallel()
	if os.Getenv(soakEnv) != "1" {
		t.Skipf("%s=1 runs the activity feed soak", soakEnv)
	}
	window := soakWindow(t)
	matrix.Run(t, []store.Migrations{activitydata.Migrations()}, func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("the soak needs concurrent writers and cross-process NOTIFY")
		}
		soakFeed(t, db, window)
	})
}

type soakTree struct {
	tree   kernel.TreeID
	branch kernel.BranchID
}

// soakFollower is one client's last known version of each tree.
type soakFollower struct {
	mu   sync.Mutex
	seen map[kernel.TreeID]kernel.Seq
}

func (f *soakFollower) take(fr app.Frame) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case fr.Snapshot != nil:
		f.seen = map[kernel.TreeID]kernel.Seq{}
		for _, v := range fr.Snapshot.Trees {
			f.seen[v.Tree] = v.Version
		}
	case fr.Trees != nil:
		for _, v := range fr.Trees {
			if v.Deleted {
				delete(f.seen, v.Tree)
				continue
			}
			f.seen[v.Tree] = v.Version
		}
	}
}

func (f *soakFollower) versions() map[kernel.TreeID]kernel.Seq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.seen)
}

func soakFeed(t *testing.T, db store.DB, window time.Duration) {
	st := activitydata.New(db)
	apply := app.NewApply()
	write := func(fs ...domain.Fact) error {
		return db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			return apply.Do(ctx, st.Bind(tx), fs)
		})
	}
	trees := make([]soakTree, soakTrees)
	forks, starts := make([]domain.Fact, 0, soakTrees), make([]domain.Fact, 0, soakTrees)
	for i := range trees {
		trees[i] = soakTree{
			tree:   kernel.TreeID(fmt.Sprintf("soak-tree-%03d", i)),
			branch: kernel.BranchID(fmt.Sprintf("soak-branch-%03d", i)),
		}
		tr := trees[i]
		forks = append(forks, domain.BranchForked{Branch: tr.branch, Owner: "alice", Tree: tr.tree,
			Origin: domain.OriginUser, At: t0})
		starts = append(starts, domain.MessageCommitted{Branch: tr.branch, Head: 1, At: t0,
			Nodes: []wire.CommittedNode{{No: 1, Role: "user", Visible: true, Preview: "start"}}})
	}
	if err := write(forks...); err != nil {
		t.Fatal(err)
	}
	if err := write(starts...); err != nil {
		t.Fatal(err)
	}

	feed := app.NewFollowFeed(st, st, realClock{}, app.DefaultCoalesce)
	followers := make([]*soakFollower, soakReaders)
	ctx, cancel := context.WithCancel(t.Context())
	var readers sync.WaitGroup
	for i := range followers {
		followers[i] = &soakFollower{seen: map[kernel.TreeID]kernel.Seq{}}
		readers.Go(func() { followFor(ctx, feed, i, followers[i]) })
	}

	stop := make(chan struct{})
	errs := make(chan error, soakWriters)
	var writers sync.WaitGroup
	for w := range soakWriters {
		writers.Go(func() { soakWrite(ctx, stop, errs, w, trees, write) })
	}
	timer := time.NewTimer(window)
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	timer.Stop()
	close(stop)
	writers.Wait()
	select {
	case err := <-errs:
		cancel()
		readers.Wait()
		t.Fatal(err)
	default:
	}

	res, err := app.NewGetList(st).Do(t.Context(), alice)
	if err != nil {
		cancel()
		readers.Wait()
		t.Fatal(err)
	}
	final := make(map[kernel.TreeID]kernel.Seq, len(res.Trees))
	for _, v := range res.Trees {
		final[v.Tree] = v.Version
	}
	// A reconnect resyncs the feed: it compares every tree it has seen with
	// the store's versions and sends the ones it is behind on.
	killListeners(t, db)
	testkit.EventuallyNoError(t, "every follower holds the final tree versions", 30*time.Second, func() error {
		for i, f := range followers {
			if got := f.versions(); !maps.Equal(got, final) {
				return fmt.Errorf("follower %d holds %d of %d trees at %v, want %v", i, len(got), len(final),
					versionsOf(got), versionsOf(final))
			}
		}
		return nil
	})
	cancel()
	readers.Wait()
}

// soakWrite commits to the writer's own shares of the trees until stop, one
// message per Tx, so every tree's version rises under its own row lock.
func soakWrite(ctx context.Context, stop <-chan struct{}, errs chan<- error, w int, trees []soakTree,
	write func(...domain.Fact) error) {
	var owned []soakTree
	for i := w; i < len(trees); i += soakWriters {
		owned = append(owned, trees[i])
	}
	head := make(map[kernel.TreeID]kernel.Seq, len(owned))
	no := make(map[kernel.TreeID]int64, len(owned))
	for tr := range owned { // every tree starts with the setup's first message
		head[owned[tr].tree], no[owned[tr].tree] = 1, 1
	}
	for n := 0; ; n++ {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		default:
		}
		tr := owned[n%len(owned)]
		head[tr.tree]++
		no[tr.tree]++
		err := write(domain.MessageCommitted{Branch: tr.branch, Head: head[tr.tree],
			At: t0.Add(time.Duration(n) * time.Second),
			Nodes: []wire.CommittedNode{{No: no[tr.tree], Role: "user", Visible: true,
				Preview: fmt.Sprintf("write %d", n)}}})
		if err != nil {
			errs <- fmt.Errorf("writer %d on %s: %w", w, tr.tree, err)
			return
		}
	}
}

// followFor is one client: each session watches until it ends, then starts
// a new one, as a reload does. A session that starts stalled reads its
// snapshot and then stops reading for a while, as a page hidden in the
// background does; the feed may drop it, and the next session reconnects.
func followFor(ctx context.Context, feed *app.FollowFeed, id int, f *soakFollower) {
	rng := rand.New(rand.NewPCG(uint64(id), 3))
	for ctx.Err() == nil {
		sctx, cancel := context.WithCancel(ctx)
		ch := feed.Watch(sctx, alice)
		stall := rng.IntN(3) == 0
		deadline := time.NewTimer(time.Duration(300+rng.IntN(700)) * time.Millisecond)
	read:
		for {
			select {
			case <-ctx.Done():
				break read
			case <-deadline.C:
				break read
			case fr, ok := <-ch:
				if !ok {
					break read
				}
				f.take(fr)
				if stall {
					stall = false
					hidden := time.NewTimer(time.Duration(200+rng.IntN(400)) * time.Millisecond)
					select {
					case <-ctx.Done():
					case <-hidden.C:
					}
					hidden.Stop()
				}
			}
		}
		deadline.Stop()
		cancel()
	}
}

// versionsOf renders a version map in tree order for a failure message.
func versionsOf(m map[kernel.TreeID]kernel.Seq) string {
	var b strings.Builder
	for _, t := range slices.Sorted(maps.Keys(m)) {
		fmt.Fprintf(&b, "%s=%d ", t, m[t])
	}
	return b.String()
}
