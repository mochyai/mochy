package app

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/domain"
)

type holderKey struct{}

// holderOf is the identity whose Hold derived ctx; a ctx no fake process
// Held is "anon".
func holderOf(ctx context.Context) domain.HolderID {
	if h, ok := ctx.Value(holderKey{}).(domain.HolderID); ok {
		return h
	}
	return "anon"
}

func (f *fakeItems) Acquire(ctx context.Context, id domain.ItemID, now time.Time, _ domain.KindSpec) (AttemptInput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fault("Acquire"); err != nil {
		return AttemptInput{}, err
	}
	holder := holderOf(ctx)
	if f.dead[holder] {
		return AttemptInput{}, store.ErrProcessStopped
	}
	it := f.items[id]
	if it == nil {
		return AttemptInput{}, ErrNotFound
	}
	l := f.leases[it.FenceKey()]
	if f.live(l) {
		return AttemptInput{}, store.ErrLeaseHeld
	}
	gen := int64(1)
	if l != nil {
		gen = l.gen + 1
	}
	ref := kernel.LeaseRef{Key: it.FenceKey(), Gen: gen}
	old, running := it.Attempt()
	var started domain.AttemptStarted
	if running {
		evs, err := it.TakeOver(ref, holder, now)
		if err != nil {
			return AttemptInput{}, err
		}
		f.logs[id] = append(f.logs[id], domain.NewAttemptRecord(old, evs[0].(domain.AttemptEnded)))
		if it.State() != domain.Running {
			// Like the store: the takeover spent the budget, so the item
			// is Dead and the new lease is let go in the same commit.
			f.leases[it.FenceKey()] = &fakeLease{holder: holder, gen: gen}
			return AttemptInput{}, domain.ErrTerminal
		}
		started = evs[1].(domain.AttemptStarted)
	} else {
		var err error
		if started, err = it.Claim(ref, holder, now); err != nil {
			return AttemptInput{}, err
		}
	}
	f.leases[it.FenceKey()] = &fakeLease{holder: holder, gen: gen, held: true}
	return AttemptInput{
		ItemID: id, Kind: it.Kind(), Key: it.Key(), Payload: it.Payload(),
		No: started.No, Lease: ref, Deadline: started.Deadline,
	}, nil
}

// AcquireTx is Acquire; the fake has no Tx.
func (f *fakeItems) AcquireTx(ctx context.Context, _ store.Tx, id domain.ItemID, now time.Time) (AttemptInput, error) {
	return f.Acquire(ctx, id, now, domain.KindSpec{})
}

// Orphans lists a bounded keyset-paginated slice of Running items orphanOf
// holds, ordered by (started_at, id), excluding exclude and starting strictly
// after after, matching the store's Orphans contract.
func (f *fakeItems) Orphans(_ context.Context, kinds []domain.KindName, exclude []domain.ItemID, after OrphanCursor, limit int) (OrphanPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fault("Orphans"); err != nil {
		return OrphanPage{}, err
	}
	if limit <= 0 {
		limit = 256
	}
	ex := make(map[domain.ItemID]struct{}, len(exclude))
	for _, id := range exclude {
		ex[id] = struct{}{}
	}
	var all []domain.ClaimableView
	for _, it := range f.items {
		a, ok := it.Attempt()
		if !ok || a.Holder != f.orphanOf || !containsKind(kinds, it.Kind()) {
			continue
		}
		if _, skip := ex[it.ID()]; skip {
			continue
		}
		if after.ID != "" {
			if a.StartedAt.Before(after.StartedAt) || (a.StartedAt.Equal(after.StartedAt) && it.ID() <= after.ID) {
				continue
			}
		}
		all = append(all, domain.ClaimableView{ID: it.ID(), Kind: it.Kind(), State: domain.Running, FenceKey: it.FenceKey(), StartedAt: a.StartedAt})
	}
	slices.SortFunc(all, func(a, b domain.ClaimableView) int {
		if !a.StartedAt.Equal(b.StartedAt) {
			if a.StartedAt.Before(b.StartedAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	more := len(all) > limit
	if more {
		all = all[:limit]
	}
	var next OrphanCursor
	if len(all) > 0 {
		last := all[len(all)-1]
		next = OrphanCursor{StartedAt: last.StartedAt, ID: last.ID}
	}
	return OrphanPage{Views: all, Next: next, More: more}, nil
}

func (f *fakeItems) End(_ context.Context, no domain.AttemptNo, lease kernel.LeaseRef, out domain.Outcome, now time.Time, _ domain.KindSpec) (domain.ItemState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fault("End"); err != nil {
		f.ends = append(f.ends, endCall{no: no, lease: lease, out: out, err: err})
		return 0, err
	}
	st, err := f.end(no, lease, out, now)
	f.ends = append(f.ends, endCall{no: no, lease: lease, out: out, err: err})
	return st, err
}

// EndTx is the store's: no item Running under lease is a no-op.
func (f *fakeItems) EndTx(_ context.Context, _ store.Tx, lease kernel.LeaseRef, out domain.Outcome, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, it := range f.items {
		if a, running := it.Attempt(); running && a.Lease == lease {
			_, err := f.end(it.No(), lease, out, now)
			return err
		}
	}
	return nil
}

// ProgressTx is the store's: no item Running under lease is a no-op.
func (f *fakeItems) ProgressTx(_ context.Context, _ store.Tx, lease kernel.LeaseRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, it := range f.items {
		if a, running := it.Attempt(); running && a.Lease == lease {
			_, err := it.Progress(lease)
			return err
		}
	}
	return nil
}

// end follows the store's order: a key whose gen moved on is
// ErrLeaseLost (End's Tx is Fenced); then the item Running under lease
// must be at attempt no, else ErrStaleAttempt.
func (f *fakeItems) end(no domain.AttemptNo, lease kernel.LeaseRef, out domain.Outcome, now time.Time) (domain.ItemState, error) {
	if l := f.leases[lease.Key]; l == nil || l.gen != lease.Gen {
		return 0, store.ErrLeaseLost
	}
	for id, it := range f.items {
		a, running := it.Attempt()
		if it.FenceKey() != lease.Key || !running || a.Lease.Gen != lease.Gen {
			continue
		}
		if it.No() != no {
			return 0, domain.ErrStaleAttempt
		}
		evs, err := it.End(lease, out, now)
		if err != nil {
			return 0, err
		}
		f.logs[id] = append(f.logs[id], domain.NewAttemptRecord(a, evs[0].(domain.AttemptEnded)))
		f.leases[lease.Key].held = false
		return it.State(), nil
	}
	return 0, domain.ErrStaleAttempt
}

func (f *fakeItems) Get(_ context.Context, ref ItemRef) (domain.Item, []domain.AttemptRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	it, err := f.resolve(ref)
	if err != nil {
		return domain.Item{}, nil, err
	}
	return *it, append([]domain.AttemptRecord(nil), f.logs[it.ID()]...), nil
}

func (f *fakeItems) Purge(_ context.Context, now time.Time, specs map[domain.KindName]domain.KindSpec, limit int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.purgeErr != nil {
		return 0, f.purgeErr
	}
	n := 0
	for id, it := range f.items {
		if _, ok := specs[it.Kind()]; ok && n < limit && it.Purgeable(now) {
			delete(f.items, id)
			delete(f.logs, id)
			n++
		}
	}
	return n, nil
}

// kill makes holder's liveness row expire: its keys can be taken over.
func (f *fakeItems) kill(holder domain.HolderID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dead[holder] = true
}

func (f *fakeItems) item(id domain.ItemID) domain.ItemSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.items[id].Snapshot()
}

func (f *fakeItems) fence(id domain.ItemID) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.items[id].FenceKey()
}

func (f *fakeItems) endCalls() []endCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]endCall(nil), f.ends...)
}

// fakeLive is one process identity: Holds derive from its life and carry
// its holder for fakeItems.Acquire; stop ends it as a self-stop does.
type fakeLive struct {
	holder domain.HolderID
	life   context.Context
	end    context.CancelCauseFunc
}

func newFakeLive(holder domain.HolderID) *fakeLive {
	life, end := context.WithCancelCause(context.Background())
	return &fakeLive{holder: holder, life: life, end: end}
}

func (l *fakeLive) Holder() string { return string(l.holder) }

func (l *fakeLive) Hold(ctx context.Context, _ string) (context.Context, func()) {
	held, cancel := context.WithCancelCause(context.WithValue(ctx, holderKey{}, l.holder))
	stop := context.AfterFunc(l.life, func() { cancel(context.Cause(l.life)) })
	return held, func() { stop(); cancel(context.Canceled) }
}

func (l *fakeLive) stop() { l.end(store.ErrProcessStopped) }
