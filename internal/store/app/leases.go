package app

import (
	"errors"
	"slices"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
	"github.com/mochyai/mochy/internal/store/query"
)

// leases implements store.Leases. Conflict and loss are soft: the repo
// reports them by row counts, so the Tx stays usable. The holder is always
// the process identity.
type leases struct {
	repo LeaseRepo
	proc *process
}

func (l leases) Acquire(t store.Tx, key string, opts ...store.AcquireOption) (kernel.LeaseRef, error) {
	me, err := l.proc.acquirer(key)
	if err != nil {
		return kernel.LeaseRef{}, err
	}
	x := txOf(t)
	ref, err := l.repo.Acquire(x, key, me, store.Stealing(opts))
	if err == nil {
		x.join(domain.LeaseState{Key: key, Holder: me, Gen: ref.Gen}, true)
	}
	return ref, err
}

func (l leases) WithTransient(t store.Tx, key string, fn func(kernel.LeaseRef) error) error {
	me, err := l.proc.acquirer(key)
	if err != nil {
		return err
	}
	x := txOf(t)
	prevRow, hadPrev := x.fences[key]
	prevGen, inserted, err := l.repo.LockFree(x, key, me)
	if err != nil {
		return err
	}
	ref := kernel.LeaseRef{Key: key, Gen: prevGen + 1}
	x.join(domain.LeaseState{Key: key, Holder: me, Gen: ref.Gen}, true)
	ferr := fn(ref)
	if ferr != nil {
		if hadPrev {
			x.fences[key] = prevRow
		} else {
			delete(x.fences, key)
		}
		if inserted && x.aborted == nil {
			if derr := l.repo.DiscardTransient(x, key); derr != nil && !errors.Is(derr, store.ErrTxAborted) {
				return errors.Join(ferr, derr)
			}
		}
		return ferr
	}
	ok, err := l.repo.CommitTransient(x, key, prevGen, ref.Gen)
	if err != nil {
		return err
	}
	if !ok {
		return store.ErrLeaseLost
	}
	if x.released == nil {
		x.released = make(map[string]bool, 1)
	}
	x.released[key] = true
	x.fences[key] = fenceRow{s: domain.LeaseState{Key: key, Gen: ref.Gen}, own: true}
	return nil
}

func (l leases) Release(t store.Tx, ref kernel.LeaseRef) error {
	x := txOf(t)
	ok, err := l.repo.Release(x, ref)
	if err != nil {
		return err
	}
	if !ok {
		return store.ErrLeaseLost
	}
	if x.released == nil {
		x.released = make(map[string]bool, 1)
	}
	x.released[ref.Key] = true
	x.join(domain.LeaseState{Key: ref.Key, Gen: ref.Gen}, true)
	return nil
}

// Check judges the keys of the fence set in memory and reads the new ones
// FOR SHARE in one statement, joining them to the set (D-r3-4).
func (l leases) Check(t store.Tx, refs ...kernel.LeaseRef) error {
	x := txOf(t)
	var missing []string
	for _, r := range refs {
		if x.fence(r.Key) == nil && !slices.Contains(missing, r.Key) {
			missing = append(missing, r.Key)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		rows, err := l.repo.Share(x, missing)
		if err != nil {
			return err
		}
		for _, s := range rows {
			x.join(s, false)
		}
	}
	var lost error
	for _, r := range refs {
		f := x.fence(r.Key)
		if f == nil {
			lost = store.ErrLeaseLost // the row is gone
			continue
		}
		if err := f.Check(r); err != nil {
			lost = err
			continue
		}
		x.join(f.Snapshot(), true)
	}
	return lost
}

// CheckBatch reads the refs not yet in the fence set FOR SHARE SKIP LOCKED
// and joins the rows it read. Rows another transaction holds are returned
// as busy instead, so the caller can defer their writes; rows that are gone
// are in neither, and the caller's Check reports them lost.
func (l leases) CheckBatch(t store.Tx, refs ...kernel.LeaseRef) (busy []string, err error) {
	x := txOf(t)
	var keys []string
	for _, r := range refs {
		if x.fence(r.Key) == nil && !slices.Contains(keys, r.Key) {
			keys = append(keys, r.Key)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	slices.Sort(keys)
	rows, busy, err := l.repo.ShareSkipLocked(x, keys)
	if err != nil {
		return nil, err
	}
	for _, s := range rows {
		x.join(s, false)
	}
	return busy, nil
}

func (l leases) Get(s store.Snapshot, keys ...string) ([]store.LeaseInfo, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	return l.repo.Get(query.Of(s), keys)
}

// Forget takes the key out of the fence set: a stream fenced by it no
// longer takes appends in this Tx.
func (l leases) Forget(t store.Tx, key string) error {
	x := txOf(t)
	if err := l.repo.Forget(x, key); err != nil {
		return err
	}
	delete(x.fences, key)
	return nil
}
