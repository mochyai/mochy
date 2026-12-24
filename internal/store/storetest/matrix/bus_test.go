package matrix

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/hintbus"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// recBus is a bus that counts what reaches it and whether it was closed.
type recBus struct {
	hintbus.Bus
	in        hintbus.Instance
	published atomic.Int64
	closed    atomic.Int64
}

func (b *recBus) Publish(hs []store.Hint) { b.published.Add(1); b.Bus.Publish(hs) }
func (b *recBus) Close() error            { b.closed.Add(1); return b.Bus.Close() }

type recorder struct {
	mu   sync.Mutex
	made []*recBus
}

func (r *recorder) new(ctx context.Context, in hintbus.Instance) (hintbus.Bus, error) {
	inner, err := in.Builtin(ctx)
	if err != nil {
		return nil, err
	}
	b := &recBus{Bus: inner, in: in}
	r.mu.Lock()
	r.made = append(r.made, b)
	r.mu.Unlock()
	return b, nil
}

func (r *recorder) all() []*recBus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*recBus(nil), r.made...)
}

// TestHintBusPerInstance: a store opened with a bus constructor builds one
// bus per instance, its isolated instances included, each named by an id
// of its own that reopening the same storage repeats; Hints committed on
// an instance go through its bus; and the DB that owns a bus closes it.
func TestHintBusPerInstance(t *testing.T) {
	t.Parallel()
	migs := []store.Migrations{storetest.Migrations()}
	for _, e := range []store.Engine{store.EngineSQLite, store.EnginePG} {
		t.Run(string(e), func(t *testing.T) {
			t.Parallel()
			dsn := Storage(t, e, migs)
			r := &recorder{}
			open := OpenWith(e, r.new)
			db, err := open(t.Context(), dsn, migs)
			if err != nil {
				t.Fatal(err)
			}
			iso, cleanup, err := db.Isolate(t.Context(), "bus")
			if err != nil {
				t.Fatal(err)
			}
			made := r.all()
			if len(made) != 2 || made[0].in.ID == made[1].in.ID || made[0].in.ID == "" {
				t.Fatalf("buses %d, ids %q", len(made), ids(made))
			}
			parent, child := made[0], made[1]
			commitHint(t, iso)
			if child.published.Load() == 0 || parent.published.Load() != 0 {
				t.Fatalf("an isolated instance's Hint went to bus %v, parent %d, child %d",
					ids(made), parent.published.Load(), child.published.Load())
			}
			cleanup()
			if child.closed.Load() != 1 || parent.closed.Load() != 0 {
				t.Fatalf("after the isolated instance closed: parent closed %d, child %d", parent.closed.Load(), child.closed.Load())
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if parent.closed.Load() != 1 {
				t.Fatalf("parent bus closed %d times", parent.closed.Load())
			}
			again, err := open(t.Context(), dsn, migs)
			if err != nil {
				t.Fatal(err)
			}
			defer again.Close()
			if m := r.all(); len(m) != 3 || m[2].in.ID != parent.in.ID {
				t.Fatalf("reopened storage: ids %q, want the first repeated", ids(m))
			}
		})
	}
}

func ids(bs []*recBus) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.in.ID
	}
	return out
}

func commitHint(t *testing.T, db store.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		return db.Hints().Publish(tx, "bus-test", nil)
	})
	if err != nil {
		t.Fatal(err)
	}
}
