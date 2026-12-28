//go:build darwin || linux || windows

package localroot

import (
	"context"
	"fmt"
	"os"
)

// PermitID uniquely identifies one foreground in-process mutation permit.
type PermitID uint64

// PermitOp identifies the single mutation kind a Permit authorizes.
type PermitOp uint8

const (
	PermitWrite PermitOp = iota + 1
	PermitRemove
)

// Permit is a one-time, ctx-bound write capability authorizing a single
// hostexec mutation inside Root when called over inproc transport.
type Permit struct {
	id      PermitID
	root    *Root
	ctx     context.Context
	op      PermitOp
	relPath string
	fence   FenceCheck
	closed  bool
}

type permitCtxKey struct{}

// WithPermit attaches id to ctx so inproc.conn.SendCall binds each RPC
// attempt's CallID to id right before dispatching to hostexec.
func WithPermit(ctx context.Context, id PermitID) context.Context {
	return context.WithValue(ctx, permitCtxKey{}, id)
}

// PermitFromContext extracts the PermitID attached to ctx, if any.
func PermitFromContext(ctx context.Context) (PermitID, bool) {
	id, ok := ctx.Value(permitCtxKey{}).(PermitID)
	return id, ok && id != 0
}

// CallBinder binds an RPC CallID to a PermitID.
type CallBinder interface {
	BindCall(callID string, id PermitID)
}

// ID returns this permit's unique identifier.
func (p *Permit) ID() PermitID {
	if p == nil {
		return 0
	}
	return p.id
}

// Close immediately invalidates the permit so no late hostexec call can use it.
func (p *Permit) Close() {
	if p == nil || p.root == nil {
		return
	}
	r := p.root
	r.mu.Lock()
	p.closed = true
	delete(r.permits, p.id)
	r.mu.Unlock()
}

// OpenPermit mints a monotonic one-time Permit bound to ctx, op, relPath, and
// fence. It verifies the authoritative FenceGate before issuing the permit and
// does not hold r.mu across the RPC; Close invalidates it immediately on
// return or cancellation.
func (r *Root) OpenPermit(ctx context.Context, op PermitOp, relPath string, fence FenceCheck) (*Permit, error) {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.checkFenceLocked(ctx, fence); err != nil {
		return nil, err
	}
	r.nextPermit++
	id := PermitID(r.nextPermit)
	p := &Permit{
		id:      id,
		root:    r,
		ctx:     ctx,
		op:      op,
		relPath: rel,
		fence:   fence,
	}
	r.permits[id] = p
	return p, nil
}

// BindCall associates one RPC callID with id so hostexec can look up and
// atomically consume the exact permit that initiated that call.
func (r *Root) BindCall(callID string, id PermitID) {
	if r == nil || callID == "" || id == 0 {
		return
	}
	r.mu.Lock()
	if _, ok := r.permits[id]; ok {
		r.callBinds[callID] = id
	}
	r.mu.Unlock()
}

// WritePermitted writes data to relPath via a sibling temp file + fsync, then
// verifies FenceGate (read-only DB.Read), and immediately before link/rename
// re-checks ctx and atomically consumes the one-time Permit bound to callID.
func (r *Root) WritePermitted(ctx context.Context, callID, relPath string, data []byte, checkGuard func(rt *os.Root, rel string) (createOnly bool, err error)) error {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	fence, err := r.peekPermitLocked(callID, PermitWrite, rel)
	if err != nil {
		return err
	}
	return r.writeFencedLocked(ctx, rel, data, fence, checkGuard, func() error {
		_, err := r.consumePermitLocked(callID, PermitWrite, rel)
		return err
	})
}

// RemovePermitted validates guard on relPath, verifies FenceGate (read-only
// DB.Read), and immediately before rt.Remove re-checks ctx and atomically
// consumes the one-time Permit bound to callID.
func (r *Root) RemovePermitted(ctx context.Context, callID, relPath string, checkGuard func(rt *os.Root, rel string) error) error {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	fence, err := r.peekPermitLocked(callID, PermitRemove, rel)
	if err != nil {
		return err
	}
	return r.removeFencedLocked(ctx, rel, fence, checkGuard, func() error {
		_, err := r.consumePermitLocked(callID, PermitRemove, rel)
		return err
	})
}

func (r *Root) peekPermitLocked(callID string, op PermitOp, rel string) (FenceCheck, error) {
	pid, bound := r.callBinds[callID]
	if !bound || pid == 0 {
		return FenceCheck{}, fmt.Errorf("%w: no write permit bound to call", ErrPermitDenied)
	}
	p, ok := r.permits[pid]
	if !ok || p.closed {
		return FenceCheck{}, fmt.Errorf("%w: write permit expired or already used", ErrPermitDenied)
	}
	if p.ctx.Err() != nil {
		return FenceCheck{}, fmt.Errorf("%w: caller cancelled", ErrPermitDenied)
	}
	if p.op != op || p.relPath != rel {
		return FenceCheck{}, fmt.Errorf("%w: permit mismatch", ErrPermitDenied)
	}
	return p.fence, nil
}

func (r *Root) consumePermitLocked(callID string, op PermitOp, rel string) (FenceCheck, error) {
	pid, bound := r.callBinds[callID]
	delete(r.callBinds, callID)
	if !bound || pid == 0 {
		return FenceCheck{}, fmt.Errorf("%w: no write permit bound to call", ErrPermitDenied)
	}
	p, ok := r.permits[pid]
	delete(r.permits, pid)
	if !ok || p.closed {
		return FenceCheck{}, fmt.Errorf("%w: write permit expired or already used", ErrPermitDenied)
	}
	p.closed = true
	if p.ctx.Err() != nil {
		return FenceCheck{}, fmt.Errorf("%w: caller cancelled", ErrPermitDenied)
	}
	if p.op != op || p.relPath != rel {
		return FenceCheck{}, fmt.Errorf("%w: permit mismatch", ErrPermitDenied)
	}
	return p.fence, nil
}
