package app_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
)

// hookedReader runs Snapshot on a frozen copy of state (matching MVCC
// REPEATABLE READ) and invokes after once right after the first non-empty
// ReadBody, before GetCall runs, while counting ReadBody calls per Snapshot.
type hookedReader struct {
	lockedReader
	once  sync.Once
	after func()

	mu            sync.Mutex
	maxReadsInTxn int
}

type hookedSnap struct {
	app.Reader
	parent *hookedReader
	reads  int
}

func (r *hookedReader) Snapshot(ctx context.Context, fn func(app.Reader) error) error {
	st, done := r.lockedReader.with()
	snap := st.clone()
	done()
	hs := &hookedSnap{Reader: &snap, parent: r}
	err := fn(hs)
	r.mu.Lock()
	if hs.reads > r.maxReadsInTxn {
		r.maxReadsInTxn = hs.reads
	}
	r.mu.Unlock()
	return err
}

func (r *hookedSnap) ReadBody(ctx context.Context, id domain.CallID, after kernel.Seq, limit int) ([]domain.BodyChunk, error) {
	r.reads++
	chunks, err := r.Reader.ReadBody(ctx, id, after, limit)
	if len(chunks) > 0 {
		r.parent.once.Do(r.parent.after)
	}
	return chunks, err
}

// The call ends, with one more stored chunk, between the reader's first
// non-empty ReadBody and its GetCall; reading both inside one Snapshot keeps
// them consistent without a redundant third ReadBody query, and the stream
// still yields that chunk on the next pass.
func TestFollowKeepsChunkStoredBeforeEndSeen(t *testing.T) {
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	c := &conn{}
	sent := make(chan sentCall, 1)
	c.onCall = func(sc sentCall) {
		sent <- sc
		_ = a.ReceiveFrame(context.Background(), c, frame(id, sc.Epoch, sc.ID, 1, "a", nil))
	}
	w.hold(a, id, w.connect(a, id, c))

	r := &hookedReader{lockedReader: lockedReader{w.store}}
	r.after = func() {
		sc := <-sent
		ctx := context.Background()
		if err := a.ReceiveFrame(ctx, c, frame(id, sc.Epoch, sc.ID, 2, "b", nil)); err != nil {
			t.Error(err)
		}
		if err := a.ReceiveFrame(ctx, c, frame(id, sc.Epoch, sc.ID, 3, "", completed())); err != nil {
			t.Error(err)
		}
	}
	b := w.service("pb", func(cfg *app.Config) { cfg.Reader = r })

	data, end, err := collect(b.Invoke(context.Background(), app.InvokeRequest{
		Owner: "alice", Machine: id, CallID: "c1", Op: domain.Op{Kind: "exec.run"},
		Deadline: t0.Add(time.Minute),
	}))
	if err != nil || data != "ab" || end == nil || *end != domain.Completed() {
		t.Fatalf("got %q %v %v, want \"ab\" Completed", data, end, err)
	}
	r.mu.Lock()
	maxReads := r.maxReadsInTxn
	r.mu.Unlock()
	if maxReads != 1 {
		t.Fatalf("max ReadBody calls in one Snapshot = %d, want 1", maxReads)
	}
}

// Single-snapshot stream.follow delivers multi-chunk bodies including tail
// chunks committed alongside End across mem, SQLite, and PG without missing
// chunks or End.
func TestFollowSingleSnapshotDeliversTailChunksOnEngines(t *testing.T) {
	onEngines(t, func(t *testing.T, w *world) {
		a, b := w.process("holder"), w.process("caller")
		id := w.local(a)
		c := &conn{}
		epoch := w.connect(a, id, c)
		w.hold(a, id, epoch)

		req := execReq("snap-tail", id)
		done := streamAsync(t, b, req)
		waitSent(t, c, 1)

		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "head-", nil)); err != nil {
			t.Fatal(err)
		}
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "mid-", nil)); err != nil {
			t.Fatal(err)
		}
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 3, "tail", completed())); err != nil {
			t.Fatal(err)
		}

		got := <-done
		if got.err != nil {
			t.Fatalf("stream err = %v", got.err)
		}
		data, end := checkBody(t, got.chunks)
		if data != "head-mid-tail" || end != domain.Completed() {
			t.Fatalf("got %q %+v, want \"head-mid-tail\" Completed", data, end)
		}
	})
}
