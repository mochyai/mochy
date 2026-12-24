package app

import (
	"context"
	"errors"
	"sync"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

var ErrSandboxLocked = errors.New("当前账号暂不可用云端沙箱")

type listingAccessKey struct{ owner kernel.OwnerID }

// ForListing shares a lazy decision across one listing or file scan.
// Snapshot reads stay independent.
func (u *ResolveWorld) ForListing(ctx context.Context, owner kernel.OwnerID) context.Context {
	if u.plan.Gate == nil {
		return ctx
	}
	check := sync.OnceValues(func() (bool, error) { return u.plan.Gate(ctx, nil, owner) })
	return context.WithValue(ctx, listingAccessKey{owner}, check)
}

func (p SandboxPlan) Allows(ctx context.Context, owner kernel.OwnerID) (bool, error) {
	return p.allowsAt(ctx, nil, owner)
}
func (p SandboxPlan) allowsAt(ctx context.Context, sn store.Snapshot, owner kernel.OwnerID) (bool, error) {
	if !p.Runs() {
		return false, nil
	}
	if p.Gate == nil {
		return true, nil
	}
	if sn == nil {
		if check, ok := ctx.Value(listingAccessKey{owner}).(func() (bool, error)); ok {
			return check()
		}
	}
	return p.Gate(ctx, sn, owner)
}

func (p SandboxPlan) require(ctx context.Context, owner kernel.OwnerID) error {
	if !p.Runs() {
		return nil
	}
	ok, err := p.Allows(ctx, owner)
	if err != nil {
		return err
	}
	if !ok {
		return ErrSandboxLocked
	}
	return nil
}

// OpenForOwner covers legacy handles without a branch target.
func (u *ResolveWorld) OpenForOwner(ctx context.Context, owner kernel.OwnerID, ref execenv.Ref) (execenv.World, error) {
	if ref.Provider == u.plan.Provider {
		if err := u.plan.require(ctx, owner); err != nil {
			return nil, err
		}
	}
	return u.worlds.Open(ctx, ref)
}

// OpenForStop is only for killing or releasing an existing process.
func (u *ResolveWorld) OpenForStop(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	return u.worlds.Open(ctx, ref)
}
