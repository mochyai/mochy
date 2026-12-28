package app

import (
	"context"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/domain"
)

// WithMounts lets a request mount or unmount a machine (or initialize a new
// tree's multi-mount environment) with the run it admits; without it such a
// request is refused as a foreign machine.
func WithMounts(m *envapp.SessionMachine) Option { return func(a *Admission) { a.mounts = m } }

// prepareMount checks the mount in asks for before anything is written, so
// a refused one changes nothing.
func (a *Admission) prepareMount(ctx context.Context, in admission) (*envapp.SendMount, error) {
	if in.mount == nil {
		return nil, nil
	}
	if a.mounts == nil {
		return nil, envdomain.ErrForeignOwner
	}
	m, err := a.mounts.Prepare(ctx, kernel.Principal{Owner: in.owner}, *in.mount)
	return &m, err
}

// prepareInitialEnv validates and resolves a new tree's initial multi-mount
// and focus set before the admission Tx opens.
func (a *Admission) prepareInitialEnv(ctx context.Context, in admission) (*envapp.InitialBranchEnv, error) {
	if in.initialEnv == nil {
		return nil, nil
	}
	if in.mount != nil || in.target.Kind != domain.TargetNewTree {
		return nil, envapp.ErrInvalidInitialEnv
	}
	if a.mounts == nil {
		return nil, envdomain.ErrForeignOwner
	}
	env, err := a.mounts.PrepareInitial(ctx, kernel.Principal{Owner: in.owner}, *in.initialEnv)
	if err != nil {
		return nil, err
	}
	return &env, nil
}

func (a *Admission) checkInitialBoundary(owner kernel.OwnerID, boundary envdomain.Boundary, init *envapp.InitialBranchEnv) error {
	if init == nil || a.mounts == nil {
		return nil
	}
	return a.mounts.CheckInitialBoundary(owner, boundary, init)
}
