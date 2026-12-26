package app

import (
	"context"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// GetIn reads execution id in u; a missing one is ErrNotFound.
func (s *Service) GetIn(ctx context.Context, u Unit, id kernel.ExecID) (*domain.Execution, error) {
	e, _, err := u.Executions().Get(ctx, id)
	return e, err
}

// LockIn is GetIn with the row locked for the rest of u's Tx (FOR UPDATE
// on PG): on a root it is LockRoots and the root's read in one statement.
func (s *Service) LockIn(ctx context.Context, u Unit, id kernel.ExecID) (*domain.Execution, error) {
	e, _, err := u.Executions().Lock(ctx, id)
	return e, err
}

// HaltedIn reports, in u, whether e is stopping or ended, or runs under one
// that is over foreground edges: a stop reaches the live foreground subtree
// only once the stopped execution ends (EndTree), so until then a
// descendant reads it here. The caller locked e's root first; it reads one
// row per foreground edge it climbs.
func (s *Service) HaltedIn(ctx context.Context, u Unit, e *domain.Execution) (bool, error) {
	for {
		if e.State() == domain.StateStopping || e.IsEnded() {
			return true, nil
		}
		if e.Delivery() != domain.Foreground || e.Parent() == "" {
			return false, nil
		}
		p, _, err := u.Executions().Get(ctx, e.Parent())
		if err != nil {
			return false, err
		}
		e = p
	}
}

// ByIDsIn reads those of ids that exist in u, in one query, in id order.
func (s *Service) ByIDsIn(ctx context.Context, u Unit, ids []kernel.ExecID) ([]*domain.Execution, error) {
	return u.Executions().ByIDs(ctx, ids)
}

// ByIDs reads those of ids that exist, in one query, in id order.
func (s *Service) ByIDs(ctx context.Context, ids []kernel.ExecID) (out []*domain.Execution, err error) {
	if len(ids) == 0 {
		return nil, nil
	}
	err = s.do(ctx, func(u Unit) error {
		out, err = u.Executions().ByIDs(ctx, ids)
		return err
	})
	return out, err
}

// ClaimStartIn claims, in u, the start of root execution id under owner
// before its admission writes it: the EarlyStop recorded ahead of it, nil
// when there is none, and fresh when this call wrote the claim
// (EarlyStopRepo.ClaimStart).
func (s *Service) ClaimStartIn(ctx context.Context, u Unit, owner kernel.OwnerID, id kernel.ExecID) (*domain.EarlyStop, bool, error) {
	return u.EarlyStops().ClaimStart(ctx, owner, id)
}
