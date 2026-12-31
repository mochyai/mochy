package app

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

const privateCallerReleaseTimeout = 5 * time.Second

// CheckCallerTx verifies inside tx that ref is still held at its generation
// and that its holder process is alive. A zero ref indicates no caller fence
// and returns (true, nil).
func CheckCallerTx(tx store.Tx, db store.DB, ref kernel.LeaseRef) (alive bool, err error) {
	if ref == (kernel.LeaseRef{}) {
		return true, nil
	}
	if err := db.Leases().Check(tx, ref); err != nil {
		if errors.Is(err, store.ErrLeaseLost) {
			return false, nil
		}
		return false, err
	}
	infos, err := db.Leases().Get(tx, ref.Key)
	if err != nil {
		return false, err
	}
	return len(infos) == 1 && infos[0].Ref.Gen == ref.Gen && infos[0].Live, nil
}

// DeadCallers checks refs in a single read snapshot and returns the subset
// whose lease row is missing, whose generation moved, or whose holder is no
// longer live. Zero refs are ignored.
func DeadCallers(ctx context.Context, db store.DB, refs []kernel.LeaseRef) (map[kernel.LeaseRef]bool, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(refs))
	keys := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref == (kernel.LeaseRef{}) {
			continue
		}
		if _, dup := seen[ref.Key]; !dup {
			seen[ref.Key] = struct{}{}
			keys = append(keys, ref.Key)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	var infos []store.LeaseInfo
	err := db.Read(ctx, func(_ context.Context, s store.Snapshot) error {
		var rerr error
		infos, rerr = db.Leases().Get(s, keys...)
		return rerr
	})
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]store.LeaseInfo, len(infos))
	for _, info := range infos {
		byKey[info.Ref.Key] = info
	}
	dead := make(map[kernel.LeaseRef]bool)
	for _, ref := range refs {
		if ref == (kernel.LeaseRef{}) {
			continue
		}
		info, ok := byKey[ref.Key]
		if !ok || info.Ref.Gen != ref.Gen || !info.Live {
			dead[ref] = true
		}
	}
	return dead, nil
}

// PrivateCallerKey returns the lease key for a per-request private caller hold.
func PrivateCallerKey(reqID kernel.RequestID) string {
	return "egress:req:" + string(reqID)
}

// HoldPrivateCaller acquires a temporary process-bound lease for reqID so
// remote relays can detect when the requesting replica crashes. When reqID is
// empty or db has no live process identity, it returns a zero LeaseRef and a
// no-op release function.
func HoldPrivateCaller(ctx context.Context, db store.DB, clk kernel.Clock, reqID kernel.RequestID) (ref kernel.LeaseRef, release func(), err error) {
	noop := func() {}
	if reqID == "" || db == nil || db.Process() == nil || !db.Process().Alive() {
		return kernel.LeaseRef{}, noop, nil
	}
	key := PrivateCallerKey(reqID)
	_, done := db.Process().Hold(ctx, key)

	var acquired kernel.LeaseRef
	err = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		r, aerr := db.Leases().Acquire(tx, key)
		if aerr != nil {
			return aerr
		}
		tx.OnCommit(func() { acquired = r })
		return nil
	})
	if err != nil {
		done()
		return kernel.LeaseRef{}, noop, err
	}

	release = sync.OnceFunc(func() {
		defer done()
		rctx, stop := DetachedContext(ctx, clk, privateCallerReleaseTimeout)
		defer stop()
		if rerr := db.InTx(rctx, func(_ context.Context, tx store.Tx) error {
			if err := db.Leases().Release(tx, acquired); err != nil && !errors.Is(err, store.ErrLeaseLost) {
				return err
			}
			if err := db.Leases().Forget(tx, key); err != nil && !errors.Is(err, store.ErrLeaseHeld) {
				return err
			}
			return nil
		}); rerr != nil {
			slog.WarnContext(rctx, "relay: release private caller lease", "key", key, "err", rerr)
		}
	})
	return acquired, release, nil
}
