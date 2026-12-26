package worker_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
)

var errUnused = errors.New("fake: not used by the worker")

// items is an in-memory app.Items holding Scheduled items until claimed.
type items struct {
	mu        sync.Mutex
	scheduled []domain.ClaimableView
	acquired  int
	ended     []domain.Outcome
	endedCh   chan domain.Outcome
	gen       int64
}

func newItems() *items {
	return &items{endedCh: make(chan domain.Outcome, 16)}
}

func (f *items) add(id domain.ItemID, kind domain.KindName) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scheduled = append(f.scheduled, domain.ClaimableView{ID: id, Kind: kind, State: domain.Scheduled})
}

func (f *items) acquires() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acquired
}

func (f *items) Candidates(_ context.Context, kinds []domain.KindName, _ time.Time, limit int) (app.Round, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var r app.Round
	for _, v := range f.scheduled {
		if slices.Contains(kinds, v.Kind) && len(r.Due) < limit {
			r.Due = append(r.Due, v)
		}
	}
	return r, nil
}

func (f *items) Acquire(_ context.Context, id domain.ItemID, now time.Time, spec domain.KindSpec) (app.AttemptInput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.scheduled, func(v domain.ClaimableView) bool { return v.ID == id })
	if i < 0 {
		return app.AttemptInput{}, domain.ErrNotClaimable
	}
	v := f.scheduled[i]
	f.scheduled = slices.Delete(f.scheduled, i, i+1)
	f.acquired++
	f.gen++
	return app.AttemptInput{ItemID: id, Kind: v.Kind, Payload: []byte("p"), No: 1,
		Lease: kernel.LeaseRef{Key: "work:" + string(id), Gen: f.gen}, Deadline: now.Add(spec.Timeout)}, nil
}

func (f *items) AcquireTx(ctx context.Context, _ store.Tx, id domain.ItemID, now time.Time) (app.AttemptInput, error) {
	return f.Acquire(ctx, id, now, domain.KindSpec{})
}

func (f *items) Orphans(context.Context, []domain.KindName, []domain.ItemID, app.OrphanCursor, int) (app.OrphanPage, error) {
	return app.OrphanPage{}, nil
}

func (f *items) End(_ context.Context, _ domain.AttemptNo, _ kernel.LeaseRef, out domain.Outcome, _ time.Time, _ domain.KindSpec) (domain.ItemState, error) {
	f.mu.Lock()
	f.ended = append(f.ended, out)
	f.mu.Unlock()
	f.endedCh <- out
	return domain.Succeeded, nil
}

func (f *items) EnqueueTx(context.Context, store.Tx, app.EnqueueReq, domain.ItemID, time.Time) (domain.ItemID, bool, error) {
	return "", false, errUnused
}
func (f *items) WakeTx(context.Context, store.Tx, app.ItemRef, time.Time, time.Time) error {
	return errUnused
}
func (f *items) RescheduleTx(context.Context, store.Tx, app.ItemRef, time.Time, time.Time) error {
	return errUnused
}
func (f *items) VoidTx(context.Context, store.Tx, app.ItemRef, time.Time) error { return errUnused }
func (f *items) LiveTx(context.Context, store.Tx, domain.KindName, string) ([]app.LiveItem, error) {
	return nil, errUnused
}
func (f *items) LiveAt(context.Context, store.Snapshot, domain.KindName, string) ([]app.LiveItem, error) {
	return nil, errUnused
}
func (f *items) LockLiveItemTx(context.Context, store.Tx, domain.ItemID) (app.LiveItem, bool, error) {
	return app.LiveItem{}, false, errUnused
}
func (f *items) EndTx(context.Context, store.Tx, kernel.LeaseRef, domain.Outcome, time.Time) error {
	return errUnused
}
func (f *items) ProgressTx(context.Context, store.Tx, kernel.LeaseRef) error { return errUnused }
func (f *items) Get(context.Context, app.ItemRef) (domain.Item, []domain.AttemptRecord, error) {
	return domain.Item{}, nil, errUnused
}
func (f *items) Purge(context.Context, time.Time, map[domain.KindName]domain.KindSpec, int) (int, error) {
	return 0, errUnused
}

// live is the process identity "H"; its Holds are plain.
type live struct{}

func (live) Holder() string { return "H" }
func (live) Hold(ctx context.Context, _ string) (context.Context, func()) {
	return ctx, func() {}
}

// hints is an in-memory app.Hints with a Publish for the test.
type hints struct {
	mu   sync.Mutex
	subs []sub
}

type sub struct {
	ctx    context.Context
	topics []string
	ch     chan store.Hint
}

func (h *hints) Subscribe(ctx context.Context, topics ...string) <-chan store.Hint {
	ch := make(chan store.Hint, 16)
	h.mu.Lock()
	h.subs = append(h.subs, sub{ctx: ctx, topics: topics, ch: ch})
	h.mu.Unlock()
	go func() {
		<-ctx.Done()
		h.mu.Lock()
		defer h.mu.Unlock()
		h.subs = slices.DeleteFunc(h.subs, func(s sub) bool { return s.ch == ch })
		close(ch)
	}()
	return ch
}
