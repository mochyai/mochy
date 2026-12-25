package app

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// resetTakeover is the takeover delay for a memory.reset item if the request
// process dies before finishing root deletion.
const resetTakeover = 45 * time.Second

// Reset cancels any active librarian maintenance run, atomically increments
// reset_epoch (fencing all in-flight writes), wipes v2 & legacy pipeline state
// while preserving closed branch gates and historical cursor rows for rollback,
// clears vector embeddings, and empties the owner's memory root.
func (s *Service) Reset(ctx context.Context, o kernel.OwnerID) error {
	ctx = context.WithoutCancel(ctx)
	const scope = domain.DefaultScopeID
	var (
		item      workdomain.ItemID
		activeRun kernel.RunID
		epoch     int64
	)
	err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		item, activeRun, epoch = "", "", 0
		repos := s.d.Bind(tx)
		if err := repos.V2.LockScope(o, scope); err != nil {
			return err
		}
		if err := repos.State.LockUser(o); err != nil {
			return err
		}
		if busy, err := s.resetBusy(ctx, tx, o); err != nil || busy {
			if err == nil {
				err = ErrBusy
			}
			return err
		}
		st, found, err := repos.V2.GetState(o, scope)
		if err != nil {
			return err
		}
		if found {
			activeRun = st.ActiveRunID
		}
		epoch, err = repos.V2.ResetScope(o, scope)
		if err != nil {
			return err
		}
		if err := repos.State.Clear(o); err != nil {
			return err
		}
		if s.d.Work == nil {
			return nil
		}
		payload, err := encodeTask(Task{Owner: o, ScopeID: scope, Epoch: epoch})
		if err != nil {
			return err
		}
		item, _, err = s.d.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
			Kind:    KindReset,
			Key:     ownerKey(o),
			Payload: payload,
			Due:     s.d.Clock.Now().Add(resetTakeover),
		})
		return err
	})
	if err != nil {
		return err
	}
	s.cancelRun(ctx, o, activeRun)
	emptied := s.emptyRoot(ctx, o, scope, epoch, item, true, nil)
	if errors.Is(emptied, domain.ErrEpochMismatch) {
		emptied = nil
	}
	voidErr := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if emptied != nil || item == "" || s.d.Work == nil {
			return nil
		}
		err := s.d.Work.VoidTx(ctx, tx, workapp.ItemRef{ID: item})
		if errors.Is(err, workdomain.ErrNotVoidable) || errors.Is(err, workdomain.ErrTerminal) {
			return nil
		}
		return err
	})
	return errors.Join(emptied, voidErr)
}

func (s *Service) resetBusy(ctx context.Context, sn store.Snapshot, o kernel.OwnerID) (bool, error) {
	return s.hasLiveWorkAt(ctx, sn, KindReset, ownerKey(o))
}

// ResetItem completes a reset whose request process did not finish emptying the root.
func (s *Service) ResetItem(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	var lease *kernel.LeaseRef
	if in.Lease.Key != "" {
		lease = &in.Lease
	}
	emptied := s.emptyRoot(ctx, t.Owner, t.ScopeID, t.Epoch, in.ItemID, false, lease)
	if errors.Is(emptied, domain.ErrEpochMismatch) {
		return succeededOutcome
	}
	stateErr := s.d.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		repos := s.d.Bind(tx)
		if err := repos.V2.LockScope(t.Owner, t.ScopeID); err != nil {
			return err
		}
		st, _, err := repos.V2.GetState(t.Owner, t.ScopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch == t.Epoch {
			if err := repos.State.LockUser(t.Owner); err != nil {
				return err
			}
			return repos.State.Clear(t.Owner)
		}
		return nil
	}, store.Fenced(in.Lease))
	if err := errors.Join(emptied, stateErr); err != nil {
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// ResetEnded is the end of a reset item, voided by the reset that finished or
// out of retries, in the Tx that ends it. The reset's own Tx already advanced
// reset_epoch and cleared the v2 state; this clears the previous release's
// state whatever the root holds, unless a later reset has taken over.
func (s *Service) ResetEnded(_ context.Context, tx store.Tx, payload []byte) error {
	t, err := ParseTask(payload)
	if err != nil {
		return err
	}
	repos := s.d.Bind(tx)
	if err := repos.V2.LockScope(t.Owner, t.ScopeID); err != nil {
		return err
	}
	st, _, err := repos.V2.GetState(t.Owner, t.ScopeID)
	if err != nil || st.ResetEpoch != t.Epoch {
		return err
	}
	if err := repos.State.LockUser(t.Owner); err != nil {
		return err
	}
	return repos.State.Clear(t.Owner)
}

// assertResetOwnerTx locks the durable KindReset item row (when tracked) BEFORE
// acquiring LockScope (matching ResetEnded's work_items -> memory_state lock
// order) and verifies that expectedEpoch is still current and this caller still
// owns the reset:
//   - HTTP inline Reset (fromRequest=true) requires the locked live item has
//     !it.Started (loses ownership immediately once the worker claims it).
//   - ResetItem worker (fromRequest=false) requires the locked live item is
//     it.Running && it.Started and, when lease is set, that the lease still
//     holds (checked before any DeleteIn side-effect).
func (s *Service) assertResetOwnerTx(ctx context.Context, tx store.Tx, o kernel.OwnerID, scopeID string, expectedEpoch int64, item workdomain.ItemID, fromRequest bool, lease *kernel.LeaseRef) error {
	if s.d.Work != nil && item != "" {
		it, found, err := s.d.Work.LockLiveItemTx(ctx, tx, item)
		if err != nil {
			return err
		}
		if !found {
			return domain.ErrEpochMismatch
		}
		if fromRequest {
			if it.Started {
				return domain.ErrEpochMismatch
			}
		} else {
			if !it.Running || !it.Started {
				return domain.ErrEpochMismatch
			}
			if lease != nil {
				if err := s.d.DB.Leases().Check(tx, *lease); err != nil {
					return err
				}
			}
		}
	}
	repos := s.d.Bind(tx)
	if err := repos.V2.LockScope(o, scopeID); err != nil {
		return err
	}
	st, _, err := repos.V2.GetState(o, scopeID)
	if err != nil {
		return err
	}
	if st.ResetEpoch != expectedEpoch {
		return domain.ErrEpochMismatch
	}
	return nil
}

// assertResetOwnerRead verifies reset_epoch == expectedEpoch and KindReset item
// ownership in a read-only store.Snapshot (safe inside Local.DeleteIf preCheck
// while holding Local.mu without opening a DB write transaction).
func (s *Service) assertResetOwnerRead(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, item workdomain.ItemID, fromRequest bool) error {
	if s.d.BindRead == nil {
		return errors.New("memory: ReadBinder is required for read-only reset checks")
	}
	return s.d.DB.Read(ctx, func(ctx context.Context, sn store.Snapshot) error {
		if s.d.Work != nil && item != "" {
			items, err := s.d.Work.LiveAt(ctx, sn, KindReset, string(ownerKey(o)))
			if err != nil {
				return err
			}
			var found bool
			var matched workapp.LiveItem
			for _, it := range items {
				if it.ID == item {
					found = true
					matched = it
					break
				}
			}
			if !found {
				return domain.ErrEpochMismatch
			}
			if fromRequest {
				if matched.Started {
					return domain.ErrEpochMismatch
				}
			} else if !matched.Running || !matched.Started {
				return domain.ErrEpochMismatch
			}
		}
		st, _, err := s.d.BindRead(sn).GetState(o, scopeID)
		if err != nil {
			return err
		}
		if st.ResetEpoch != expectedEpoch {
			return domain.ErrEpochMismatch
		}
		return nil
	})
}

// emptyRoot deletes every file of o's memory root while reset_epoch still
// equals expectedEpoch and the tracked reset item remains owned by this caller.
//
// On cloud space (LocalRoot == ""), each delete runs inside a LockScope
// transaction alongside assertResetOwnerTx via files.DeleteEntry.DeleteIn (pure
// DB metadata; zero host-FS I/O inside InTx).
//
// On desktop local disk (LocalRoot != ""), host-FS file deletion runs strictly
// outside any DB write InTx via Local.DeleteIf, re-checking reset_epoch and
// reset ownership via a read-only snapshot under Local.mu before each unlink
// (plus a DB-only lease check before each file when running as ResetItem).
func (s *Service) emptyRoot(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, item workdomain.ItemID, fromRequest bool, lease *kernel.LeaseRef) error {
	var txOpts []store.TxOption
	if lease != nil {
		txOpts = append(txOpts, store.Fenced(*lease))
	}
	// Preflight ownership check performs no writes and runs assertResetOwnerTx
	// directly (without store.Fenced preempting the !it.Running check) so a
	// backing-off item returns ErrEpochMismatch (no-op) while a running item
	// with a stale lease fails Leases().Check with ErrLeaseLost.
	if err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return s.assertResetOwnerTx(ctx, tx, o, scopeID, expectedEpoch, item, fromRequest, lease)
	}); err != nil {
		return err
	}
	all, err := s.d.Cloud.List(ctx, o)
	if err != nil {
		return err
	}
	local := s.d.Cloud.LocalRoot() != ""
	for p, lf := range all {
		var derr error
		if local {
			if !fromRequest && lease != nil && s.d.Work == nil {
				if err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
					return s.assertResetOwnerTx(ctx, tx, o, scopeID, expectedEpoch, item, fromRequest, lease)
				}, txOpts...); err != nil {
					return err
				}
			}
			derr = s.d.Cloud.DeleteIf(ctx, o, p, lf.Token, func(pctx context.Context) error {
				return s.assertResetOwnerRead(pctx, o, scopeID, expectedEpoch, item, fromRequest)
			})
		} else {
			derr = s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				if err := s.assertResetOwnerTx(ctx, tx, o, scopeID, expectedEpoch, item, fromRequest, lease); err != nil {
					return err
				}
				return s.d.Cloud.DeleteIn(ctx, tx, o, p, lf.Token)
			}, txOpts...)
		}
		if derr != nil && !errors.Is(derr, fs.ErrNotExist) && !errors.Is(derr, ErrConflict) {
			return derr
		}
	}
	return nil
}
