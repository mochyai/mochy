package data_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// chaosDB decides the fate of every write Tx by a seeded draw: refused
// before it runs (the database is down), committed but reported failed (the
// connection was lost after COMMIT), or untouched. The 2nd Tx is always
// refused and the 4th always loses its ack, so a run never passes without
// both faults having happened.
type chaosDB struct {
	store.DB
	mu            sync.Mutex
	rng           *rand.Rand
	txs           int
	refused, lost atomic.Int64
}

type fate int

const (
	fateOK fate = iota
	fateRefuse
	fateLoseAck
)

func (c *chaosDB) draw() fate {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.txs++
	switch c.txs {
	case 2:
		return fateRefuse
	case 4:
		return fateLoseAck
	}
	switch r := c.rng.IntN(100); {
	case r < 8:
		return fateRefuse
	case r < 16:
		return fateLoseAck
	}
	return fateOK
}

func (c *chaosDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	f := c.draw()
	if f == fateRefuse {
		c.refused.Add(1)
		return errors.New("database down")
	}
	err := c.DB.InTx(ctx, fn, opts...)
	if err == nil && f == fateLoseAck {
		c.lost.Add(1)
		return errAckLost
	}
	return err
}

// TestBatchStorm (old TestAppendEventBatch*, perf#64/#66): many streams are
// written at once by writers that flush on their own, while some streams
// also hand their writes to a caller's Tx (Cut) the way a round commit
// does, and the database refuses a Tx or loses its ack at random. Whatever
// the interleaving, every write is acknowledged once, and every stream
// holds its writes in the order they were queued, each once, with no gap in
// its seqs.
func TestBatchStorm(t *testing.T) {
	t.Parallel()
	const streams, writes = 16, 30
	matrix.Run(t, []store.Migrations{executiondata.Migrations()}, func(t *testing.T, db store.DB) {
		e := newEnv(t, db)
		chaos := &chaosDB{DB: db, rng: rand.New(rand.NewPCG(7, uint64(streams)))}
		st, err := executiondata.New(chaos, executiondata.BatchOptions{Period: 1 << 40, MaxBytes: 200})
		must(t, "store", err)
		b := st.Batcher()

		type stream struct {
			id    kernel.ExecID
			lease kernel.LeaseRef
			want  []string
			res   []<-chan error
		}
		all := make([]*stream, streams)
		for i := range all {
			id, l := openedOn(t, e, b)
			all[i] = &stream{id: id, lease: l, want: []string{""}}
		}
		// flush is the writers' own flush: a Tx the database refuses puts its
		// writes back, and the drain below flushes until each is acknowledged.
		flush := func() { _ = b.Flush(context.Background()) }
		// cut hands the stream's queued writes to a Tx of the caller, as a
		// round commit does. One that loses to a flush, or whose Tx fails,
		// puts its writes back; their result channels carry the outcome.
		cut := func(s *stream) {
			_ = chaos.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
				cs, expected, err := b.Cut(tx, s.id)
				if err != nil || len(cs) == 0 {
					return err
				}
				return st.Bind(tx).Stream().Append(context.Background(), s.id, expected, s.lease, cs)
			})
		}
		var wg sync.WaitGroup
		for i, s := range all {
			wg.Add(1)
			go func() {
				defer wg.Done()
				seq := int64(2)
				for w := range writes {
					cs := make([]domain.Chunk, 1+(i+w)%3)
					for k := range cs {
						p := fmt.Sprintf("s%02d-w%02d-c%d", i, w, k)
						cs[k] = data(seq, s.lease.Gen, 1, p)
						s.want = append(s.want, p)
						seq++
					}
					s.res = append(s.res, b.Write(s.id, s.lease, cs))
					switch {
					case i%4 == 0 && w%5 == 3:
						cut(s)
					case w%2 == i%2:
						flush()
					}
				}
			}()
		}
		wg.Wait()

		pending := map[*stream][]<-chan error{}
		for _, s := range all {
			pending[s] = slices.Clone(s.res)
		}
		testkit.EventuallyNoError(t, "every write acknowledged", testkit.Patience, func() error {
			flush()
			left := 0
			for s, rs := range pending {
				kept := rs[:0]
				for _, r := range rs {
					select {
					case err := <-r:
						if err != nil {
							t.Errorf("a write of %s ended with %v, want it acknowledged", s.id, err)
						}
					default:
						kept = append(kept, r)
					}
				}
				pending[s] = kept
				left += len(kept)
			}
			if left > 0 {
				return fmt.Errorf("%d writes still queued", left)
			}
			return nil
		})
		for _, s := range all {
			if got := payloadsOf(t, e, s.id); !slices.Equal(got, s.want) {
				t.Fatalf("stream %s holds %d chunks %q, want %d chunks %q", s.id, len(got), got, len(s.want), s.want)
			}
		}
		if chaos.refused.Load() == 0 || chaos.lost.Load() == 0 {
			t.Fatalf("the database refused %d Txs and lost %d acks, want both to have happened", chaos.refused.Load(), chaos.lost.Load())
		}
	})
}
