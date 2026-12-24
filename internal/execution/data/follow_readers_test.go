package data_test

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/hintbus"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// sharedBus carries Hints between the two handles of one instance in this
// test only. The provider's PG listener can reconnect under a busy shared
// server and Resync every subscriber, which would wake the followers for a
// reason this test does not measure; the transport itself is covered by the
// store's bus tests and the stop-chain test.
type sharedBus struct {
	mu   sync.Mutex
	subs map[chan store.Hint][]string
}

func newSharedBus() *sharedBus { return &sharedBus{subs: map[chan store.Hint][]string{}} }

func (b *sharedBus) Publish(hs []store.Hint) { b.deliver(hs) }

func (b *sharedBus) Resync() { b.deliver([]store.Hint{{Topic: store.ResyncTopic}}) }

func (b *sharedBus) Subscribe(ctx context.Context, topics ...string) <-chan store.Hint {
	ch := make(chan store.Hint, 64)
	b.mu.Lock()
	b.subs[ch] = topics
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
		close(ch)
	}()
	return ch
}

// Close leaves the subscriptions alone: two handles share this bus and the
// first one to close must not close the other's streams.
func (b *sharedBus) Close() error { return nil }

func (b *sharedBus) deliver(hs []store.Hint) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch, topics := range b.subs {
		for _, h := range hs {
			if h.IsResync() || slices.Contains(topics, h.Topic) {
				hintbus.Deliver(ch, h)
			}
		}
	}
}

// readTxDB counts the Txs its store runs, the follower's reads included.
type readTxDB struct {
	store.DB
	txs atomic.Int64
}

func (d *readTxDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	d.txs.Add(1)
	return d.DB.InTx(ctx, fn, opts...)
}

// TestFollowReadersParkedReadNothing (perf#71, perf#26, perf#4,
// code:execution#64, EXEC-C1-2 and EXEC-C3-3): one writer, and a hundred
// followers on another process. A follower parked at the durable tail
// reads nothing while the run waits; the next commit's Hint wakes every
// follower, each reads the chunks it missed, and the reads grow with the
// readers and the chunks, not with the square of the readers.
func TestFollowReadersParkedReadNothing(t *testing.T) {
	t.Parallel()
	bus := newSharedBus()
	matrix.Reopen(t, []store.Migrations{executiondata.Migrations()}, "", func(t *testing.T, open func(*testing.T) store.DB) {
		dbA := open(t)
		if dbA.Engine() != store.EnginePG {
			t.Skip("PG only: the followers run on another process")
		}
		a := newEnv(t, dbA)
		bdb := &readTxDB{DB: open(t)}
		b := newEnv(t, bdb)

		id, lease := startRoot(t, a, domain.KindTool, "")
		att, err := a.svc.OpenAttempt(bg, id, *lease, 0, false, nil)
		must(t, "open", err)
		must(t, "emit", a.svc.Emit(att, 1, payloads("park")))
		must(t, "flush", a.st.Batcher().Flush(bg))

		const readers = 100
		ctx, cancel := context.WithTimeout(bg, testkit.Patience)
		defer cancel()
		var wg sync.WaitGroup
		seen := make([]<-chan struct{}, readers)
		seqs := make([][]int64, readers)
		errs := make([]error, readers)
		for i := range readers {
			parked := make(chan struct{})
			seen[i] = parked
			var once sync.Once
			wg.Add(1)
			go func() {
				defer wg.Done()
				for it, err := range b.svc.Follow(ctx, owner, id, kernel.Cursor{}) {
					if err != nil {
						errs[i] = err
						return
					}
					if it.Chunk == nil {
						continue
					}
					seqs[i] = append(seqs[i], it.Chunk.Seq)
					if it.Chunk.Seq == 2 {
						once.Do(func() { close(parked) })
					}
				}
				errs[i] = nil
			}()
		}
		for _, p := range seen {
			select {
			case <-p:
			case <-ctx.Done():
				t.Fatalf("a follower did not reach the parked tail: %v", ctx.Err())
			}
		}
		// A follower's start is GetStatus, the head, the range and then the head
		// it parks on: once every follower has run those, it waits on a Hint.
		testkit.Eventually(t, "every follower to park", testkit.Patience, func() bool {
			return bdb.txs.Load() >= readers*4
		})
		// An absence cannot be polled for: a sentinel commit on a stream the
		// followers do not read travels over the bus to this process, and
		// the followers still read nothing while it does.
		quiet := bdb.txs.Load()
		sentinel := make(chan struct{})
		other, ol := startRoot(t, a, domain.KindTool, "")
		sub := bdb.Hints().Subscribe(ctx, app.StreamTopic(other))
		go func() {
			for range sub {
				close(sentinel)
				return
			}
		}()
		oa, err := a.svc.OpenAttempt(bg, other, *ol, 0, false, nil)
		must(t, "open sentinel", err)
		must(t, "emit sentinel", a.svc.Emit(oa, 1, payloads("x")))
		must(t, "flush sentinel", a.st.Batcher().Flush(bg))
		select {
		case <-sentinel:
		case <-ctx.Done():
			t.Fatalf("the sentinel Hint did not reach the followers' process: %v", ctx.Err())
		}
		if n := bdb.txs.Load() - quiet; n != 0 {
			t.Fatalf("%d reads while the followers were parked, want 0", n)
		}

		// The writer commits four chunks and the seal; every parked follower
		// hears each commit's Hint and keeps up to the seal.
		for i, p := range []string{"a", "b", "c", "d"} {
			must(t, "emit "+p, a.svc.Emit(att, 1, payloads(p)))
			must(t, "flush "+p, a.st.Batcher().Flush(bg))
			if i == 1 {
				// The followers pick the first two up while the run goes on.
				testkit.Eventually(t, "followers past the first new chunk", testkit.Patience, func() bool {
					return bdb.txs.Load() > quiet
				})
			}
		}
		must(t, "end", a.svc.End(bg, att, domain.Outcome{Status: domain.Completed}, domain.ResultRef{Inline: []byte("done")}))
		wg.Wait()
		for i := range readers {
			if errs[i] != nil {
				t.Fatalf("follower %d: %v", i, errs[i])
			}
			if len(seqs[i]) != 7 {
				t.Fatalf("follower %d read %v, want the gen start, six chunks and the seal", i, seqs[i])
			}
			for j, seq := range seqs[i] {
				if seq != int64(j+1) {
					t.Fatalf("follower %d read %v, want a complete sequence", i, seqs[i])
				}
			}
		}
		// Each wake reads one head and one range; a broadcast that read the
		// head once per reader per reader would be quadratic.
		if txs := bdb.txs.Load(); txs > int64(readers*3+readers*7*2) {
			t.Fatalf("%d read Txs for %d followers and 7 chunks: reads grow with the readers squared", txs, readers)
		}
	}, matrix.HintBus(func(context.Context, hintbus.Instance) (hintbus.Bus, error) { return bus, nil }))
}
