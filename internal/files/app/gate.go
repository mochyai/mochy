package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// GateVerifyOptions passes optional verification qualifiers into a
// NamespaceGate transaction check.
type GateVerifyOptions struct {
	// SlotHolder requires the owner's active maintenance slot to match this id.
	SlotHolder string
	// SweepEpoch, when non-nil, authorizes conditional deletion during an
	// active reset sweep of that exact epoch.
	SweepEpoch *int64
}

// NamespaceGate lets a higher layer guard a cloud-space directory prefix
// against concurrent resets and maintenance slot loss without leaking
// higher-layer concepts into files. Every *InTx method runs BEFORE
// LockOwnerNamespace; AfterMutateInTx runs after mutations inside the same Tx.
type NamespaceGate interface {
	Prefix() domain.Path
	SnapshotEpoch(ctx context.Context, sn store.Snapshot, owner kernel.OwnerID) (epoch int64, busy bool, err error)
	BindCurrentEpochInTx(ctx context.Context, tx store.Tx, owner kernel.OwnerID) (epoch int64, err error)
	VerifyEpochInTx(ctx context.Context, tx store.Tx, owner kernel.OwnerID, boundEpoch int64, opts GateVerifyOptions) error
	AfterMutateInTx(ctx context.Context, tx store.Tx, owner kernel.OwnerID, notify bool) error
}

// GateFence carries initiation-bound generation stamps and optional qualifiers
// across multi-step cloud-space operations via context.
type GateFence struct {
	BoundEpoch     *int64
	SlotHolder     string
	SweepEpoch     *int64
	SuppressNotify bool
}

type gateFenceCtxKey struct{}

// ResetSweepAuth authorizes a conditional delete of a reset victim matching
// Epoch while the namespace's reset sweep is active.
type ResetSweepAuth struct {
	Epoch int64
}

// WithResetSweepAuth attaches a reset-sweep authorization to ctx and
// suppresses post-mutation refresh notifications.
func WithResetSweepAuth(ctx context.Context, auth ResetSweepAuth) context.Context {
	ep := auth.Epoch
	return WithGateFence(ctx, GateFence{
		SweepEpoch:     &ep,
		SuppressNotify: true,
	})
}

// WithGateFence attaches f to ctx so subsequent files operations verify f
// against matching NamespaceGates in forward lock order before
// LockOwnerNamespace.
func WithGateFence(ctx context.Context, f GateFence) context.Context {
	return context.WithValue(ctx, gateFenceCtxKey{}, f)
}

func gateFenceFromContext(ctx context.Context) (GateFence, bool) {
	f, ok := ctx.Value(gateFenceCtxKey{}).(GateFence)
	return f, ok
}

// WithNamespaceGates returns a copy of c enforcing gates on overlapping paths.
func (c Config) WithNamespaceGates(gates ...NamespaceGate) Config {
	var out []NamespaceGate
	for _, g := range gates {
		if g != nil && !g.Prefix().IsRoot() {
			out = append(out, g)
		}
	}
	c.gates = slices.Clone(out)
	return c
}

// errGateRetry signals a dynamic ExpectedFileID transaction to roll back and
// retry with the overlapping NamespaceGate locked BEFORE LockOwnerNamespace.
var errGateRetry = errors.New("files: retry with namespace gate lock")

func (c Config) runWithGateRetry(gates []NamespaceGate, preEpoch *int64, fn func([]NamespaceGate, *int64) error) error {
	err := fn(gates, preEpoch)
	if errors.Is(err, errGateRetry) {
		err = fn(c.gates, preEpoch)
	}
	return err
}

// ErrStaleGateCredential reports an unstamped pre-upgrade credential (missing
// bound_epoch, grant epoch, or impact token epoch) targeting a gated prefix.
// It wraps domain.ErrVersionConflict so HTTP handlers map it to 409 Conflict.
var ErrStaleGateCredential = fmt.Errorf("%w: credential missing namespace epoch; retry operation", domain.ErrVersionConflict)

func pathOverlapsPrefix(p, prefix domain.Path) bool {
	if p.IsRoot() || prefix.IsRoot() {
		return false
	}
	return p.Within(prefix) || prefix.Within(p)
}

func (c Config) matchingGates(paths ...domain.Path) []NamespaceGate {
	if len(c.gates) == 0 {
		return nil
	}
	var out []NamespaceGate
	for _, g := range c.gates {
		prefix := g.Prefix()
		for _, p := range paths {
			if pathOverlapsPrefix(p, prefix) {
				out = append(out, g)
				break
			}
		}
	}
	return out
}

// checkAndLockGates verifies or binds every gate matching paths inside tx
// BEFORE LockOwnerNamespace is acquired.
func (c Config) checkAndLockGates(ctx context.Context, tx store.Tx, owner kernel.OwnerID,
	requireBound bool, fallbackBound *int64, gates []NamespaceGate) (map[domain.Path]int64, error) {
	if len(gates) == 0 {
		return nil, nil
	}
	fence, hasFence := gateFenceFromContext(ctx)
	var opts GateVerifyOptions
	if hasFence {
		opts.SlotHolder = fence.SlotHolder
		opts.SweepEpoch = fence.SweepEpoch
	}
	bound := fallbackBound
	if hasFence && fence.BoundEpoch != nil {
		bound = fence.BoundEpoch
	}
	epochs := make(map[domain.Path]int64, len(gates))
	for _, g := range gates {
		switch {
		case opts.SweepEpoch != nil:
			if err := g.VerifyEpochInTx(ctx, tx, owner, *opts.SweepEpoch, opts); err != nil {
				return nil, err
			}
			epochs[g.Prefix()] = *opts.SweepEpoch
		case bound != nil:
			if err := g.VerifyEpochInTx(ctx, tx, owner, *bound, opts); err != nil {
				return nil, err
			}
			epochs[g.Prefix()] = *bound
		case requireBound:
			return nil, fmt.Errorf("%w: %s", ErrStaleGateCredential, g.Prefix())
		default:
			ep, err := g.BindCurrentEpochInTx(ctx, tx, owner)
			if err != nil {
				return nil, err
			}
			epochs[g.Prefix()] = ep
		}
	}
	return epochs, nil
}

func (c Config) afterMutateGates(ctx context.Context, tx store.Tx, owner kernel.OwnerID, gates []NamespaceGate) error {
	if len(gates) == 0 {
		return nil
	}
	fence, hasFence := gateFenceFromContext(ctx)
	notify := !hasFence || !fence.SuppressNotify
	for _, g := range gates {
		if err := g.AfterMutateInTx(ctx, tx, owner, notify); err != nil {
			return err
		}
	}
	return nil
}

// preBindGateFence captures (epoch, busy) for gates matching paths in a
// read-only snapshot if ctx does not already carry a BoundEpoch or SweepEpoch.
func (c Config) preBindGateFence(ctx context.Context, tx txRepos, owner kernel.OwnerID, paths ...domain.Path) (context.Context, *int64, error) {
	gates := c.matchingGates(paths...)
	if len(gates) == 0 {
		return ctx, nil, nil
	}
	fence, _ := gateFenceFromContext(ctx)
	if fence.SweepEpoch != nil {
		return ctx, fence.SweepEpoch, nil
	}
	if fence.BoundEpoch != nil {
		return ctx, fence.BoundEpoch, nil
	}
	var (
		bound int64
		busy  bool
	)
	if err := tx.readSnapshot(ctx, func(rCtx context.Context, sn store.Snapshot, _ Store) error {
		ep, b, err := snapshotGateEpoch(rCtx, sn, owner, gates)
		if err != nil {
			return err
		}
		bound, busy = ep, b
		return nil
	}); err != nil {
		return ctx, nil, err
	}
	if busy {
		return ctx, nil, fmt.Errorf("%w: reset in progress", domain.ErrVersionConflict)
	}
	fence.BoundEpoch = &bound
	return WithGateFence(ctx, fence), &bound, nil
}

// snapshotGateEpoch reads every matching gate's (epoch, busy) in an open
// snapshot, returning busy=true if any gate is busy.
func snapshotGateEpoch(ctx context.Context, sn store.Snapshot, owner kernel.OwnerID, gates []NamespaceGate) (epoch int64, busy bool, err error) {
	if len(gates) == 0 {
		return 0, false, nil
	}
	for i, g := range gates {
		ep, b, gerr := g.SnapshotEpoch(ctx, sn, owner)
		if gerr != nil {
			return 0, false, gerr
		}
		if i == 0 {
			epoch = ep
		}
		if b {
			busy = true
		}
	}
	return epoch, busy, nil
}

func checkImpactTokenEpoch(gates []NamespaceGate, force bool, impactToken string) (parsed *int64, inner string, err error) {
	if len(gates) == 0 {
		return nil, impactToken, nil
	}
	if impactToken == "" {
		if force {
			return nil, "", fmt.Errorf("%w: missing epoch prefix on impact token", ErrStaleGateCredential)
		}
		return nil, "", nil
	}
	ep, rest, ok := domain.UnwrapImpactTokenEpoch(impactToken)
	if !ok {
		return nil, "", fmt.Errorf("%w: impact token missing epoch prefix", ErrStaleGateCredential)
	}
	return &ep, rest, nil
}

// preReadFileIDAndGates snapshots the entry path for id alongside every
// registered gate's (epoch, busy) in one read snapshot so dynamic-FileID
// operations always lock overlapping gates BEFORE LockOwnerNamespace.
func (c Config) preReadFileIDAndGates(ctx context.Context, tx txRepos, owner kernel.OwnerID, id domain.FileID) (prePath domain.Path, epoch int64, busy bool, err error) {
	if len(c.gates) == 0 {
		return domain.Path{}, 0, false, nil
	}
	err = tx.readSnapshot(ctx, func(rCtx context.Context, sn store.Snapshot, s Store) error {
		prePath, epoch, busy = domain.Path{}, 0, false
		ep, b, gerr := snapshotGateEpoch(rCtx, sn, owner, c.gates)
		if gerr != nil {
			return gerr
		}
		epoch, busy = ep, b
		cur, eerr := s.EntryByFileID(owner, id)
		if eerr == nil {
			prePath = cur.View().Path
			return nil
		}
		if errors.Is(eerr, domain.ErrNotFound) {
			return nil
		}
		return eerr
	})
	return prePath, epoch, busy, err
}
